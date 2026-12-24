import XCTest
@testable import BrowserKit

final class AddressRulesTests: XCTestCase {
    private func refused(_ s: String, _ r: AddressRules = AddressRules(), main: Bool = true) -> Bool { AddressRules.parse(s).map { r.refusal($0, mainFrame: main) != nil } ?? true }

    func testLocalAddressesAreRefused() {
        for s in ["http://localhost/", "http://localhost:3000", "https://app.localhost", "http://LOCALHOST.", "http://127.0.0.1", "http://127.1", "http://2130706433/", "http://0x7f.0.0.1/", "http://0177.0.0.1/",
                  "http://0.0.0.0", "http://10.1.2.3", "http://172.16.0.1", "http://172.31.255.255", "http://192.168.1.1", "http://169.254.169.254/latest", "http://100.64.0.1", "http://100.127.1.1",
                  "http://[::1]/", "http://[::]/", "http://[fe80::1]/", "http://[fd00::1]/", "http://[::ffff:127.0.0.1]/", "http://[::ffff:c0a8:101]/", "http://[64:ff9b::a00:1]/", "http://[2002:c0a8:101::1]/",
                  "http://printer.local", "http://api.internal/", "http://nas.home.arpa", "http://router/", "http://router.lan", "http://user:pw@127.0.0.1/", "http://%6cocalhost/", "224.0.0.1"] {
            XCTAssertTrue(refused(s), s)
        }
    }
    func testPublicAddressesAreAllowed() {
        for s in ["example.com", "https://example.com/a?b#c", "http://8.8.8.8", "https://172.32.0.1", "https://100.128.0.1", "https://192.169.1.1", "https://[2606:4700::1111]/", "https://localhost.example.com",
                  "https://10.example.com", "https://mylocal.com", "https://internal.example.org", "example.com:8443/x"] {
            XCTAssertFalse(refused(s), s)
        }
        XCTAssertEqual(AddressRules.parse("example.com")?.scheme, "https")
        XCTAssertEqual(AddressRules.parse("example.com:8443/x")?.absoluteString, "https://example.com:8443/x")
    }
    func testOnlyWebAddresses() {
        for s in ["file:///etc/passwd", "javascript:alert(1)", "data:text/html,x", "ftp://example.com", "mailto:a@example.com", "about:config", "blob:https://example.com/x", "", "two words", "https://"] { XCTAssertTrue(refused(s), s) }
        XCTAssertNil(AddressRules().refusal(URL(string: "about:srcdoc")!, mainFrame: false))
    }
    func testSiteLists() {
        var r = AddressRules(sites: SiteRules(blocked: ["https://bad.example/path", "*.worse.example", "bücher.example"]))
        for s in ["bad.example", "www.bad.example", "a.b.worse.example", "BAD.example.", "xn--bcher-kva.example"] { XCTAssertTrue(refused(s, r), s) }
        for s in ["notbad.example", "bad.example.com"] { XCTAssertFalse(refused(s, r), s) }
        r = AddressRules(sites: SiteRules(allowOnly: ["good.example"]))
        XCTAssertFalse(refused("https://shop.good.example", r))
        XCTAssertTrue(refused("https://other.example", r))
        XCTAssertFalse(refused("https://cdn.example", r, main: false), "frames and resources are not limited by the allow list")
    }
    func testExceptionIsExactPort() {
        let r = AddressRules(localExceptions: ["localhost:81"])
        XCTAssertFalse(refused("http://localhost:81/x", r)); XCTAssertTrue(refused("http://localhost:82/x", r)); XCTAssertTrue(refused("http://127.0.0.1:81/x", r))
    }
    func testLoggableDropsPrivateParts() {
        XCTAssertEqual(AddressRules.loggable(URL(string: "https://u:p@example.com/a/b?q=secret#frag")), "https://example.com/a/b")
        XCTAssertEqual(AddressRules.loggable(URL(string: "mailto:someone@example.com")), "mailto:")
    }
    /// The same table through the content rules, so the two blocks can't drift apart. NSRegularExpression accepts the subset WebKit uses.
    func testContentRulesAgree() throws {
        let rules = AddressRules(sites: SiteRules(blocked: ["bad.example"]))
        let list = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(rules.contentRules().utf8)) as? [[String: [String: String]]])
        let res = try list.map { try NSRegularExpression(pattern: XCTUnwrap($0["trigger"]?["url-filter"])) }
        func hit(_ s: String) -> Bool { res.contains { $0.firstMatch(in: s, range: NSRange(s.startIndex..., in: s)) != nil } }
        for s in ["http://localhost/", "ws://localhost:3000/", "https://a.localhost/", "http://127.0.0.1/", "http://10.1.2.3:80/", "http://172.20.0.1/", "http://192.168.1.1/x", "http://169.254.169.254/", "http://100.100.1.1/",
                  "http://[::1]:80/", "http://[fe80::1]/", "http://[fd12::1]/", "http://[::ffff:7f00:1]/", "http://printer.local/", "http://x.internal/", "http://router/", "https://bad.example/", "https://a.bad.example/x", "http://240.0.0.1/", "http://0.0.0.0/"] { XCTAssertTrue(hit(s), s) }
        for s in ["https://example.com/", "https://10.example.com/", "http://172.32.0.1/", "http://100.128.0.1/", "https://notbad.example/", "https://example.com/?u=http://localhost/", "https://localhost.example.com/", "http://[2606:4700::1111]/", "http://8.8.8.8/"] { XCTAssertFalse(hit(s), s) }
    }
}

final class SafetyRulesTests: XCTestCase {
    private let rules = SafetyRules.standard
    private func button(_ name: String) -> ElementFacts { ElementFacts(tag: "button", names: [name]) }
    private func link(_ name: String, _ href: String = "https://shop.example/x") -> ElementFacts { ElementFacts(tag: "a", names: [name], href: href) }
    private func refused(_ e: ElementFacts...) -> Bool { rules.refusal(e, page: URL(string: "https://shop.example/p"), frame: nil) != nil }

    func testPurchaseButtonsAreRefused() {
        for n in ["Buy now", "BUY NOW", "Buy  Now", "Ｂｕｙ now", "B\u{200b}uy now", "Buy it now", "Buy", "Buy Now with 1-Click", "One-click checkout", "Place order", "Place your order", "Place your order and pay", "Submit order", "Complete purchase",
                  "Confirm and pay", "Confirm payment", "Pay now", "Pay $24.99", "Pay", "Pay with card", "Check out with PayPal", "Buy with Apple Pay", "Purchase", "Order now", "Subscribe", "Subscribe now", "Start free trial", "Start your free trial", "Try it free",
                  "Donate", "Place bid", "Commit to buy", "Pre-order", "Pre-order now", "Complete booking", "Reserve and pay", "Join for $9.99/month", "Upgrade to Premium", "Agree & subscribe", "Send money", "Review and place order", "Add to cart and pay now",
                  "Jetzt kaufen", "Zahlungspflichtig bestellen", "Acheter", "Valider ma commande", "Comprar ahora", "Realizar pedido", "Acquista ora", "Nu kopen", "今すぐ買う"] { XCTAssertTrue(refused(button(n)), n) }
    }
    func testShoppingButtonsAreAllowed() {
        for n in ["Add to cart", "Add to bag", "Add 2 to cart", "Add to basket", "Add to Wish List", "Added to cart", "Add to cart - $24.99", "Pre-order: add to cart", "Subscribe and add to cart", "In den Warenkorb", "Ajouter au panier", "View cart", "Proceed to checkout", "Checkout", "Search", "Go", "Next", "Size M",
                  "Best Buy", "Buying guide", "See all buying options", "Buy again", "Order history", "Sort by", "Order by price", "Purchase history", "Filter", "Payment options", "Save for later", "Pick up today", "Show more", "Close", "Play", "Display", "Pay over time with Affirm, learn more"] { XCTAssertFalse(refused(button(n)), n) }
    }
    func testLinksJudgedByStrongNameAndAddress() {
        for e in [link("Buy laptops", "https://store.example/shop/buy-laptop"), link("Subscribe", "https://news.example/subscribe"), link("Checkout", "https://shop.example/checkout"), link("Buy"), link("Donate")] { XCTAssertFalse(refused(e), "\(e)") }
        for e in [link("Buy It Now", "https://shop.example/x"), link("Go", "https://shop.example/buy-now?sku=1"), link("Go", "https://shop.example/cart/add?sku=1&buyNow=true"), link("Go", "https://shop.example/checkout/turbo-initiate"), link("x", "https://shop.example/PlaceOrder")] { XCTAssertTrue(refused(e), "\(e)") }
        XCTAssertTrue(refused(link("Subscribe", "javascript:void(0)")), "a link that runs code is a button")
        XCTAssertTrue(refused(link("Buy", "#")))
    }
    func testIdentifiers() {
        for id in ["buy-now-button", "submit.buy-now", "placeOrderButton", "submit.placeYourOrder", "one-click-button", "paypal-button", "btnPayNow", "apple-pay-button"] { XCTAssertTrue(refused(ElementFacts(tag: "button", ids: [id])), id) }
        for id in ["add-to-cart-button", "submit.add-to-cart", "nav-search-submit-button", "buybox", "orderBy", "paymentIcons", "display-now"] { XCTAssertFalse(refused(ElementFacts(tag: "button", ids: [id])), id) }
    }
    func testFormsAndContext() {
        XCTAssertTrue(refused(ElementFacts(tag: "button", names: ["Continue"], submits: true, formAction: "https://shop.example/place-order")))
        XCTAssertTrue(refused(ElementFacts(tag: "button", names: ["Go"], submits: true, formPrivate: true)))
        XCTAssertFalse(refused(ElementFacts(tag: "button", names: ["Add to cart"], submits: true, formAction: "https://shop.example/gp/product/handle-buy-box/ref=x")))
        XCTAssertTrue(refused(ElementFacts(tag: "span", names: ["x"]), button("Buy now")), "what is inside a control counts as the control")
        XCTAssertFalse(refused(ElementFacts(tag: "input", type: "radio", names: ["Subscribe & save 5%"])))
        XCTAssertNotNil(rules.refusal([button("Continue")], page: URL(string: "https://shop.example/"), frame: URL(string: "https://www.paypal.com/smart/buttons")))
        XCTAssertNil(rules.refusal([button("Continue")], page: URL(string: "https://shop.example/"), frame: URL(string: "https://widgets.example/")))
    }
    /// Address shapes from large retailers and common shop software.
    func testPageKinds() {
        let table: [(String, PageKind?)] = [
            ("https://www.amazon.com/ap/signin?openid=x", .signIn), ("https://www.amazon.com/gp/buy/spc/handlers/display.html", .checkout), ("https://www.amazon.com/checkout/p/p-123/spc", .checkout), ("https://www.amazon.com/checkout/entry/cart", .checkout),
            ("https://www.amazon.com/gp/cart/view.html", nil), ("https://www.amazon.com/cart/smart-wagon", nil), ("https://www.amazon.com/dp/B000000000", nil), ("https://www.amazon.com/s?k=checkout+counter", nil),
            ("https://www.target.com/login", .signIn), ("https://www.target.com/checkout", .checkout), ("https://www.target.com/cart", nil), ("https://www.target.com/p/blue-mug/-/A-123", nil),
            ("https://www.walmart.com/account/login", .signIn), ("https://identity.walmart.com/account/login", .signIn), ("https://www.walmart.com/checkout/review-order", .checkout), ("https://www.walmart.com/ip/mug/123", nil),
            ("https://www.bestbuy.com/identity/signin", .signIn), ("https://www.bestbuy.com/checkout/r/fulfillment", .checkout), ("https://www.bestbuy.com/cart", nil),
            ("https://signin.ebay.com/ws/eBayISAPI.dll", .signIn), ("https://pay.ebay.com/rxo?action=view", .checkout), ("https://cart.ebay.com/", nil), ("https://www.ebay.com/itm/123", nil),
            ("https://secure2.homedepot.com/mycheckout/checkout", .checkout), ("https://www.homedepot.com/auth/view/signin", .signIn), ("https://www.homedepot.com/mycart/home", nil),
            ("https://www.costco.com/CheckoutCartDisplayView", nil), ("https://www.costco.com/CheckoutShippingView", .checkout), ("https://www.etsy.com/signin", .signIn),
            ("https://shop.example/checkouts/c/abc123", .checkout), ("https://checkout.shop.example/x", .checkout), ("https://shop.example/account/login", .signIn), ("https://shop.example/checkout/cart/", nil), ("https://shop.example/checkout/#payment", .checkout),
            ("https://shop.example/my-account/payment-methods", .payment), ("https://checkout.stripe.com/c/pay/x", .checkout), ("https://www.paypal.com/checkoutnow", .checkout),
            ("https://accounts.google.com/v3/signin", .signIn), ("https://login.microsoftonline.com/x", .signIn), ("https://github.com/login", .signIn), ("https://example.com/users/sign_in", .signIn), ("https://example.com/oauth/authorize?x", .signIn), ("https://example.com/forgot-password", .signIn),
            ("https://docs.example.com/login", nil), ("https://example.com/blog/login-tips", nil), ("https://example.com/docs/checkout/", nil), ("https://en.wikipedia.org/wiki/Login", nil), ("https://example.com/news/payment/", nil),
            ("https://example.com/", nil), ("https://example.com/design/", nil), ("https://example.com/signage", nil), ("https://example.com/payments", nil),
        ]
        for (u, k) in table { XCTAssertEqual(rules.pageKind(URL(string: u)!), k, u) }
    }
    func testEventEncoding() throws {
        let e = BrowserEvent(.visit, at: Date(timeIntervalSince1970: 0), ["url": "https://example.com/", "driver": "agent"])
        let o = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(e)) as? [String: Any])
        XCTAssertEqual(o["time"] as? String, "1970-01-01T00:00:00Z"); XCTAssertEqual(o["kind"] as? String, "browser_visit"); XCTAssertEqual((o["detail"] as? [String: String])?["driver"], "agent")
    }
}
