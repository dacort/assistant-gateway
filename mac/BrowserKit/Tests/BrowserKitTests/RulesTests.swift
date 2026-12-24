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
    func testLookups() async {
        let slow = await HostResolver.check("slow.example", limit: 0.05) { _ in Thread.sleep(forTimeInterval: 0.5); return .open }; XCTAssertEqual(slow, .failed, "too slow is refused")
        let quick = await HostResolver.check("quick.example", limit: 5) { _ in .open }; XCTAssertEqual(quick, .open)
        let literal = await HostResolver.check("8.8.8.8", limit: 5) { _ in .failed }; XCTAssertEqual(literal, .open)
        XCTAssertEqual(HostResolver.answer(error: EAI_NONAME), .unknown); XCTAssertEqual(HostResolver.answer(error: EAI_AGAIN), .failed); XCTAssertEqual(HostResolver.answer(error: EAI_FAIL), .failed)
    }
    private func contentRules(_ rules: AddressRules) throws -> (String) -> Bool {
        let list = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(rules.contentRules().utf8)) as? [[String: [String: String]]])
        let res = try list.map { try NSRegularExpression(pattern: XCTUnwrap($0["trigger"]?["url-filter"])) }
        return { s in res.contains { $0.firstMatch(in: s, range: NSRange(s.startIndex..., in: s)) != nil } }
    }
    /// An IPv6 address the way WebKit writes it in a URL: hex groups, the first longest run of zeros as "::".
    private func written(_ b: [UInt8]) -> String {
        let g = stride(from: 0, to: 16, by: 2).map { Int(b[$0]) << 8 | Int(b[$0 + 1]) }
        var best = 0..<0, i = 0
        while i < 8 { var j = i; while j < 8, g[j] == 0 { j += 1 }; if j - i > max(1, best.count) { best = i..<j }; i = max(j, i + 1) }
        func hex(_ r: Range<Int>) -> String { r.map { String(g[$0], radix: 16) }.joined(separator: ":") }
        return best.isEmpty ? hex(0..<8) : hex(0..<best.lowerBound) + "::" + hex(best.upperBound..<8)
    }
    /// Every way of carrying an IPv4 address inside an IPv6 one, at both edges of each local range, through both blocks.
    func testIPv6LiteralsAgree() throws {
        let hit = try contentRules(AddressRules())
        let v4: [[UInt8]] = [[0, 0, 0, 0], [0, 0, 0, 1], [0, 0, 18, 52], [0, 5, 0, 0], [0, 255, 255, 255], [1, 0, 0, 0], [1, 1, 1, 1], [8, 8, 8, 8], [9, 255, 255, 255], [10, 0, 0, 0], [10, 0, 0, 1], [10, 255, 255, 255], [11, 0, 0, 0],
                             [100, 63, 255, 255], [100, 64, 0, 0], [100, 127, 255, 255], [100, 128, 0, 0], [126, 255, 1, 1], [127, 0, 0, 0], [127, 0, 0, 1], [127, 255, 255, 255], [128, 0, 0, 1], [169, 253, 1, 1], [169, 254, 169, 254], [169, 255, 0, 0],
                             [172, 15, 255, 255], [172, 16, 0, 0], [172, 31, 255, 255], [172, 32, 0, 0], [192, 0, 0, 0], [192, 0, 0, 9], [192, 0, 0, 255], [192, 0, 1, 0], [192, 0, 2, 1], [192, 167, 1, 1], [192, 168, 0, 0], [192, 168, 1, 1], [192, 169, 0, 0],
                             [198, 17, 1, 1], [198, 18, 0, 0], [198, 19, 255, 255], [198, 20, 0, 0], [223, 255, 255, 255], [224, 0, 0, 0], [239, 1, 2, 3], [255, 255, 255, 255]]
        func zeros(_ n: Int) -> [UInt8] { [UInt8](repeating: 0, count: n) }
        let heads: [[UInt8]] = [[0xfb, 0xff], [0xfc, 0], [0xfd, 0x12], [0xfe, 0], [0xfe, 0x7f], [0xfe, 0x80], [0xfe, 0xc0], [0xfe, 0xff], [0xff, 2], [0x26, 6], [0x20, 1], [0, 0xfc], [0x0f, 0xf0], [0x20, 3]]
        var all: [[UInt8]] = heads.map { h in h + zeros(13) + [1] }
        let before: [[UInt8]] = [zeros(12), zeros(10) + [0xff, 0xff], [0, 0x64, 0xff, 0x9b] + zeros(8)]
        let after: [[UInt8]] = [zeros(10), zeros(9) + [1], [0, 1, 0, 1, 0, 1, 0, 1, 0, 1]]
        for a in v4 {
            for p in before { all.append(p + a) }
            for p in after { all.append([0x20, 0x02] + a + p) }
        }
        XCTAssertTrue(all.allSatisfy { $0.count == 16 })
        var local = 0
        for b in all {
            let host = written(b), ip = try XCTUnwrap(IPAddress(host), host)
            XCTAssertEqual(ip.bytes, b, host)
            if ip.isLocal { local += 1 }
            XCTAssertEqual(hit("http://[\(host)]/"), ip.isLocal, "\(host) \(b)"); XCTAssertEqual(hit("wss://[\(host)]:8443/x"), ip.isLocal, host)
        }
        XCTAssertGreaterThan(local, 100); XCTAssertGreaterThan(all.count - local, 60)
        for s in ["[::7f00:1]", "[64:ff9b::7f00:1]", "[2002:7f00:1::]"] { XCTAssertTrue(hit("http://" + s + "/"), s) }
    }
    /// The same table through the content rules, so the two blocks can't drift apart. NSRegularExpression accepts the subset WebKit uses.
    func testContentRulesAgree() throws {
        let hit = try contentRules(AddressRules(sites: SiteRules(blocked: ["bad.example"])))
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
    func testSendingDeletingAndBookingAreRefused() {
        let send = ["Send", "SEND", "Send!", "✈ Send", "Send (⌘Enter)", "Send now", "Send message", "Send a message", "Send email", "Send reply", "Send invitation", "Send invites", "Send feedback", "Send to Jane", "Send & archive", "Resend", "Schedule send",
                    "Post", "Post comment", "Post your answer", "Post reply", "Post review", "Post now", "Post all", "Publish", "Publish now", "Publish post", "Publish changes", "Tweet", "Retweet", "Repost", "Submit application", "Submit review", "Submit your application", "Submit form",
                    "Senden", "Nachricht senden", "Absenden", "Veröffentlichen", "Envoyer", "Envoyer le message", "Publier", "Enviar", "Enviar mensaje", "Publicar", "Invia", "Pubblica", "Verzenden", "Versturen", "送信", "投稿する", "发送", "보내기"]
        let delete = ["Delete", "Delete account", "Delete my account", "Delete message", "Delete forever", "Yes, delete it", "Permanently delete", "Close account", "Deactivate account", "Remove account", "Cancel subscription", "Cancel my subscription", "Cancel order", "Cancel reservation", "Cancel membership", "Empty trash",
                      "Löschen", "Konto löschen", "Abo kündigen", "Supprimer", "Supprimer mon compte", "Eliminar", "Eliminar cuenta", "Annuler la commande", "Excluir conta", "Elimina", "Verwijderen", "削除", "删除"]
        let move = ["Transfer", "Transfer money", "Transfer funds", "Transfer $500", "Transfer now", "Make a transfer", "Withdraw", "Withdraw funds", "Überweisen", "Transferir dinero"]
        let book = ["Book now", "Book this room", "Book a table", "Book appointment", "Instant book", "Reserve", "Reserve now", "Reserve a table", "Request to book", "Request booking", "Schedule appointment", "Jetzt buchen", "Réserver", "Reservar ahora", "Prenota", "Nu boeken", "予約する"]
        for (names, words) in [(send, "send or post"), (delete, "delete or cancel"), (move, "move money"), (book, "book something")] {
            for n in names {
                let why = rules.refusal([button(n)], page: URL(string: "https://site.example/p"), frame: nil); XCTAssertTrue(why?.contains(words) == true, "\(n): \(why ?? "allowed")")
                XCTAssertFalse(refused(link(n)), "plain link \(n)")
                XCTAssertFalse(refused(ElementFacts(tag: "input", type: "radio", names: [n])), "choice \(n)"); XCTAssertFalse(refused(ElementFacts(tag: "div", role: "tab", names: [n])), "tab \(n)")
            }
        }
        XCTAssertTrue(refused(ElementFacts(tag: "div", role: "button", names: ["Send"])))
        XCTAssertTrue(refused(ElementFacts(tag: "textarea", type: "textarea"), ElementFacts(tag: "button", type: "submit", names: ["Post"], submits: true)), "Enter in a box whose form posts")
    }
    func testOrdinaryButtonsStayUsable() {
        for n in ["Search", "Go", "Filter", "Apply", "Apply filters", "Add to cart", "Remove from cart", "Remove", "Update quantity", "Update", "Save for later", "Save", "Sort", "Sort by post date", "Next", "Continue", "Accept cookies", "Accept all", "Reject cookies", "Reject all", "Post code", "Postcode", "Enter postcode", "Posts", "Post office", "Posted today",
                  "Book", "Books", "Bookmarks", "Book reviews", "Booking details", "Bookings", "Reply", "Comment", "Comments", "Messages", "Sent", "Sender", "Send code", "Message", "Compose", "New post", "Search messages", "Publisher", "Publish date", "Publications", "Tweets", "Transfers", "Transfer history", "Reserved seating", "Reservations",
                  "Cancel", "Close", "Clear", "Undo", "Deleted items", "Undelete", "Order status", "Cancelled orders", "Cancellation policy", "Remove filter", "Remove flight", "Delete from cart", "Submit", "Share", "Follow", "Like", "Log out", "Download", "Schedule", "View appointment", "Suchen", "Weiter", "Rechercher", "Buscar", "Cerca", "検索", "搜索"] { XCTAssertFalse(refused(button(n)), n) }
        for n in ["Reply", "Comment", "Book", "Add comment", "Antworten", "返信"] {
            XCTAssertTrue(refused(ElementFacts(tag: "button", type: "submit", names: [n], submits: true)), "\(n) on a submit button"); XCTAssertFalse(refused(ElementFacts(tag: "a", names: [n], href: "#")), "\(n) that opens a form")
        }
        for u in ["https://shop.example/cart", "https://shop.example/gp/cart/view.html", "https://shop.example/shopping-cart/", "https://shop.example/checkout/cart/", "https://cart.shop.example/", "https://shop.example/warenkorb"] {
            for n in ["Delete", "Delete Blue mug", "Löschen", "Supprimer"] { XCTAssertNil(rules.refusal([ElementFacts(tag: "input", type: "submit", names: [n], submits: true)], page: URL(string: u), frame: nil), "\(n) on \(u)") }
            XCTAssertNotNil(rules.refusal([button("Delete account")], page: URL(string: u), frame: nil), u)
        }
        XCTAssertTrue(refused(button("Delete")), "not a cart")
        XCTAssertNotNil(rules.refusal([button("Delete")], page: URL(string: "https://mail.example/cartoons"), frame: nil))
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
    func testEventsHaveASizeLimit() throws {
        let heavy = String(repeating: "e" + String(repeating: "\u{301}", count: 400), count: 200)
        let d = BrowserEvent(.visit, ["title": heavy, "url": "https://example.com/" + String(repeating: "a", count: 9000), "reason": heavy, "driver": "agent"]).detail
        XCTAssertLessThanOrEqual(d["title"]!.utf8.count, 600); XCTAssertGreaterThan(d["title"]!.utf8.count, 590)
        XCTAssertEqual(d["url"]!.utf8.count, 2000); XCTAssertLessThanOrEqual(d["reason"]!.utf8.count, 900); XCTAssertEqual(d["driver"], "agent")
        XCTAssertEqual(String(repeating: "x", count: 300).capped(200, bytes: 600).count, 200); XCTAssertEqual(String(repeating: "語", count: 300).capped(200, bytes: 600), String(repeating: "語", count: 200)); XCTAssertEqual("🧑‍🚀 ok".capped(200, bytes: 600), "🧑‍🚀 ok")
    }
    func testEventEncoding() throws {
        let e = BrowserEvent(.visit, at: Date(timeIntervalSince1970: 0), client: "assistant-1", ["url": "https://example.com/", "driver": "agent"])
        let o = try XCTUnwrap(JSONSerialization.jsonObject(with: JSONEncoder().encode(e)) as? [String: Any])
        XCTAssertEqual(e.client, "assistant-1"); XCTAssertEqual(Set(o.keys), ["time", "kind", "detail"], "the client stays out of the JSON")
        XCTAssertEqual(o["time"] as? String, "1970-01-01T00:00:00Z"); XCTAssertEqual(o["kind"] as? String, "browser_visit"); XCTAssertEqual((o["detail"] as? [String: String])?["driver"], "agent")
    }
}
