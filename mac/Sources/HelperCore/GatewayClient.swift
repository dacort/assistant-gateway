import Foundation

/// Keeps one connection to the gateway open and answers the calls that come
/// down it. The wire format is in docs/mac-protocol.md.
public actor GatewayClient {
    public enum State: Sendable, Hashable {
        case connecting
        case connected
        case offline(String)
        /// The gateway no longer accepts this Mac's key.
        case unpaired
    }

    private let pairing: Pairing
    private let version: String
    private var modules: [String: any HelperModule]
    private let onState: @Sendable (State) -> Void
    private let onLog: @Sendable (LogEntry) -> Void
    private let session: URLSession
    private var calls: [String: Task<Void, Never>] = [:]
    private var streaming: Task<Void, any Error>?
    /// The gateway has yet to hear about a change to the tools on offer.
    private var stale = false

    /// The gateway pings every 20 seconds, so this long without a byte means
    /// the connection is dead even if the network hasn't said so.
    static let silence: TimeInterval = 50
    static let maxResult = 4 << 20

    public init(
        pairing: Pairing, version: String, modules: [any HelperModule],
        onState: @escaping @Sendable (State) -> Void, onLog: @escaping @Sendable (LogEntry) -> Void
    ) {
        self.pairing = pairing
        self.version = version
        self.modules = Self.byTool(modules)
        self.onState = onState
        self.onLog = onLog
        session = Self.makeSession()
    }

    private static func byTool(_ modules: [any HelperModule]) -> [String: any HelperModule] {
        Dictionary(modules.flatMap { module in module.tools.map { ($0, module) } }, uniquingKeysWith: { first, _ in first })
    }

    /// Switches to new settings at once, without dropping calls in progress.
    /// The gateway learns which tools are on when a connection starts, so if
    /// that changed, connect again as soon as nothing is running.
    public func update(modules new: [any HelperModule]) {
        let before = Set(modules.keys)
        modules = Self.byTool(new)
        if Set(modules.keys) != before { stale = true }
        renewIfIdle()
    }

    private func renewIfIdle() {
        if stale, calls.isEmpty { streaming?.cancel() }
    }

    private static func makeSession() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = silence
        config.timeoutIntervalForResource = 7 * 24 * 3600
        config.waitsForConnectivity = false
        config.httpCookieStorage = nil
        config.httpShouldSetCookies = false
        return URLSession(configuration: config, delegate: NoRedirects(), delegateQueue: nil)
    }

    // MARK: Pairing

    /// Spends a one-time code from the gateway's Add a Mac page.
    public static func pair(gateway: URL, code: String, name: String) async throws -> Pairing {
        struct Answer: Decodable { let id, name, key: String }
        let session = makeSession()
        defer { session.finishTasksAndInvalidate() }
        var request = URLRequest(url: gateway.appending(path: "mac/v1/pair"))
        request.httpMethod = "POST"
        request.timeoutInterval = 30
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.httpBody = try JSONEncoder().encode(["code": code, "name": name])
        let (data, response) = try await session.data(for: request)
        try check(response, data)
        let answer = try JSONDecoder().decode(Answer.self, from: data)
        return Pairing(gateway: gateway, id: answer.id, name: answer.name, key: answer.key)
    }

    /// Gives up the key, so it's no use to anyone who finds it.
    public static func unpair(_ pairing: Pairing) async throws {
        let session = makeSession()
        defer { session.finishTasksAndInvalidate() }
        var request = request(pairing, "unpair", body: Data("{}".utf8))
        request.timeoutInterval = 30
        let (data, response) = try await session.data(for: request)
        do { try check(response, data) } catch GatewayError.unpaired {}  // it was removed there already
    }

    private static func check(_ response: URLResponse, _ data: Data) throws {
        let status = (response as? HTTPURLResponse)?.statusCode ?? 0
        guard !(200..<300).contains(status) else { return }
        if status == 401 { throw GatewayError.unpaired }
        let message = (try? JSONDecoder().decode([String: String].self, from: data))?["error"] ?? ""
        throw GatewayError.refused(status, message)
    }

    // MARK: Connection

    /// Stays connected until the task is cancelled or the gateway forgets
    /// this Mac, waiting longer after each failure in a row.
    public func run() async {
        defer { session.invalidateAndCancel() }
        var delay = 1.0
        while !Task.isCancelled {
            onState(.connecting)
            let start = ContinuousClock.now
            var reason = "The gateway closed the connection."
            do {
                try await streamUntilStale()
            } catch GatewayError.unpaired {
                stopCalls()
                onState(.unpaired)
                return
            } catch {
                reason = error.localizedDescription
            }
            stopCalls()
            if Task.isCancelled { return }
            if stale {
                delay = 1
                continue
            }
            if start.duration(to: .now) > .seconds(30) { delay = 1 }
            onState(.offline(reason))
            try? await Task.sleep(for: .seconds(delay * Double.random(in: 0.8...1.2)))
            delay = min(delay * 2, 60)
        }
    }

    /// Runs one connection in a task of its own, so new settings can end it
    /// without ending `run`.
    private func streamUntilStale() async throws {
        let task = Task { try await self.stream() }
        streaming = task
        defer { streaming = nil }
        try await withTaskCancellationHandler { try await task.value } onCancel: { task.cancel() }
    }

    struct Line: Decodable {
        let type: String
        let id: String?
        let tool: String?
        let caller: Caller?
    }

    private func stream() async throws {
        struct Hello: Encodable {
            let version: String
            let tools: [String]
        }
        stale = false
        let request = try Self.request(pairing, "connect", body: JSONEncoder().encode(Hello(version: version, tools: modules.keys.sorted())))
        let (bytes, response) = try await session.bytes(for: request)
        if (response as? HTTPURLResponse)?.statusCode != 200 {
            var body = Data()
            for try await byte in bytes.prefix(4096) { body.append(byte) }
            try Self.check(response, body)
        }
        for try await text in bytes.lines {
            // Nothing new starts on a connection that is being replaced.
            try Task.checkCancellation()
            let data = Data(text.utf8)
            guard let line = try? JSONDecoder().decode(Line.self, from: data) else { continue }
            switch line.type {
            case "hello":
                onState(.connected)
            case "call":
                start(line, data)
            case "cancel":
                if let id = line.id { calls.removeValue(forKey: id)?.cancel() }
            default:
                break  // pings, and anything newer than this app
            }
        }
    }

    private static func request(_ pairing: Pairing, _ path: String, body: Data) -> URLRequest {
        var request = URLRequest(url: pairing.gateway.appending(path: "mac/v1/" + path))
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue("Bearer " + pairing.key, forHTTPHeaderField: "Authorization")
        request.httpBody = body
        return request
    }

    private func post(_ path: String, _ body: Data, timeout: TimeInterval = 30) async throws {
        var request = Self.request(pairing, path, body: body)
        request.timeoutInterval = timeout
        let (data, response) = try await session.data(for: request)
        try Self.check(response, data)
    }

    // MARK: Calls

    private func stopCalls() {
        calls.values.forEach { $0.cancel() }
        calls = [:]
    }

    private func start(_ line: Line, _ data: Data) {
        guard let id = line.id, let tool = line.tool, calls[id] == nil else { return }
        let caller = line.caller ?? Caller(clientID: "", name: "An assistant")
        let args = Self.args(in: data)
        calls[id] = Task {
            await self.answer(id: id, tool: tool, args: args, caller: caller)
            self.calls[id] = nil
            self.renewIfIdle()
        }
    }

    static func args(in line: Data) -> Data {
        let object = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any]
        let args = object?["args"] as? [String: Any] ?? [:]
        return (try? JSONSerialization.data(withJSONObject: args)) ?? Data("{}".utf8)
    }

    private func answer(id: String, tool: String, args: Data, caller: Caller) async {
        struct Ack: Encodable {
            let id: String
            let ack = true
        }
        // The gateway must accept the ack before anything runs. If it
        // refuses, or the answer is lost, the call is dropped: running it
        // anyway could repeat something the assistant was told didn't happen.
        do {
            try await post("replies", JSONEncoder().encode(Ack(id: id)), timeout: 10)
            try Task.checkCancellation()
        } catch { return }

        var outcome = "Answered"
        var body: Data
        do {
            guard let module = modules[tool] else {
                throw ToolError(code: "unknown_tool", message: "This Mac doesn't offer \(tool).")
            }
            let result = try await module.call(tool, args: args, caller: caller)
            guard modules[tool] != nil else {
                throw ToolError(code: "turned_off", message: "The user just turned that off on their Mac.")
            }
            guard result.count <= Self.maxResult - 1024 else {
                throw ToolError(code: "too_large", message: "The result was too large to send. Ask for less.")
            }
            body = Data("{\"id\":\"\(id)\",\"result\":".utf8) + result + Data("}".utf8)
        } catch {
            if Task.isCancelled {
                onLog(LogEntry(assistant: caller.name, tool: tool, outcome: "Stopped"))
                return
            }
            let known = error as? ToolError
            outcome = "Failed: " + (known?.code ?? "internal")
            // Other errors can quote paths or contents, so they stay here.
            body = Self.failure(id: id, known ?? ToolError(code: "internal", message: "Something went wrong on the user's Mac."))
        }
        do {
            try await post("replies", body)
        } catch {
            outcome += ", but the answer didn't reach the gateway"
        }
        onLog(LogEntry(assistant: caller.name, tool: tool, outcome: outcome))
    }

    private static func failure(id: String, _ error: ToolError) -> Data {
        struct Failure: Encodable {
            let id: String
            let error: ToolError
        }
        return (try? JSONEncoder().encode(Failure(id: id, error: error))) ?? Data()
    }

    // MARK: Events

    /// Reports things that happened outside a call. Throws if they didn't
    /// arrive, so the caller can keep them for later.
    public func send(_ events: [HelperEvent]) async throws {
        struct Batch: Encodable { let events: [HelperEvent] }
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        encoder.outputFormatting = .withoutEscapingSlashes
        try await post("events", encoder.encode(Batch(events: events)))
    }
}

/// The key goes only to the gateway the user typed, never to where that
/// address might redirect.
private final class NoRedirects: NSObject, URLSessionTaskDelegate {
    func urlSession(
        _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest
    ) async -> URLRequest? { nil }
}
