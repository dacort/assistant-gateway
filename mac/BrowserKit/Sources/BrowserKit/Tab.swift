import AppKit
import WebKit

/// The frame's document was replaced, or the page has no script (a PDF, a page still loading).
struct FrameGone: Error {}

@MainActor
final class Tab: NSObject {
    enum Load: Equatable { case idle, loading, done, failed(String), blocked(String) }

    let id: String
    let client: String
    /// Both nil while the tab is asleep. Tabs don't fall asleep under a call or a handoff, so tools use these freely
    /// after `wake`; everything that may meet a sleeping tab has to check.
    private(set) var web: WKWebView!
    private(set) var input: Input!
    unowned let owner: AgentBrowser
    let opener: String?

    var frames: [String: WKFrameInfo] = [:]
    var mainFrame: String?
    var load = Load.idle
    var unresponsive = false
    /// Who started the page that is showing. Its address may hold typed text if it was the person.
    var personNavigated = false
    /// host+path the person has already given back, so the same page doesn't ask again at once.
    var acknowledged: String?
    var shot: Snapshot?
    /// When a call or the person last used it. What the page does by itself doesn't count, or one that
    /// reloads every few minutes would never sleep.
    private(set) var lastUsed = ContinuousClock.now

    var asleep: Bool { web == nil }
    /// The page to load again after sleeping, until a page is showing.
    private(set) var saved: URL?
    private var savedTitle = ""
    /// The load under way is of `saved`.
    private var reloading = false

    private var pendingDriver = false
    /// Counts page loads, so a slow name lookup can't report on a load that has been replaced.
    private var attempt = 0
    /// Who opened it is kept with it, because a handoff can end before the visit is logged.
    private var visit: (url: URL, time: Date, person: Bool, titled: Bool)?
    /// WebKit announces the title after the load finishes, and clears it when the next page starts.
    private var title = ""
    private var titleWatch: NSKeyValueObservation?
    private var lastVisit = ""
    private var urlWatch: NSKeyValueObservation?

    init(id: String, client: String, configuration: WKWebViewConfiguration, owner: AgentBrowser, opener: String?) {
        self.id = id
        self.client = client
        self.owner = owner
        self.opener = opener
        super.init()
        revive(configuration)
    }

    func touch() { lastUsed = .now }

    /// Gives the tab a web view, with nothing loaded in it.
    func revive(_ configuration: WKWebViewConfiguration) {
        guard asleep else { return }
        let web = WKWebView(frame: NSRect(origin: .zero, size: BrowserWindow.pageSize), configuration: configuration)
        self.web = web
        input = Input(web)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsLinkPreview = false
        web.allowsBackForwardNavigationGestures = false
        // Pinch zoom breaks the conversion from page to window coordinates.
        web.allowsMagnification = false
        web.isInspectable = UserDefaults.standard.bool(forKey: AgentBrowser.inspectKey)
        // Clicks count as the person's, so pages could otherwise start playing sound from a hidden window.
        web.setAllMediaPlaybackSuspended(owner.handoff == nil)
        titleWatch = web.observe(\.title) { [weak self] w, _ in
            MainActor.assumeIsolated { if let s = self, let t = w.title, !t.isEmpty { s.title = t; s.owner.tabsChanged() } }
        }
        urlWatch = web.observe(\.url) { [weak self] _, _ in
            // Single-page apps change address without any navigation callback. The list entry appears just after the change.
            DispatchQueue.main.async { MainActor.assumeIsolated { self?.addressChanged() } }
        }
    }

    /// The address on screen, as opposed to web.url, which already shows one that is still being checked.
    var committed: URL? { web?.backForwardList.currentItem?.url ?? saved ?? (load == .done ? web?.url : nil) }
    var shownTitle: String { saved == nil ? web?.title ?? "" : savedTitle }
    static func key(_ u: URL?) -> String { (u?.host()?.lowercased() ?? "") + (u?.path() ?? "") }

    func start(_ url: URL, again: Bool = false) { reloading = again; load = .loading; pendingDriver = owner.personHas(self); web.load(URLRequest(url: url)) }

    /// Lets go of the web view, and with it the page's process. Only the address and title are kept: WebKit's own
    /// saved state could send a form again.
    func sleep() {
        guard !asleep else { return }
        (saved, savedTitle) = (committed, shownTitle)
        close()
        web = nil
        input = nil
        frames = [:]; mainFrame = nil; shot = nil
        unresponsive = false
        reloading = false
        if load == .loading { load = .idle }
        attempt += 1
        // Loading it again is a new visit.
        lastVisit = ""
    }

    func close() {
        guard !asleep else { return }
        flushVisit()
        urlWatch = nil
        titleWatch = nil
        web.navigationDelegate = nil
        web.uiDelegate = nil
        web.stopLoading()
        web.removeFromSuperview()
    }

    // MARK: script

    func js<T: Decodable & Sendable>(_ f: String, _ args: [String: Any] = [:], frame: String? = nil, as: T.Type = T.self) async throws -> T {
        guard let token = frame ?? mainFrame, let info = frames[token] else { throw FrameGone() }
        let payload = String(decoding: try JSONSerialization.data(withJSONObject: args), as: UTF8.self)
        let out: String? = try await withCheckedThrowingContinuation { c in
            let once = Once()
            // Once a page has failed to answer, don't spend the whole call waiting for it again.
            DispatchQueue.main.asyncAfter(deadline: .now() + (unresponsive ? 0.5 : 6)) { MainActor.assumeIsolated {
                if once.take() { self.unresponsive = true; c.resume(throwing: BrowserToolError.unresponsive) }
            } }
            web.callAsyncJavaScript("const a = window.__agent; return a && a.token === t ? a.call(f, JSON.parse(p)) : null", arguments: ["t": token, "f": f, "p": payload],
                                    in: info.isMainFrame ? nil : info, in: AgentBrowser.world) { r in
                guard once.take() else { return }
                self.unresponsive = false
                switch r {
                case .success(let v): c.resume(returning: v as? String)
                case .failure: c.resume(returning: nil)
                }
            }
        }
        guard let out else { if token != mainFrame { frames[token] = nil }; throw FrameGone() }
        return try JSONDecoder().decode(T.self, from: Data(out.utf8))
    }

    struct Node { let token: String; let nonce: String?; let parent: String? }
    private struct Shown: Codable { let shown: [String] }
    struct Empty: Codable, Sendable {}

    /// The frames that are really showing, outermost first, with how each one sits in its parent.
    func layout() async throws -> [Node] {
        guard let mainFrame else { throw FrameGone() }
        var out = [Node(token: mainFrame, nonce: nil, parent: nil)]
        var nonces: [String: String] = [:]
        for t in frames.keys { _ = try? await js("forget", frame: t, as: Empty.self) }
        for t in frames.keys where t != mainFrame && nonces.count < 60 {
            let n = UUID().uuidString
            if (try? await js("announce", ["n": n], frame: t, as: Empty.self)) != nil { nonces[n] = t }
        }
        if nonces.isEmpty { return out }
        await pause(0.03)
        var i = 0
        while i < out.count {
            let here = out[i]; i += 1
            for n in (try? await js("children", frame: here.token, as: Shown.self))?.shown ?? [] {
                if let t = nonces.removeValue(forKey: n) { out.append(Node(token: t, nonce: n, parent: here.token)) }
            }
        }
        return out
    }

    // MARK: visits

    private func addressChanged() {
        guard let u = committed else { return }
        owner.tabsChanged()
        guard visit == nil, AddressRules.loggable(u) != lastVisit, !lastVisit.isEmpty else { return }
        personNavigated = owner.personHas(self)
        visit = (u, .now, personNavigated, !personNavigated)
        owner.review(self)
        // Give the page a moment to set its new title.
        flushSoon(0.5)
    }

    private func flushSoon(_ s: Double) { let at = visit?.time; DispatchQueue.main.asyncAfter(deadline: .now() + s) { MainActor.assumeIsolated { if self.visit?.time == at { self.flushVisit() } } } }
    private func flushVisit() {
        guard let v = visit else { return }
        visit = nil
        let url = AddressRules.loggable(v.url)
        guard v.url.scheme?.hasPrefix("http") == true, url != lastVisit else { return }
        lastVisit = url
        var d = ["url": url, "driver": v.person ? "human" : "agent"]
        // Titles of pages the person opened often repeat what they typed, such as a search.
        if v.titled { d["title"] = title }
        owner.emit(.visit, at: v.time, client: v.person ? nil : client, d)
    }

    fileprivate func block(_ url: URL, _ why: String, mainFrame: Bool) {
        if mainFrame { load = .blocked(why) }
        let person = owner.personHas(self)
        owner.emit(.blocked, client: person ? nil : client, ["url": AddressRules.loggable(url), "reason": why, "driver": person ? "human" : "agent"])
    }
}

// MARK: - navigation

extension Tab: WKNavigationDelegate {
    func webView(_ w: WKWebView, decidePolicyFor a: WKNavigationAction, preferences p: WKWebpagePreferences,
                 decisionHandler done: @escaping @MainActor @Sendable (WKNavigationActionPolicy, WKWebpagePreferences) -> Void) {
        let main = a.targetFrame?.isMainFrame ?? true, person = owner.personHas(self)
        guard !owner.isStopped, let url = a.request.url else { return done(.cancel, p) }
        if a.shouldPerformDownload { owner.notice("The page offered a download, which this browser refuses.", on: self); return done(.cancel, p) }
        if let why = owner.address.refusal(url, mainFrame: main) { block(url, why, mainFrame: main); return done(.cancel, p) }
        // Nobody asked for this address just now when a sleeping tab loads it again, so then it holds for the person too.
        if main, !person || reloading, owner.safety.isPurchase(url: url) {
            owner.refuse(.needsPerson("this address looks like it would place an order"), on: self)
            block(url, "its address looks like it would place an order", mainFrame: true)
            return done(.cancel, p)
        }
        let host = url.host(percentEncoded: false) ?? "", exempt = host.isEmpty || owner.address.isException(url, host: host)
        if #available(macOS 15.2, *), !exempt { p.preferredHTTPSNavigationPolicy = .automaticFallbackToHTTP }
        if main { pendingDriver = person; load = .loading; attempt += 1 }
        if exempt { return done(.allow, p) }
        let n = attempt
        Task {
            let answer = await owner.resolve(host), latest = main && n == attempt
            // The site lists may have changed during the lookup.
            if owner.isStopped { return done(.cancel, p) }
            if let why = owner.address.refusal(url, mainFrame: main) { block(url, why, mainFrame: latest); return done(.cancel, p) }
            switch answer {
            case .open: return done(.allow, p)
            case .local: block(url, "this name points into the local network", mainFrame: latest)
            case .unknown: if latest { load = .failed("There is no site called \(host.prefix(253)). Check the spelling, or whether this Mac is online.") }
            case .failed: if latest { load = .failed("This Mac couldn't look up \(host.prefix(253)), so it was not opened. Try again in a moment.") }
            }
            done(.cancel, p)
        }
    }

    func webView(_ w: WKWebView, decidePolicyFor r: WKNavigationResponse, decisionHandler done: @escaping @MainActor @Sendable (WKNavigationResponsePolicy) -> Void) {
        let attached = (r.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition")?.lowercased().hasPrefix("attachment") == true
        if attached || !r.canShowMIMEType {
            owner.notice("The page offered a download, which this browser refuses.", on: self)
            if r.isForMainFrame { load = .blocked("it is a download") }
            return done(.cancel)
        }
        done(.allow)
    }

    func webView(_ w: WKWebView, didReceive c: URLAuthenticationChallenge, completionHandler done: @escaping @MainActor @Sendable (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        // Anything but the normal certificate check would mean offering a stored password or client certificate.
        done(c.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust ? .performDefaultHandling : .rejectProtectionSpace, nil)
    }

    func webView(_ w: WKWebView, didCommit n: WKNavigation!) {
        flushVisit()
        title = ""
        // A page the person opened can still have what they typed in its address and title when the assistant wakes it.
        personNavigated = pendingDriver || (reloading && personNavigated)
        saved = nil
        reloading = false
        unresponsive = false
        if let u = w.url { visit = (u, .now, pendingDriver, !personNavigated); if Self.key(u) != acknowledged { acknowledged = nil } }
        flushSoon(8)
        owner.tabsChanged()
        owner.review(self)
    }
    func webView(_ w: WKWebView, didFinish n: WKNavigation!) { load = .done; flushSoon(0.3); owner.tabsChanged(); owner.review(self) }
    func webView(_ w: WKWebView, didFail n: WKNavigation!, withError e: any Error) { failed(e) }
    func webView(_ w: WKWebView, didFailProvisionalNavigation n: WKNavigation!, withError e: any Error) { failed(e) }
    private func failed(_ e: any Error) {
        let e = e as NSError
        // Cancelled means another navigation took over; that one reports for itself.
        if case .blocked = load { return }
        if case .failed = load { return }
        if e.domain == NSURLErrorDomain && e.code == NSURLErrorCancelled { return }
        // WebKit reports a refused policy decision as "frame load interrupted".
        if e.domain == "WebKitErrorDomain" && e.code == 102 { load = .done; return }
        load = .failed(e.localizedDescription)
    }
    func webViewWebContentProcessDidTerminate(_ w: WKWebView) {
        frames = [:]; mainFrame = nil; shot = nil
        load = .failed("The page crashed. Open it again.")
    }
}

// MARK: - what pages ask for

extension Tab: WKUIDelegate {
    func webView(_ w: WKWebView, createWebViewWith c: WKWebViewConfiguration, for a: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        owner.openPopup(c, from: self)
    }
    func webViewDidClose(_ w: WKWebView) { owner.close(self) }

    func webView(_ w: WKWebView, runJavaScriptAlertPanelWithMessage m: String, initiatedByFrame f: WKFrameInfo, completionHandler done: @escaping @MainActor @Sendable () -> Void) {
        owner.dialog(m, on: self, cancel: false) { _, _ in done() }
    }
    func webView(_ w: WKWebView, runJavaScriptConfirmPanelWithMessage m: String, initiatedByFrame f: WKFrameInfo, completionHandler done: @escaping @MainActor @Sendable (Bool) -> Void) {
        owner.dialog(m, on: self, cancel: true) { ok, _ in done(ok) }
    }
    func webView(_ w: WKWebView, runJavaScriptTextInputPanelWithPrompt m: String, defaultText t: String?, initiatedByFrame f: WKFrameInfo, completionHandler done: @escaping @MainActor @Sendable (String?) -> Void) {
        owner.dialog(m, on: self, cancel: true, field: t ?? "") { ok, s in done(ok ? s : nil) }
    }
    func webView(_ w: WKWebView, runOpenPanelWith p: WKOpenPanelParameters, initiatedByFrame f: WKFrameInfo, completionHandler done: @escaping @MainActor @Sendable ([URL]?) -> Void) {
        owner.notice("The page asked for a file, which this browser refuses.", on: self)
        done(nil)
    }
    func webView(_ w: WKWebView, requestMediaCapturePermissionFor o: WKSecurityOrigin, initiatedByFrame f: WKFrameInfo, type: WKMediaCaptureType, decisionHandler done: @escaping @MainActor @Sendable (WKPermissionDecision) -> Void) {
        owner.notice("The page asked for the camera or microphone, which this browser refuses.", on: self)
        done(.deny)
    }
    @available(macOS 27.0, *)
    func webView(_ w: WKWebView, requestGeolocationPermissionFor o: WKSecurityOrigin, initiatedByFrame f: WKFrameInfo, decisionHandler done: @escaping @MainActor @Sendable (WKPermissionDecision) -> Void) {
        done(.deny)
    }
}
