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

    var paused: Bool { didSet { save(paused, "paused") } }
    var notesOn: Bool { didSet { save(notesOn, "notesOn") } }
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
    private(set) var handedOff = false
    var excludedFolders: Set<String> { didSet { save(Array(excludedFolders), "excludedFolders") } }

    @ObservationIgnored private var connection: Task<Void, Never>?
    @ObservationIgnored private var client: GatewayClient?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var browser: AgentBrowser?
    @ObservationIgnored private let alert = HandoffAlert()
    @ObservationIgnored private var events = EventQueue()
    @ObservationIgnored private var sending = false
    @ObservationIgnored private let network = NWPathMonitor()
    private let defaults = UserDefaults.standard

    init() {
        paused = defaults.bool(forKey: "paused")
        notesOn = defaults.object(forKey: "notesOn") as? Bool ?? true
        browserOn = defaults.bool(forKey: "browserOn")
        excludedFolders = Set(defaults.stringArray(forKey: "excludedFolders") ?? [])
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

    /// Forgets the key here. The gateway still lists this Mac until it's
    /// removed there too.
    func unpair() {
        do { try KeyStore.delete() } catch { problem = error.localizedDescription }
        pairing = nil
        events = EventQueue()  // they belong to the old gateway's log
        browserOn = false
        reconnect()
    }

    // MARK: Notes

    func chooseNotesFolder() {
        problem = nil
        do {
            guard let url = try NotesAccess.ask() else { return }
            notesFolder = url
            notesOn = true
            loadFolders()
        } catch { problem = error.localizedDescription }
    }

    func forgetNotesFolder() {
        NotesAccess.forget()
        notesFolder = nil
        folders = []
        reconnect()
    }

    private func loadFolders() {
        guard let notesFolder else { return }
        Task {
            do { folders = try await NotesModule(root: notesFolder, excluded: []).folders() } catch {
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

    func signOutOfBrowser() {
        guard let browser else { return }
        Task { await browser.clearData() }
    }

    private func browserDid(_ event: BrowserEvent) {
        switch event.kind {
        case .handoffStart:
            handedOff = true
            if event.detail["driver"] != "human" { alert.show(reason: event.detail["reason"] ?? "") }
        case .handoffEnd:
            handedOff = false
            alert.clear()
        case .visit, .blocked: break
        }
        events.add(HelperEvent(time: event.time, kind: event.kind.rawValue, detail: event.detail))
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
            do { try await client.send(batch) } catch GatewayError.refused(400, _) {
                // The gateway will never take these, so don't block the rest.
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
        reconnect()
    }

    private var modules: [any HelperModule] {
        var on: [any HelperModule] = []
        if notesOn, let notesFolder { on.append(NotesModule(root: notesFolder, excluded: excludedFolders)) }
        if browserOn, let browser { on.append(BrowserModule(browser: browser)) }
        return on
    }

    /// Drops the connection, stopping anything in progress, and connects
    /// again with today's settings. The gateway learns what's on that way.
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
        var first = true
        network.pathUpdateHandler = { [weak self] path in
            let usable = path.status == .satisfied
            MainActor.assumeIsolated {
                defer { first = false }
                if !first, usable { self?.reconnect() }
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
