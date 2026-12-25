import Foundation

/// Something the owner may want in the log. Addresses never carry a query, fragment or sign-in part.
/// Encodes as {"time": RFC 3339, "kind": "...", "detail": {...}}.
public struct BrowserEvent: Sendable, Equatable, Encodable {
    public enum Kind: String, Sendable, Encodable {
        case visit = "browser_visit", blocked = "browser_blocked"
        case handoffStart = "browser_handoff_start", handoffEnd = "browser_handoff_end"
    }
    public let time: Date
    public let kind: Kind
    /// Keys: url, title, driver ("agent" or "human"), reason, host (of the page a handoff is about) and seconds, where they apply.
    public let detail: [String: String]
    /// The `client` whose tab this is about, or nil when the person did it. A handoff's end has the same one as its
    /// start. Not encoded: it is the app's own identifier, for the app to turn into a name.
    public let client: String?

    init(_ kind: Kind, at time: Date = .now, client: String? = nil, _ detail: [String: String]) {
        self.kind = kind; self.time = time; self.client = client
        self.detail = Dictionary(uniqueKeysWithValues: detail.map { k, v in (k, k == "url" ? v.capped(2000, bytes: 2000) : k == "title" ? v.capped(200, bytes: 600) : v.capped(300, bytes: 900)) })
    }

    private enum Keys: CodingKey { case time, kind, detail }
    public func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: Keys.self)
        try c.encode(time.formatted(.iso8601), forKey: .time)
        try c.encode(kind, forKey: .kind)
        try c.encode(detail, forKey: .detail)
    }
}

extension String {
    /// Characters alone are no limit: one can carry hundreds of combining marks.
    func capped(_ characters: Int, bytes: Int) -> String {
        var out = String.UnicodeScalarView(), size = 0
        for u in prefix(characters).unicodeScalars {
            size += UTF8.width(u)
            if size > bytes { break }
            out.append(u)
        }
        return String(out)
    }
}

/// An error the assistant should read and act on.
public struct BrowserToolError: Error, Sendable, Equatable, CustomStringConvertible {
    public let code: String
    public let message: String
    public init(code: String, message: String) { self.code = code; self.message = message }
    public var description: String { "\(code): \(message)" }

    static func badArgs(_ m: String) -> Self { .init(code: "bad_args", message: m) }
    static func notFound(_ m: String) -> Self { .init(code: "not_found", message: m) }
    static func blocked(_ why: String) -> Self { .init(code: "blocked_site", message: "Not opened, because \(why).") }
    static func loadFailed(_ m: String) -> Self { .init(code: "load_failed", message: m) }
    static let off = Self(code: "off", message: "The person has turned the browser off.")
    static let handoffActive = Self(code: "handoff_active", message: "The person is using the browser window. Wait until browser_status says ready, then take a new browser_snapshot.")
    static let clearing = Self(code: "timeout", message: "The browser's data is being cleared, so nothing was done. Try again in a moment.")
    static let staleRef = Self(code: "stale_ref", message: "That element is gone or has changed since the snapshot. Nothing was clicked or typed. Take a new browser_snapshot.")
    static let asleep = Self(code: "stale_ref", message: "This page was unloaded while idle, so nothing was done. Take a new browser_snapshot, which loads it again.")
    static let unresponsive = Self(code: "timeout", message: "The page isn't answering. Take a new browser_snapshot to see where things stand, or open the address again.")
    static let noPage = Self(code: "not_found", message: "No page is open. Use browser_open first.")
    /// A refusal where the window has not been shown: the assistant decides whether to ask.
    static func needsPerson(_ why: String, done: String = "Nothing was clicked or submitted.") -> Self {
        .init(code: "handoff_required", message: "Refused, because \(why). \(done) Only the person may do this. The browser window has not been shown to them: call browser_handoff and say what they need to do.")
    }
    /// The page itself needs a person, and the window is already in front of them.
    static func handedOff(_ reason: String) -> Self {
        .init(code: "handoff_required", message: "\(reason) The browser window has already been brought forward for the person, so don't call browser_handoff. Tell them what is needed and wait until browser_status says ready.")
    }
}
