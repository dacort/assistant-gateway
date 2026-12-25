import AppKit
import BrowserKit
import HelperCore
import Network
import Observation
import ServiceManagement

/// What the user has set up, and the connection that follows from it.
@MainActor @Observable
final class AppModel {
    private(set) var pairing: Pairing?
    private(set) var state = GatewayClient.State.connecting
    private(set) var log: [LogEntry] = []
    private(set) var notesFolder: URL?
    private(set) var folders: [(id: String, path: String)] = []
    var problem: String?

    var paused: Bool {
        didSet {
            defaults.set(paused, forKey: "paused")
            reconnect()
        }
    }
    /// Off until the user has picked folders and turns it on.
    var notesOn: Bool { didSet { save(notesOn, "notesOn") } }
    /// Only these are shared, so a folder made later stays private.
    var sharedFolders: Set<String> { didSet { save(Array(sharedFolders), "sharedFolders") } }
    /// Off until the user turns it on: assistants already connected to the
    /// gateway get the browser the moment it is.
    var browserOn: Bool {
        didSet {
            applyBrowserSwitch()
            save(browserOn, "browserOn")
            if browserOn { alert.askPermission() }
        }
    }
    /// The browser is waiting for the user, or the user is using it.
    private(set) var handedOff = false { didSet { showInAppSwitcher() } }
    @ObservationIgnored var settingsOpen = false { didSet { showInAppSwitcher() } }

    @ObservationIgnored private var connection: Task<Void, Never>?
    @ObservationIgnored private var client: GatewayClient?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var browser: AgentBrowser?
    @ObservationIgnored private let alert = HandoffAlert()
    @ObservationIgnored private var events = EventQueue()
    /// Names of the assistants that used the browser, by client ID.
    @ObservationIgnored private var assistants: [String: String] = [:]
    @ObservationIgnored private var sending = false
    @ObservationIgnored private let network = NWPathMonitor()
    private let defaults = UserDefaults.standard

    init() {
        paused = defaults.bool(forKey: "paused")
        notesOn = defaults.bool(forKey: "notesOn")
        sharedFolders = Set(defaults.stringArray(forKey: "sharedFolders") ?? [])
        browserOn = defaults.bool(forKey: "browserOn")
        do { pairing = try KeyStore.load() } catch { problem = error.localizedDescription }
        notesFolder = NotesAccess.saved()
        log = LogFile.load()
        alert.onOpen = { [weak self] in self?.showBrowser() }
        applyBrowserSwitch()
        watchForChanges()
        reconnect()
        loadFolders()
    }

    var status: String {
        if pairing == nil { return "Not paired with a gateway" }
        if handedOff { return "The browser is waiting for you" }
        if paused { return "Paused" }
        return switch state {
        case .connecting: "Connecting…"
        case .connected: "Connected"
        case .offline: "Not connected. Trying again…"
        case .unpaired: "Removed from the gateway"
        }
    }

    var symbol: String {
        if pairing == nil || state == .unpaired { return "point.3.connected.trianglepath.dotted" }
        if handedOff { return "hand.raised.fill" }
        if paused { return "pause.circle" }
        return state == .connected ? "point.3.filled.connected.trianglepath.dotted" : "point.3.connected.trianglepath.dotted"
    }

    // MARK: Pairing

    func pair(address: String, code: String) async {
        problem = nil
        do {
            let gateway = try Pairing.gatewayURL(from: address)
            let paired = try await GatewayClient.pair(
                gateway: gateway, code: code, name: Host.current().localizedName ?? "Mac")
            try KeyStore.save(paired)
            pairing = paired
            reconnect()
        } catch { problem = error.localizedDescription }
    }

    /// Forgets the key here and asks the gateway to stop accepting it.
    func unpair() {
        guard let old = pairing else { return }
        problem = nil
        do { try KeyStore.delete() } catch { problem = error.localizedDescription }
        pairing = nil
        browserOn = false
        events = EventQueue()  // they belong to the old gateway's log
        // Its sign-ins must not pass to whoever pairs this Mac next.
        signOutOfBrowser()
        reconnect()
        Task {
            do { try await GatewayClient.unpair(old) } catch {
                problem = "Unpaired here, but the gateway couldn't be told. Remove this Mac on its Home page too."
            }
        }
    }

    // MARK: Notes

    func chooseNotesFolder() {
        problem = nil
        do {
            guard let url = try NotesAccess.ask() else { return }
            notesFolder = url
            loadFolders()
        } catch { problem = error.localizedDescription }
    }

    func forgetNotesFolder() {
        NotesAccess.forget()
        notesFolder = nil
        folders = []
        notesOn = false
        sharedFolders = []
    }

    private func loadFolders() {
        guard let notesFolder else { return }
        Task {
            do { folders = try await NotesModule(root: notesFolder, included: []).folders() } catch {
                problem = "Notes can't be read: " + error.localizedDescription
            }
        }
    }

    // MARK: Browser

    private func applyBrowserSwitch() {
        guard browserOn else {
            browser?.stop()
            return
        }
        if let browser { return browser.start() }
        let made = AgentBrowser()
        made.onEvent = { [weak self] event in self?.browserDid(event) }
        browser = made
    }

    /// Opens the browser for the user, which pauses assistants until they
    /// give it back.
    func showBrowser() {
        NSApp.activate()
        browser?.showWindow()
    }

    /// The app lives in the menu bar, but macOS lists such apps in neither
    /// Cmd-Tab nor the Dock. While it has a window the user works in, they need
    /// a way back to it, say after copying a password elsewhere.
    private func showInAppSwitcher() {
        let policy: NSApplication.ActivationPolicy = handedOff || settingsOpen ? .regular : .accessory
        if NSApp.activationPolicy() != policy { NSApp.setActivationPolicy(policy) }
    }

    func signOutOfBrowser() {
        // Sign-ins stay on disk while the browser is off, so it may take a new one.
        let browser = browser ?? AgentBrowser()
        Task { await browser.clearData() }
    }

    private func browserDid(_ event: BrowserEvent) {
        switch event.kind {
        case .handoffStart:
            handedOff = true
            if event.detail["driver"] != "human" { alert.show(reason: event.detail["reason"] ?? "", host: event.detail["host"]) }
        case .handoffEnd:
            handedOff = false
            alert.clear()
        case .visit, .blocked: break
        }
        var detail = event.detail
        if let client = event.client, !client.isEmpty { detail["assistant"] = assistants[client] ?? client }
        events.add(HelperEvent(time: event.time, kind: event.kind.rawValue, detail: detail))
        sendEvents()
    }

    /// Sends what's waiting. Anything that doesn't arrive goes out after the
    /// next event or connection.
    private func sendEvents() {
        guard !sending, state == .connected, let client, !events.waiting.isEmpty else { return }
        sending = true
        let batch = events.take()
        let sentTo = pairing
        Task {
            var arrived = true
            do { try await client.send(batch) } catch GatewayError.refused(let status, _) where [400, 413].contains(status) {
                if pairing == sentTo { events.refused(batch) }
            } catch {
                arrived = false
                if pairing == sentTo { events.putBack(batch) }
            }
            sending = false
            if arrived { sendEvents() }
        }
    }

    // MARK: Connection

    private func save(_ value: Any, _ key: String) {
        defaults.set(value, forKey: key)
        let modules = modules
        if let client { Task { await client.update(modules: modules) } }
    }

    private var modules: [any HelperModule] {
        var on: [any HelperModule] = []
        if notesOn, !sharedFolders.isEmpty, let notesFolder { on.append(NotesModule(root: notesFolder, included: sharedFolders)) }
        if browserOn, let browser { on.append(BrowserModule(browser: browser) { [weak self] in self?.assistants[$0.clientID] = $0.name }) }
        return on
    }

    /// Drops the connection, stopping anything in progress, and starts over.
    func reconnect() {
        connection?.cancel()
        connection = nil
        client = nil
        generation += 1
        guard let pairing, !paused else { return }
        state = .connecting
        let mine = generation
        let client = GatewayClient(
            pairing: pairing,
            version: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev",
            modules: modules,
            onState: { [weak self] state in
                Task { @MainActor in
                    // A connection that was replaced has nothing more to say.
                    if let self, self.generation == mine {
                        self.state = state
                        self.sendEvents()
                    }
                }
            },
            onLog: { [weak self] entry in Task { @MainActor in self?.record(entry) } })
        self.client = client
        connection = Task { await client.run() }
    }

    private func record(_ entry: LogEntry) {
        log.insert(entry, at: 0)
        log = Array(log.prefix(LogFile.limit))
        LogFile.save(log)
    }

    /// Sleep and network changes leave connections that look alive but
    /// aren't, so start over rather than wait for them to time out.
    private func watchForChanges() {
        NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification, object: nil, queue: .main
        ) { [weak self] _ in MainActor.assumeIsolated { self?.reconnect() } }
        var last: String?
        network.pathUpdateHandler = { [weak self] path in
            // Updates also come when nothing we depend on changed, and
            // reconnecting would cut off whatever is running.
            let usable = path.status == .satisfied
            let route = "\(path.status) \(path.availableInterfaces.first?.name ?? "") \(path.gateways)"
            MainActor.assumeIsolated {
                defer { last = route }
                if let last, last != route, usable { self?.reconnect() }
            }
        }
        network.start(queue: .main)
    }

    // MARK: Login item

    var opensAtLogin: Bool {
        get { SMAppService.mainApp.status == .enabled }
        set {
            do { try newValue ? SMAppService.mainApp.register() : SMAppService.mainApp.unregister() } catch {
                problem = error.localizedDescription
            }
        }
    }
}
