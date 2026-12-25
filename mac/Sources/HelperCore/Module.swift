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
    /// Sent along so the gateway logs an event once even if it's sent twice.
    public let id: String
    public let time: Date
    public let kind: String
    public let detail: [String: String]

    public init(time: Date = .now, kind: String, detail: [String: String]) {
        id = UUID().uuidString
        self.time = time
        self.kind = kind
        self.detail = detail
    }
}

/// Events waiting to reach the gateway, oldest first. A batch leaves the
/// queue when it's taken and goes back in front if it didn't arrive.
public struct EventQueue: Sendable {
    static let limit = 500
    static let batch = 20  // nearly always under the gateway's 64 KB
    static let longest = 500  // bytes per value: one character can be hundreds
    public private(set) var waiting: [HelperEvent] = []
    /// How many of the first events go out alone, to find a bad one.
    private var alone = 0

    public init() {}

    public mutating func add(_ event: HelperEvent) {
        let detail = event.detail.mapValues(Self.cut)
        waiting.append(HelperEvent(time: event.time, kind: event.kind, detail: detail))
        trim()
    }

    public mutating func take() -> [HelperEvent] {
        let taken = Array(waiting.prefix(alone > 0 ? 1 : Self.batch))
        alone = max(0, alone - 1)
        waiting.removeFirst(taken.count)
        return taken
    }

    public mutating func putBack(_ events: [HelperEvent]) {
        waiting.insert(contentsOf: events, at: 0)
        trim()
    }

    /// The gateway won't ever take these as they are. Try them one at a time,
    /// so only the one it objects to is lost and the rest are still logged.
    public mutating func refused(_ events: [HelperEvent]) {
        guard events.count > 1 else { return }
        putBack(events)
        alone = events.count
    }

    static func cut(_ text: String) -> String {
        guard text.utf8.count > longest else { return text }
        var kept = String.UnicodeScalarView()
        var bytes = 0
        for scalar in text.unicodeScalars {
            bytes += UTF8.width(scalar)
            if bytes > longest { break }
            kept.append(scalar)
        }
        return String(kept)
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
