import AppKit
import WebKit

/// The one window that holds every tab. It is either parked off-screen while the assistant works, or
/// shown to the person during a handoff.
@MainActor
final class BrowserWindow: NSWindow, NSWindowDelegate {
    static let pageSize = NSSize(width: 1280, height: 850)
    private static let barHeight: CGFloat = 44

    var onGiveBack: (() -> Void)?
    var onPickTab: ((String) -> Void)?
    private(set) var parked = true
    var shownHost: String { host.stringValue }
    var shownAddress: String { address.stringValue }
    var pickable: [String] { picker.itemArray.compactMap { $0.representedObject as? String } }

    private let host = NSTextField(labelWithString: "")
    private let address = NSTextField(labelWithString: "")
    private let reason = NSTextField(labelWithString: "")
    private let picker = NSPopUpButton(frame: .zero, pullsDown: false)
    private let page = NSView()
    private var previousApp: NSRunningApplication?

    // WebKit stops drawing and ignores hover in a window it thinks is hidden or inactive, and it asks the
    // window. This is observed behaviour, not a documented contract; the harness "live" check guards it.
    override var isKeyWindow: Bool { parked || super.isKeyWindow }
    override var isMainWindow: Bool { parked || super.isMainWindow }
    override var occlusionState: NSWindow.OcclusionState { parked ? [.visible] : super.occlusionState }
    // A parked window that could really become key would swallow what the person types elsewhere in this app.
    override var canBecomeKey: Bool { !parked }
    override var canBecomeMain: Bool { !parked }
    // AppKit otherwise drags titled windows back on screen.
    override func constrainFrameRect(_ r: NSRect, to s: NSScreen?) -> NSRect { parked ? r : super.constrainFrameRect(r, to: s) }

    init() {
        let size = NSSize(width: Self.pageSize.width, height: Self.pageSize.height + Self.barHeight)
        super.init(contentRect: NSRect(origin: .zero, size: size), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        title = "Assistant's browser"
        isReleasedWhenClosed = false
        isRestorable = false
        tabbingMode = .disallowed
        minSize = NSSize(width: 640, height: 480)
        delegate = self
        build()
        NotificationCenter.default.addObserver(self, selector: #selector(screensChanged), name: NSApplication.didChangeScreenParametersNotification, object: nil)
        park()
    }

    private func build() {
        let back = NSButton(title: "Give it back", target: self, action: #selector(giveBack))
        back.bezelStyle = .push
        back.setAccessibilityHelp("Hides this window and lets the assistant continue")
        // The end of a host says who runs the site, so that part always stays visible.
        host.lineBreakMode = .byTruncatingHead
        host.font = .boldSystemFont(ofSize: NSFont.systemFontSize)
        host.isSelectable = true
        address.lineBreakMode = .byTruncatingTail
        address.textColor = .secondaryLabelColor
        address.isSelectable = true
        reason.lineBreakMode = .byTruncatingTail
        picker.target = self
        picker.action = #selector(pickTab)
        let place = NSStackView(views: [host, address])
        place.alignment = .firstBaseline
        place.spacing = 8
        let texts = NSStackView(views: [reason, place])
        texts.orientation = .vertical
        texts.alignment = .leading
        texts.spacing = 1
        for v in [address, reason] { v.setContentCompressionResistancePriority(.defaultLow, for: .horizontal) }
        host.setContentCompressionResistancePriority(.defaultHigh, for: .horizontal)
        texts.setHuggingPriority(.defaultLow, for: .horizontal)
        picker.widthAnchor.constraint(lessThanOrEqualToConstant: 240).isActive = true
        let bar = NSStackView(views: [texts, picker, back])
        bar.edgeInsets = NSEdgeInsets(top: 4, left: 12, bottom: 4, right: 12)
        let root = NSView()
        for v in [bar, page] { v.translatesAutoresizingMaskIntoConstraints = false; root.addSubview(v) }
        NSLayoutConstraint.activate([
            bar.topAnchor.constraint(equalTo: root.topAnchor), bar.leadingAnchor.constraint(equalTo: root.leadingAnchor), bar.trailingAnchor.constraint(equalTo: root.trailingAnchor),
            bar.heightAnchor.constraint(equalToConstant: Self.barHeight),
            page.topAnchor.constraint(equalTo: bar.bottomAnchor), page.bottomAnchor.constraint(equalTo: root.bottomAnchor),
            page.leadingAnchor.constraint(equalTo: root.leadingAnchor), page.trailingAnchor.constraint(equalTo: root.trailingAnchor),
        ])
        contentView = root
    }

    // MARK: contents

    func holds(_ tab: WKWebView) -> Bool { tab.superview === page }
    func show(tab: WKWebView?) {
        guard tab == nil || page.subviews.first !== tab else { return }
        page.subviews.forEach { $0.removeFromSuperview() }
        guard let tab else { return }
        page.layoutSubtreeIfNeeded()
        tab.frame = page.bounds
        tab.autoresizingMask = [.width, .height]
        page.addSubview(tab)
        makeFirstResponder(tab)
    }

    /// In place of a page that isn't there.
    func show(message: String) {
        show(tab: nil)
        let text = NSTextField(wrappingLabelWithString: message)
        text.alignment = .center
        text.textColor = .secondaryLabelColor
        text.translatesAutoresizingMaskIntoConstraints = false
        page.addSubview(text)
        NSLayoutConstraint.activate([
            text.centerXAnchor.constraint(equalTo: page.centerXAnchor), text.centerYAnchor.constraint(equalTo: page.centerYAnchor),
            text.widthAnchor.constraint(lessThanOrEqualToConstant: 480),
        ])
    }

    func update(url: URL?, tabs: [(id: String, title: String)], active: String?) {
        var full = url.flatMap { URLComponents(url: $0, resolvingAgainstBaseURL: false) }
        // "https://bank.example@evil.example" would show another site's name.
        full?.user = nil; full?.password = nil
        host.stringValue = url?.host() ?? (url == nil ? "No page yet" : "")
        host.toolTip = host.stringValue
        address.stringValue = full?.string ?? ""
        picker.isHidden = tabs.count < 2
        picker.removeAllItems()
        for t in tabs {
            // addItem(withTitle:) drops duplicates, and two tabs can share a title.
            let i = NSMenuItem(title: t.title.isEmpty ? "New tab" : String(t.title.prefix(60)), action: nil, keyEquivalent: "")
            i.representedObject = t.id
            picker.menu?.addItem(i)
            if t.id == active { picker.select(i) }
        }
    }

    // MARK: parking

    func park() {
        let wasShown = !parked, wasActive = NSApp.isActive
        parked = true
        // Ordering out drops real key status, so typing can't keep going into the page.
        if wasShown { orderOut(nil) }
        // Off-screen windows still show up in Mission Control and the window cycle unless told not to.
        collectionBehavior = [.transient, .ignoresCycle]
        isExcludedFromWindowsMenu = true
        // The same page size every time, whatever the person did to the window.
        setContentSize(NSSize(width: Self.pageSize.width, height: Self.pageSize.height + Self.barHeight))
        moveOffscreen()
        orderFrontRegardless()
        refreshLiveness()
        if wasShown, wasActive, !NSApp.windows.contains(where: { $0 !== self && $0.isVisible && $0.canBecomeKey }) {
            if let p = previousApp, !p.isTerminated { p.activate() } else { NSApp.deactivate() }
        }
        previousApp = nil
    }

    /// Brings the window forward. Only `activate` takes the keyboard, because an automatic handoff can
    /// happen while the person is typing something else.
    func present(reason text: String, activate: Bool) {
        reason.stringValue = text
        reason.toolTip = text
        if parked {
            let front = NSWorkspace.shared.frontmostApplication
            previousApp = front == .current ? nil : front
            orderOut(nil)
            parked = false
            collectionBehavior = [.managed, .moveToActiveSpace]
            isExcludedFromWindowsMenu = false
            if let area = (NSScreen.main ?? NSScreen.screens.first)?.visibleFrame {
                let size = NSSize(width: min(frame.width, area.width), height: min(frame.height, area.height))
                setFrame(NSRect(x: area.midX - size.width / 2, y: area.midY - size.height / 2, width: size.width, height: size.height), display: true)
            }
        }
        if activate { NSApp.activate(); makeKeyAndOrderFront(nil) } else { orderFrontRegardless(); NSApp.requestUserAttention(.informationalRequest) }
        refreshLiveness()
    }

    private func moveOffscreen() {
        let all = NSScreen.screens.reduce(NSRect.zero) { $0.union($1.frame) }
        setFrameOrigin(NSPoint(x: all.maxX + 4000, y: all.maxY + 4000))
    }

    private func refreshLiveness() {
        let n = NotificationCenter.default
        n.post(name: isKeyWindow ? NSWindow.didBecomeKeyNotification : NSWindow.didResignKeyNotification, object: self)
        n.post(name: NSWindow.didChangeOcclusionStateNotification, object: self)
    }

    @objc private func screensChanged() { if parked { moveOffscreen() } }
    @objc private func giveBack() { onGiveBack?() }
    @objc private func pickTab() { if let id = picker.selectedItem?.representedObject as? String { onPickTab?(id) } }
    func windowShouldClose(_ sender: NSWindow) -> Bool { onGiveBack?(); return false }

    func tearDown() {
        NotificationCenter.default.removeObserver(self)
        show(tab: nil)
        orderOut(nil)
    }
}
