import AppKit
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

    @ObservationIgnored private var connection: Task<Void, Never>?
    @ObservationIgnored private var client: GatewayClient?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private let network = NWPathMonitor()
    private let defaults = UserDefaults.standard

    init() {
        paused = defaults.bool(forKey: "paused")
        notesOn = defaults.bool(forKey: "notesOn")
        sharedFolders = Set(defaults.stringArray(forKey: "sharedFolders") ?? [])
        do { pairing = try KeyStore.load() } catch { problem = error.localizedDescription }
        notesFolder = NotesAccess.saved()
        log = LogFile.load()
        watchForChanges()
        reconnect()
        loadFolders()
    }

    var status: String {
        if pairing == nil { return "Not paired with a gateway" }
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

    // MARK: Connection

    private func save(_ value: Any, _ key: String) {
        defaults.set(value, forKey: key)
        let modules = modules
        if let client { Task { await client.update(modules: modules) } }
    }

    private var modules: [any HelperModule] {
        var on: [any HelperModule] = []
        if notesOn, !sharedFolders.isEmpty, let notesFolder { on.append(NotesModule(root: notesFolder, included: sharedFolders)) }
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
                    if let self, self.generation == mine { self.state = state }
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
