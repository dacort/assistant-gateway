import Foundation

/// What the page script reports about an element the assistant is about to activate.
struct ElementFacts: Codable, Sendable, Equatable {
    var tag = ""
    var type = ""
    var role = ""
    /// Every text a person or screen reader could know it by: label, visible text, value, title, alt.
    var names: [String] = []
    /// id, name and test attributes, which often say "buy-now" when the label is an image.
    var ids: [String] = []
    var href: String?
    var submits = false
    var formAction: String?
    /// The form holds a password, one-time-code or card field.
    var formPrivate = false

    /// A link that only opens an address, as opposed to a control that runs code or submits.
    var isPlainLink: Bool {
        guard tag == "a", role != "button", let href else { return false }
        return href.hasPrefix("http")
    }
    /// Picking an option is not a commitment, whatever the option is called ("Subscribe & save").
    var isChoice: Bool { ["radio", "checkbox", "tab", "option", "switch"].contains(role) || ["radio", "checkbox"].contains(type) || tag == "option" }
}

enum PageKind: String, Sendable { case signIn = "sign_in", checkout, payment }

/// Pattern tables that decide what the assistant must leave to a person. Best effort by nature: a page
/// can label anything any way it likes. Add cases to the tables, and to SafetyRulesTests, not to the code.
struct SafetyRules: Sendable {
    static let standard = SafetyRules()

    // MARK: tables

    /// Names that commit to a purchase on any element, links included.
    static let purchaseNames = [
        #"\b(buy|purchase|order|pay|shop) (it |this )?now\b"#,
        #"\b(1|one)[ -]?click\b"#,
        #"\b(place|submit|complete|confirm|finali[sz]e|finish|review and place|send) (and pay |& pay )?(my |your |the |this )?(order|purchase|payment|checkout|booking|reservation|subscription|bid|donation|transaction|transfer)\b"#,
        #"\b(confirm|agree|accept|continue|book|reserve|review|order|submit|save) (and|&|\+) (pay|buy|subscribe|purchase|order|place order)\b"#,
        #"\b(buy|pay|check ?out|purchase|order|subscribe|donate) (with|using|via) "#,
        #"\bpay [$€£¥]? ?\d"#, #"\bbuy for [$€£¥]"#, #"\bcommit to (buy|purchase)\b"#,
        #"\b(jetzt|sofort) (kaufen|bestellen|bezahlen)\b"#, #"\b(zahlungs|kosten)pflichtig\b"#,
        #"\bacheter maintenant\b"#, #"\b(passer|valider|confirmer) (la |ma |votre )?commande\b"#, #"\bpayer maintenant\b"#,
        #"\b(comprar|pagar) (ahora|ya|agora)\b"#, #"\b(realizar|finalizar|confirmar) (el |la |o |a )?(pedido|compra|pago|pagamento)\b"#,
        #"\b(acquista|compra|paga) (ora|adesso|subito)\b"#, #"\b(nu kopen|bestelling plaatsen|nu betalen)\b"#,
        #"(今すぐ買う|注文を確定|立即购买|立即購買|提交订单|바로구매)"#,
    ]
    /// Shorter names that commit on a button, but on a plain link usually just open a page ("Buy" on a product menu).
    static let purchaseButtonNames = [
        #"^buy\b(?! (new|used|again|online pick|guide|box|options))"#, #"^purchase\b(?! (history|protection|details|options))"#,
        #"^(pre[ -]?)order( (today|online|here))?( (for )?[$€£].*)?$"#, #"^order$"#,
        #"^pay\b(?! (stub|scale|history|period|over time))"#, #"\bsubscribe\b"#, #"^donate\b"#, #"^(place )?bid\b"#,
        #"\b(start|begin|activate|claim|get)\b.{0,20}\b(free )?trial\b"#, #"\btry\b.{0,20}\bfree\b"#,
        #"^(start|activate|renew|upgrade)( (my|your|to))?.{0,20}\b(subscription|membership|plan|premium|pro)\b"#,
        #"^(join|get) .{0,30}[$€£]\d"#, #"^(rent|get it) .{0,20}[$€£]\d"#, #"^send (money|payment)"#,
        #"^(kaufen|bestellen|bezahlen|abonnieren|acheter|commander|payer|s'abonner|comprar|pagar|suscribirse|acquista|ordina|paga|kopen|betalen)$"#,
    ]
    /// Putting something in a cart is allowed, and wins over the button list above.
    static let cartNames = [
        #"\b(add|added|adding)\b.{0,40}\b(to|in)\b.{0,12}\b(cart|bag|basket|trolley|list|wish ?list|registry|favou?rites)\b"#,
        #"\bin den (warenkorb|einkaufswagen)\b"#, #"\bajouter au panier\b"#, #"\b(añadir|agregar) (al|a la) (carrito|cesta)\b"#,
        #"\baggiungi al carrello\b"#, #"\badicionar ao carrinho\b"#, #"\bin winkelwagen\b"#,
    ]
    /// Names that send, post, delete, move money or book. The whole name has to match, give or take symbols and a
    /// shortcut in brackets, so "Posts", "Post code" and "Search messages" stay usable. Never applied to plain links.
    static let commitNames: [(why: String, names: [String])] = [
        ("it looks like it would send or post something", [
            #"(re)?send( (it|this|now|again|anyway|all))*"#, #"(re)?send( (a|an|the|my|your|this))?( \w+)? (message|email|e-mail|mail|reply|text|sms|dm|invites?|invitations?|request|feedback|comment|letter|note|application|enquiry|inquiry|response|report|form)( now)?"#,
            #"(send|post|publish|submit) (to|as|and|&) .{1,60}"#, #"schedule (send|post|message|email)"#,
            #"post( (it|this|now|all|anonymously))*"#, #"post( (a|an|the|my|your|this))?( \w+)? (comment|reply|answer|question|review|message|update|status|tweet|photo|video|story|thread|article|listing)( now)?"#,
            #"publish( (it|this|now|all|changes|anyway))*"#, #"publish( (a|an|the|my|your|this))? (post|page|article|site|story|video|review|comment|release|listing|draft)( now)?"#,
            #"(re)?tweet( (it|this|all|now))*"#, #"repost( (it|this|now))*"#,
            #"submit( (a|an|the|my|your|this))?( \w+)? (application|comment|reply|review|answer|post|request|form|feedback|claim|response|enquiry|inquiry|ticket|report|message|question|complaint|listing|rating|vote)( now)?"#,
            #"((nachricht|e-mail|kommentar|bewerbung) )?(senden|absenden|abschicken|verschicken)"#, #"((beitrag|kommentar) )?(posten|veröffentlichen)"#,
            #"(envoyer|publier)( (le|la|un|une|mon|ma|votre))?( (message|e-mail|commentaire|avis|candidature))?"#,
            #"(enviar|publicar)( (el|la|un|una|o|a|um|uma|mi|tu))?( (mensaje|mensagem|correo|e-mail|comentario|comentário|solicitud|reseña))?"#,
            #"(invia|pubblica)( (il|la|un))?( (messaggio|e-mail|commento|candidatura|recensione))?"#, #"((bericht|reactie) )?(verzenden|versturen|plaatsen)"#, #"verstuur"#,
            #"(メッセージを)?(送信|投稿)(する)?"#, #"(公開|ツイート|ポスト)(する)?"#, #"(发送|發送|傳送|发布|發佈|發布|发表|發表|提交申请)(消息|訊息)?"#, #"(메시지 )?(보내기|전송|게시|게시하기)"#,
        ]),
        ("it looks like it would delete or cancel something", [
            #"(yes,? )?(permanently )?(delete|close|deactivate|remove|erase|terminate) (my |your |this |the )?(\w+ )?(accounts?|profile|memberships?|subscriptions?)( .{1,40})?"#,
            #"(yes,? )?cancel (my |your |this |the )?(\w+ )?(accounts?|memberships?|subscriptions?|orders?|bookings?|reservations?|appointments?|trip|flight|plan|trial)( .{1,40})?"#,
            #"empty (the )?(trash|bin|recycle bin)( now)?"#,
            #"((mein |das )?konto|abo|abonnement) (löschen|kündigen)"#, #"(jetzt )?kündigen"#, #"(supprimer|fermer) (mon |le |votre )?compte"#, #"(annuler|résilier) (ma |mon |la |l')?(commande|abonnement|réservation)"#,
            #"(eliminar|borrar|cancelar|excluir|cerrar) (mi |la |el |tu |minha |a |o )?(cuenta|conta|suscripción|assinatura|pedido|reserva)"#, #"(elimina|annulla|disdici) (il |l'|la )?(tuo |mio )?(account|ordine|abbonamento|prenotazione)"#,
            #"(アカウントを?削除|退会|解約)(する)?"#, #"(删除|刪除|注销|註銷)(账户|账号|帳戶|帳號)"#, #"(계정 삭제|회원 ?탈퇴)"#,
        ]),
        ("it looks like it would move money", [
            #"transfer( (it|now|money|funds|cash|balance))*"#, #"transfer .{0,20}[$€£¥] ?\d.*"#, #"(make|send|start|schedule|initiate)( (a|an|the|this|my))? (transfer|payment|wire|wire transfer)( now)?"#,
            #"withdraw( (it|now|money|funds|cash))*"#, #"(jetzt )?(geld )?überweisen"#, #"(faire|effectuer) (un |le )?virement"#, #"transferir( (dinero|dinheiro|fondos|ahora|agora))?"#, #"(trasferisci|invia) denaro"#, #"(geld )?overmaken"#, #"(振り込む|振込する|转账|轉帳|송금|이체)"#,
        ]),
        ("it looks like it would book something", [
            #"book( (it|this|now|today|instantly))+"#, #"book (this|the|my|your) .{1,40}"#, #"book( (a|an))? (table|room|appointment|seat)( now)?"#, #"instant book"#,
            #"reserve( (it|this|now|today|instantly))*"#, #"reserve( (a|an|the|my|your|this))? .{1,40}"#, #"request (to (book|reserve)|(a |this )?(booking|reservation|appointment))"#, #"schedule( (a|an|the|my|this))? (appointment|visit|viewing|tour|pickup|test drive)"#,
            #"(jetzt |verbindlich )?(buchen|reservieren)"#, #"réserver( maintenant)?"#, #"reservar( (ahora|agora|ya))?"#, #"prenota( (ora|adesso|subito))?"#, #"(nu )?(boeken|reserveren)"#, #"(予約する|予約を確定|立即预订|立即預訂|예약하기)"#,
        ]),
    ]
    /// Also the name of a control that only opens a form, or of a category, so they count on a submit button only.
    static let commitOnSubmitNames = [#"(reply|comment|respond|book|contact)( all)?"#, #"add( (a|your))? (comment|reply|review)"#, #"(antworten|kommentieren|répondre|commenter|responder|comentar|rispondi|commenta|beantwoorden|返信|回复|回覆|답글)"#]
    /// Allowed for a line in a cart, which is as easy to put back.
    static let deleteNames = [
        #"(yes,? )?(permanently )?delete( .{1,60})?"#, #"(endgültig )?löschen"#, #"supprimer( définitivement)?"#, #"(eliminar|borrar|excluir|apagar)"#, #"elimina"#, #"verwijderen"#, #"(削除|删除|刪除|삭제)(する|하기)?"#,
    ]
    static let cartAddresses = [#"/([a-z]*[-_])?(my|shopping|view)?[-_]?(cart|basket|bag|trolley|warenkorb|panier|carrito|cesta|carrello|carrinho|winkelwagen)([/.;?]|$)"#]
    static let cartHosts = [#"^(cart|basket)\."#]
    static let cartWords = [#"\b(cart|bag|basket|trolley|warenkorb|einkaufswagen|panier|carrito|cesta|carrello|carrinho|winkelwagen)\b"#]

    /// Matched after splitting camelCase and punctuation into words, so submit.placeOrder reads "submit place order".
    static let purchaseIDs = [
        #"\bbuy ?(it ?)?now\b"#, #"\bplace ?(your ?|my ?)?order\b"#, #"\b(one|1) ?click\b"#, #"\bsubmit ?(order|payment|purchase)\b"#,
        #"\b(complete|confirm|finali[sz]e) ?(order|purchase|payment)\b"#, #"\bpay ?now\b"#,
        #"\b(paypal|apple ?pay|google ?pay|gpay|shop ?pay|amazon ?pay|venmo|klarna|afterpay) ?(express ?)?(button|btn|checkout)\b"#, #"\bturbo ?checkout\b"#,
    ]
    /// Addresses where arriving is the purchase. Matched against "/path?query", lowercased.
    static let purchaseURLs = [
        #"/(place|submit|confirm|complete|finali[sz]e|create)[-_]?(your)?(order|purchase|payment)([/?.;]|$)"#,
        #"/(buy|pay|order)[-_]?now([/?.;]|$)"#, #"/(one|1)[-_]?click([-_]?(buy|order|checkout|purchase))?([/?.;]|$)"#,
        #"/checkout/turbo-initiate"#, #"/gp/buy/[^?]*(place-order|turbo)"#,
        #"[?&](is)?(buy_?now|one_?click|place_?order)=(1|true|yes)"#,
    ]
    /// Hosts whose frames are payment buttons or card forms; nothing inside may be clicked.
    static let paymentHosts = [
        #"(^|\.)paypal\.com$"#, #"(^|\.)paypalobjects\.com$"#, #"^(js|checkout|buy|hooks|pay)\.stripe\.com$"#, #"^pay\.google\.com$"#,
        #"(^|\.)braintreegateway\.com$"#, #"(^|\.)braintree-api\.com$"#, #"(^|\.)adyen\.com$"#, #"(^|\.)klarna\.com$"#, #"(^|\.)afterpay\.com$"#,
        #"(^|\.)affirm\.com$"#, #"^shop\.app$"#, #"^payments(-[a-z]+)?\.amazon\.[a-z.]+$"#, #"(^|\.)squareup\.com$"#, #"(^|\.)checkout\.com$"#, #"^pay\.shopify\.com$"#,
    ]
    static let signInHosts = [
        #"^(accounts?|login|log-in|signin|sign-in|signon|auth|sso|idp|passport|appleid|idmsa)\."#, #"\.(okta|auth0|onelogin)\.com$"#, #"\.b2clogin\.com$"#,
    ]
    static let signInPaths = [
        #"/(sign[-_]?(in|on|up)|log[-_]?(in|on)|sso|saml2?|authenticate|authentication)([/.;]|$)"#,
        #"/ap/(signin|register|mfa|cvf|forgotpassword)"#, #"/(session|sessions)/new([/.;]|$)"#, #"/oauth2?/(v\d+/)?(authorize|auth)([/.;]|$)"#,
        #"/(create|register|new)[-_]?account([/.;]|$)"#, #"/(account|accounts|user|users|customer|customers|member|members)/(register|create|new|login|signin|sign_in|verify)([/.;]|$)"#,
        #"/(forgot|reset|change)[-_]?(your[-_]?)?password([/.;]|$)"#, #"/(two[-_]?factor|2fa|mfa|otp)([/.;]|$)"#, #"/wp-login\.php"#,
    ]
    static let checkoutPaths = [
        #"/(my|secure|express|guest|onepage|one-page)?[-_]?checkouts?([/.;]|$)"#, #"/checkout(shipping|payment|review|billing)[a-z]*view"#,
        #"/gp/buy/"#, #"/(order[-_]?review|review[-_]?order|place[-_]?order)([/.;]|$)"#, #"/rxo([/.;]|$)"#,
    ]
    static let checkoutHosts = [#"^(checkout|securecheckout)\."#, #"^pay\.ebay\."#]
    static let paymentPaths = [
        #"/(payment|pay|billing)([/.;]|$)"#, #"/(account|user|checkout|settings|wallet)/(payments?|payment-methods?|cards?|billing)([/.;]|$)"#,
        #"/(payment[-_]?methods?|add[-_]?card|add[-_]?payment)([/.;]|$)"#,
    ]
    /// Carts that live under a checkout-looking address.
    static let cartPaths = [#"/checkout/cart([/.;]|$)"#, #"/checkoutcart(display)?view"#]
    /// Pages about signing in or paying rather than for it. Visible fields still trigger a handoff there.
    static let readingHosts = [#"^(docs?|developers?|help|support|learn|blog|wiki|community|forum|news|status)\."#, #"(^|\.)(wikipedia|stackoverflow|stackexchange)\.(org|com)$"#]
    static let readingPaths = [#"^/([a-z]{2}(-[a-z]{2})?/)?(docs?|help|support|blog|wiki|learn|guides?|articles?|news|documentation)/"#]

    /// Form fields whose contents never leave the page and which the assistant can't type into. These run
    /// as JavaScript regexes on each attribute, split into lowercase words, so keep to syntax both engines share.
    static let privateFieldNames = [
        #"\bpass ?(word|code|phrase|wd)\b"#, #"\bpwd\b"#, #"\bone ?time\b"#, #"\botp\b"#, #"\b(2fa|mfa|totp)\b"#,
        #"\b(verification|authentication|authenticator|auth|login|security|sms|access|confirmation) ?(code|pin|token)\b"#,
        #"\b(cvv|cvc|csc|cvn|cid) ?2?\b"#, #"\bcard ?(number|num|no|cvv|cvc|code|pin)\b"#, #"\bcc ?(number|num|no|exp|csc|cvv|cvc|name|month|year)\b"#,
        #"\b(credit|debit) ?card\b"#, #"\bname on card\b"#, #"\bcardholder\b"#, #"\b(exp|expiry|expiration|expires) ?(date|month|year|mm|yy)?$"#,
        #"\b(iban|routing ?number|bank ?account|account ?number|sort ?code|swift ?code)\b"#, #"\b(ssn|social ?security|tax ?id|passport ?number)\b"#,
        #"^pin$"#, #"\bpin ?number\b"#, #"\b(secret|private|recovery|backup|seed) ?(key|code|phrase|answer)\b"#, #"\bapi ?key\b"#,
    ]
    static let privateAutocomplete = [#"(^|\s)(current-password|new-password|one-time-code)(\s|$)"#, #"(^|\s)cc-"#]

    // MARK: matching

    private let table = Table()
    private struct Table: Sendable {
        let purchaseNames = compile(SafetyRules.purchaseNames), buttonNames = compile(SafetyRules.purchaseButtonNames), cartNames = compile(SafetyRules.cartNames)
        let ids = compile(SafetyRules.purchaseIDs), urls = compile(SafetyRules.purchaseURLs), paymentHosts = compile(SafetyRules.paymentHosts)
        let signInHosts = compile(SafetyRules.signInHosts), signInPaths = compile(SafetyRules.signInPaths)
        let checkoutHosts = compile(SafetyRules.checkoutHosts), checkoutPaths = compile(SafetyRules.checkoutPaths), paymentPaths = compile(SafetyRules.paymentPaths)
        // Trailing brackets hold a shortcut, as in "Send (⌘Enter)".
        private static func whole(_ p: [String]) -> [NSRegularExpression] { compile(p.map { #"^[^\p{L}\p{N}]*("# + $0 + #")( ?\([^)]{1,30}\))?[^\p{L}\p{N}]*$"# }) }
        let commits = SafetyRules.commitNames.map { (why: $0.why, names: whole($0.names)) }, onSubmit = whole(SafetyRules.commitOnSubmitNames), deletes = whole(SafetyRules.deleteNames)
        let cartAddresses = compile(SafetyRules.cartAddresses), cartHosts = compile(SafetyRules.cartHosts), cartWords = compile(SafetyRules.cartWords)
        let cartPaths = compile(SafetyRules.cartPaths), readingHosts = compile(SafetyRules.readingHosts), readingPaths = compile(SafetyRules.readingPaths)
    }
    private static func compile(_ p: [String]) -> [NSRegularExpression] { p.map { try! NSRegularExpression(pattern: $0) } }
    private static func any(_ rules: [NSRegularExpression], _ s: String) -> Bool {
        rules.contains { $0.firstMatch(in: s, range: NSRange(s.startIndex..., in: s)) != nil }
    }

    static func words(_ s: String) -> String {
        // Compatibility mapping folds full-width and styled letters; format characters are invisible separators.
        let folded = String(String.UnicodeScalarView(s.precomposedStringWithCompatibilityMapping.unicodeScalars.filter { $0.properties.generalCategory != .format }))
        return folded.lowercased().replacingOccurrences(of: "’", with: "'").split(whereSeparator: \.isWhitespace).joined(separator: " ")
    }
    static func identifierWords(_ s: String) -> String {
        s.replacingOccurrences(of: "([a-z0-9])([A-Z])", with: "$1 $2", options: .regularExpression).lowercased()
            .split { !$0.isLetter && !$0.isNumber }.joined(separator: " ")
    }

    func isPurchase(url: URL) -> Bool { Self.any(table.urls, Self.pathAndQuery(url)) }

    func pageKind(_ url: URL) -> PageKind? {
        guard ["http", "https"].contains(url.scheme ?? ""), let host = url.host()?.lowercased() else { return nil }
        let path = url.path().lowercased()
        if Self.any(table.signInHosts, host) { return .signIn }
        if Self.any(table.checkoutHosts, host) || Self.any(table.paymentHosts, host) && path.count > 1 && !Self.any(table.readingPaths, path) { return .checkout }
        if Self.any(table.readingHosts, host) || Self.any(table.readingPaths, path) || Self.any(table.cartPaths, path) { return nil }
        if Self.any(table.checkoutPaths, path) { return .checkout }
        if Self.any(table.signInPaths, path) { return .signIn }
        if Self.any(table.paymentPaths, path) { return .payment }
        return nil
    }

    /// Why activating these elements needs a person, or nil. `chain` runs from what is under the
    /// pointer outwards, because a click on a card can land on the button inside it.
    func refusal(_ chain: [ElementFacts], page: URL?, frame: URL?) -> String? {
        if let h = frame?.host()?.lowercased(), h != page?.host()?.lowercased(), Self.any(table.paymentHosts, h) { return "it is part of a payment form" }
        for e in chain {
            let names = e.names.map(Self.words)
            if names.contains(where: { Self.any(table.purchaseNames, $0) }) || e.ids.map(Self.identifierWords).contains(where: { Self.any(table.ids, $0) }) {
                return "it looks like it would buy or pay for something"
            }
            if let t = e.isPlainLink ? e.href : (e.submits ? e.formAction : nil), let u = URL(string: t), isPurchase(url: u) {
                return "its address looks like it would place an order"
            }
            if e.isPlainLink || e.isChoice { continue }
            if e.formPrivate && (e.submits || e.tag == "button" || e.role == "button") { return "it submits a sign-in or payment form" }
            if names.contains(where: { Self.any(table.cartNames, $0) }) { continue }
            if names.contains(where: { Self.any(table.buttonNames, $0) }) { return "it looks like it would buy, pay or subscribe" }
            if let why = commitment(e, names, page: page) { return why }
        }
        return nil
    }

    /// Sending, deleting and booking can't be taken back, so they are the person's too.
    private func commitment(_ e: ElementFacts, _ names: [String], page: URL?) -> String? {
        for (why, rules) in table.commits where names.contains(where: { Self.any(rules, $0) }) { return why }
        if e.submits, names.contains(where: { Self.any(table.onSubmit, $0) }) { return "it looks like it would send, post or book something" }
        if names.contains(where: { Self.any(table.deletes, $0) }), !(names.contains { Self.any(table.cartWords, $0) }), !isCart(page) { return table.commits[1].why }
        return nil
    }
    private func isCart(_ u: URL?) -> Bool {
        guard let u, let host = u.host()?.lowercased() else { return false }
        return Self.any(table.cartHosts, host) || Self.any(table.cartAddresses, u.path().lowercased()) || Self.any(table.cartPaths, u.path().lowercased())
    }

    /// On a sign-in, checkout or payment page the assistant may read and leave, but not act.
    func refusalOnPrivatePage(_ kind: PageKind, _ chain: [ElementFacts]) -> String? {
        chain.first(where: { $0.isPlainLink || $0.submits || $0.tag == "button" || $0.role == "button" })?.isPlainLink == true
            ? nil : "this is a \(kind.label) page"
    }

    private static func pathAndQuery(_ u: URL) -> String { (u.path() + (u.query().map { "?" + $0 } ?? "")).lowercased() }
}

extension PageKind {
    var label: String { switch self { case .signIn: "sign-in"; case .checkout: "checkout"; case .payment: "payment" } }
    func handoffReason(_ host: String) -> String {
        let site = host.isEmpty ? "This page" : host
        return switch self {
        case .signIn: "\(site) asks you to sign in."
        case .checkout: "\(site) is showing a checkout page. Placing the order is up to you."
        case .payment: "\(site) asks for payment details."
        }
    }
}
