import Foundation

/// A feature the user can turn on, such as Notes. The gateway defines the
/// tools; a module says which of them it answers.
public protocol HelperModule: Sendable {
    var name: String { get }
    var tools: [String] { get }
    /// Runs one tool. `args` and the result are JSON objects. Throw
    /// `ToolError` for a failure the assistant should read about.
    func call(_ tool: String, args: Data, caller: Caller) async throws -> Data
}

/// The assistant a call is for.
public struct Caller: Sendable, Hashable, Codable {
    public let clientID: String
    public let name: String

    enum CodingKeys: String, CodingKey {
        case clientID = "client_id"
        case name
    }

    public init(clientID: String, name: String) {
        self.clientID = clientID
        self.name = name
    }
}

public struct ToolError: LocalizedError, Sendable, Hashable, Codable {
    public let code: String
    public let message: String

    public init(code: String, message: String) {
        self.code = code
        self.message = message
    }

    public var errorDescription: String? { message }
}

/// Something that happened outside a tool result, for the user's Activity
/// page on the gateway.
public struct HelperEvent: Sendable, Hashable, Codable {
    public let time: Date
    public let kind: String
    public let detail: [String: String]

    public init(time: Date = .now, kind: String, detail: [String: String]) {
        self.time = time
        self.kind = kind
        self.detail = detail
    }
}

/// Events waiting to reach the gateway, oldest first. A batch leaves the
/// queue when it's taken and goes back in front if it didn't arrive.
public struct EventQueue: Sendable {
    static let limit = 500
    static let batch = 20  // stays under the gateway's 64 KB with long addresses
    public private(set) var waiting: [HelperEvent] = []

    public init() {}

    public mutating func add(_ event: HelperEvent) {
        let detail = event.detail.mapValues { String($0.prefix(500)) }
        waiting.append(HelperEvent(time: event.time, kind: event.kind, detail: detail))
        trim()
    }

    public mutating func take() -> [HelperEvent] {
        let taken = Array(waiting.prefix(Self.batch))
        waiting.removeFirst(taken.count)
        return taken
    }

    public mutating func putBack(_ events: [HelperEvent]) {
        waiting.insert(contentsOf: events, at: 0)
        trim()
    }

    private mutating func trim() { waiting.removeFirst(max(0, waiting.count - Self.limit)) }
}

/// One line of the app's own log. It never holds arguments or results.
public struct LogEntry: Sendable, Hashable, Codable, Identifiable {
    public let id: UUID
    public let time: Date
    public let assistant: String
    public let tool: String
    public let outcome: String

    public init(time: Date = .now, assistant: String, tool: String, outcome: String) {
        id = UUID()
        self.time = time
        self.assistant = assistant
        self.tool = tool
        self.outcome = outcome
    }
}
