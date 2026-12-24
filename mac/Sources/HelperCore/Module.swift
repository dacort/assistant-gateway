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
