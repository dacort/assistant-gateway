import CryptoKit
import Foundation
import TypedStream

/// Lists, reads and searches Messages, straight from its database. Read-only:
/// the folder grant doesn't allow writing, and the database is opened that way.
public struct MessagesModule: HelperModule {
    public let name = "Messages"
    public let tools = ["list_chats", "read_chat", "search_messages"]

    /// What the user lets assistants see.
    public struct Limits: Sendable, Hashable {
        /// How far back messages go. Nil means all of them.
        public var days: Int?
        /// Leaves out conversations the user never wrote in, which is where
        /// spam and strangers' text are.
        public var hideUnanswered: Bool
        /// IDs of conversations the user keeps to themselves.
        public var hidden: Set<String>

        public init(days: Int? = 365, hideUnanswered: Bool = true, hidden: Set<String> = []) {
            self.days = days
            self.hideUnanswered = hideUnanswered
            self.hidden = hidden
        }
    }

    private let file: URL
    private let limits: Limits
    private let names: ContactNames

    /// - Parameter root: The Messages folder, with access already granted. The
    ///   database alone won't do: new messages are in a file next to it.
    public init(root: URL, limits: Limits, names: ContactNames = ContactNames()) {
        file = root.appending(path: "chat.db")
        self.limits = limits
        self.names = names
    }

    /// Size of a page as JSON, well below what the gateway would cut short.
    static let pageBytes = 20_000
    static let longest = 4_000  // code points of one message
    static let searchTime = Duration.seconds(20)

    struct ListArgs: Decodable {
        var query: String?
        var limit: Int?
        var cursor: String?
        var maxDays: Int?
    }

    struct ReadArgs: Decodable {
        var id: String
        var since, until: String?
        var limit: Int?
        var cursor: String?
        var maxDays: Int?
    }

    struct SearchArgs: Decodable {
        var query: String
        var chatId: String?
        var since, until: String?
        var limit: Int?
        var cursor: String?
        var maxDays: Int?
    }

    struct Person: Encodable, Hashable {
        let name: String?
        let handle: String
    }

    struct Item: Encodable {
        var chatId: String?
        var chat: String?
        let date: Date
        let from: String
        var text: String?
        var before: Int?
        var after: Int?
        /// The whole message's length, when `text` is only part of it.
        var chars: Int?
        var withheld: String?
        var kind: String?
        var edited: Bool?
        var attachments: [String]?
        var reactions: [String]?
    }

    struct Summary: Encodable {
        let id, name: String
        let group: Bool?
        let people: [Person]
        let lastActivity: Date
        let lastMessage: Item?
    }

    struct Results<Element: Encodable>: Encodable {
        var id: String?
        var name: String?
        let items: [Element]
        let nextCursor: String?
        var searchedBackTo: Date?
        var note: String?
    }

    public func call(_ tool: String, args: Data, caller: Caller) async throws -> Data {
        do {
            switch tool {
            case "list_chats": return try Self.encoder.encode(list(decode(args)))
            case "read_chat": return try Self.encoder.encode(read(decode(args)))
            case "search_messages": return try Self.encoder.encode(search(decode(args)))
            default: throw ToolError(code: "unknown_tool", message: "Messages doesn't offer \(tool).")
            }
        } catch let error as SQLite.Failure {
            throw Self.explain(error)
        }
    }

    private static var encoder: JSONEncoder {
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        encoder.keyEncodingStrategy = .convertToSnakeCase
        return encoder
    }

    private func decode<T: Decodable>(_ args: Data) throws -> T {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        do { return try decoder.decode(T.self, from: args) } catch { throw Self.badArguments("Those arguments don't fit this tool.") }
    }

    private static func badArguments(_ message: String) -> ToolError { ToolError(code: "bad_arguments", message: message) }

    static func explain(_ error: SQLite.Failure) -> ToolError {
        error.isBusy
            ? ToolError(code: "busy", message: "Messages is busy on the user's Mac. Try again in a moment.")
            : ToolError(code: "unreadable", message: "The user's Mac couldn't read Messages. They can check the gateway's app there.")
    }

    // One answer for missing and hidden conversations, so an assistant can't
    // learn which it was.
    static let notFound = ToolError(code: "not_found", message: "No available conversation has that ID.")

    // MARK: Conversations

    struct Conversation {
        let id: String
        /// Messages keeps one row for each service a conversation has used.
        var rows: [Int64]
        var title: String?
        let isGroup: Bool
        var handles: [String]
        var last: Int64
        var answered: Bool
    }

    /// A conversation to show in settings.
    public struct Choice: Sendable, Identifiable, Hashable {
        public let id, name: String
    }

    /// Conversations to choose from in settings, most recent first.
    public func choices() throws -> [Choice] {
        do {
            let open = Limits(days: limits.days, hideUnanswered: limits.hideUnanswered)
            return try conversations(in: SQLite(file), limits: open, maxDays: nil).map { Choice(id: $0.id, name: name(of: $0)) }
        } catch let error as SQLite.Failure { throw Self.explain(error) }
    }

    /// Everything the limits allow, most recent first.
    private func conversations(in db: SQLite, limits: Limits, maxDays: Int?) throws -> [Conversation] {
        var handles: [Int64: [String]] = [:]
        try db.query("SELECT j.chat_id, h.id FROM chat_handle_join j JOIN handle h ON h.ROWID = j.handle_id ORDER BY j.chat_id, h.ROWID") {
            if let handle = $0.text(1) { handles[$0.int(0), default: []].append(handle) }
            return true
        }
        var found: [String: Conversation] = [:]
        try db.query(
            """
            SELECT c.ROWID, c.chat_identifier, c.display_name, c.style,
                (SELECT MAX(j.message_date) FROM chat_message_join j WHERE j.chat_id = c.ROWID),
                EXISTS (SELECT 1 FROM chat_message_join j JOIN message m ON m.ROWID = j.message_id
                    WHERE j.chat_id = c.ROWID AND m.is_from_me = 1 AND m.item_type = 0)
            FROM chat c ORDER BY c.ROWID
            """
        ) { row in
            guard let identifier = row.text(1), !identifier.isEmpty, row.int(4) != 0 else { return true }
            let isGroup = row.int(3) == 43
            let people = handles[row.int(0)] ?? (isGroup ? [] : [identifier])
            let id = Self.id(for: identifier)
            var chat = found[id] ?? Conversation(id: id, rows: [], title: nil, isGroup: isGroup, handles: [], last: 0, answered: false)
            chat.rows.append(row.int(0))
            if let title = row.text(2), !title.isEmpty { chat.title = title }
            chat.handles += people.filter { !chat.handles.contains($0) }
            chat.last = max(chat.last, row.int(4))
            chat.answered = chat.answered || row.bool(5)
            found[id] = chat
            return true
        }
        let oldest = oldest(limits: limits, maxDays: maxDays)
        return found.values
            .filter { $0.last >= oldest && ($0.answered || !limits.hideUnanswered) && !limits.hidden.contains($0.id) }
            .sorted { ($0.last, $0.rows[0]) > ($1.last, $1.rows[0]) }
    }

    /// Stable, but says nothing about who it is: IDs end up in logs.
    static func id(for identifier: String) -> String {
        "c" + SHA256.hash(data: Data(identifier.utf8)).prefix(8).map { String(format: "%02x", $0) }.joined()
    }

    private func label(_ handle: String) -> String { names.name(for: handle) ?? handle }

    private func name(of chat: Conversation) -> String {
        if let title = chat.title { return title }
        let people = chat.handles.prefix(5).map(label).joined(separator: ", ")
        if people.isEmpty { return "Unnamed group" }
        return chat.handles.count > 5 ? people + " and \(chat.handles.count - 5) more" : people
    }

    private func list(_ args: ListArgs) throws -> Results<Summary> {
        let db = try SQLite(file)
        var chats = try conversations(in: db, limits: limits, maxDays: args.maxDays)
        let words = NotesModule.words(args.query)
        if !words.isEmpty {
            chats = chats.filter { chat in
                let about = ([chat.title ?? ""] + chat.handles + chat.handles.map(label)).joined(separator: "\n")
                return NotesModule.contains(words, in: about)
            }
        }
        if let cursor = try Cursor(args.cursor) { chats.removeAll { ($0.last, $0.rows[0]) >= (cursor.date, cursor.row) } }
        let limit = min(max(args.limit ?? 20, 1), 100)
        let oldest = oldest(limits: limits, maxDays: args.maxDays)
        var items: [Summary] = []
        var room = Self.pageBytes
        for chat in chats.prefix(limit) {
            var last: Item?
            try messages(in: db, chats: chat.rows, from: oldest, before: nil) { message in
                last = item(message, words: [])
                return false
            }
            let summary = Summary(
                id: chat.id, name: name(of: chat), group: chat.isGroup ? true : nil,
                people: chat.handles.prefix(30).map { Person(name: names.name(for: $0), handle: $0) },
                lastActivity: Self.date(chat.last), lastMessage: last)
            room -= try Self.encoder.encode(summary).count
            if room < 0, !items.isEmpty { break }
            items.append(summary)
        }
        let next = items.count < chats.count ? items.count - 1 : nil
        return Results(items: items, nextCursor: next.map { Cursor(date: chats[$0].last, row: chats[$0].rows[0]).description })
    }

    // MARK: Messages

    struct Message {
        let row: Int64
        let guid: String
        let date: Int64
        let sender: String?  // nil when it's the user
        let text: String?  // nil when it couldn't be read
        let chat: Int64
        let edited, unsent, hasAttachments: Bool
    }

    /// Messages newest first, without reactions and notices such as "Ann left".
    /// Hands them over until `each` returns false. Without `chats` it goes
    /// through every conversation, and the caller must check which it is.
    private func messages(
        in db: SQLite, chats: [Int64]?, from oldest: Int64, before cursor: Cursor?, each: (Message) throws -> Bool
    ) throws {
        let end = cursor ?? Cursor(date: .max, row: .max)
        // Both follow an index, so nothing is sorted before the first row.
        let (date, scope) =
            chats.map { ("j.message_date", "j.chat_id IN (\($0.map(String.init).joined(separator: ","))) AND") } ?? ("m.date", "")
        let source =
            chats == nil
            ? "message m CROSS JOIN chat_message_join j ON j.message_id = m.ROWID"
            : "chat_message_join j CROSS JOIN message m ON m.ROWID = j.message_id"
        try db.query(
            """
            SELECT m.ROWID, m.guid, \(date), m.is_from_me, h.id, m.text, m.attributedBody, j.chat_id,
                m.date_edited, m.date_retracted, m.cache_has_attachments
            FROM \(source) LEFT JOIN handle h ON h.ROWID = m.handle_id
            WHERE \(scope) \(date) >= ? AND \(date) <= ? AND (\(date) < ? OR m.ROWID < ?)
                AND m.item_type = 0 AND m.associated_message_type NOT BETWEEN 2000 AND 3999
            ORDER BY \(date) DESC, m.ROWID DESC
            """, [.int(oldest), .int(end.date), .int(end.date), .int(end.row)]
        ) { row in
            let text = Self.text(row)
            let edited = row.int(8) != 0
            let attachments = row.bool(10)
            return try each(
                Message(
                    row: row.int(0), guid: row.text(1) ?? "", date: row.int(2),
                    sender: row.bool(3) ? nil : row.text(4) ?? "unknown", text: text, chat: row.int(7), edited: edited,
                    // Taking a message back counts as an edit that leaves nothing.
                    unsent: row.int(9) != 0 || (edited && (text ?? "").isEmpty && !attachments), hasAttachments: attachments))
        }
    }

    /// Most messages have their text only in an archived attributed string.
    private static func text(_ row: SQLite.Row) -> String? {
        var text = row.text(5) ?? ""
        if text.isEmpty, let archive = row.data(6), !archive.isEmpty {
            guard let decoded = try? TypedStreamDecoder.decodeFirst(archive)?.stringValue else { return nil }
            text = decoded
        }
        // Stands where an attachment goes.
        return text.replacingOccurrences(of: "\u{FFFC}", with: "").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// What an assistant gets of a message. With `words`, a long one is cut to
    /// what surrounds them.
    private func item(_ message: Message, words: [String]?) -> Item {
        var item = Item(date: Self.date(message.date), from: message.sender.map(label) ?? "me")
        if message.unsent {
            item.kind = "unsent"
            return item
        }
        if message.edited { item.edited = true }
        guard let text = message.text else {
            item.kind = "unreadable"
            return item
        }
        guard !SignInCodes.found(in: text) else {
            item.withheld = "sign_in_code"
            return item
        }
        if text.isEmpty {
            if !message.hasAttachments { item.kind = "app" }
            return item
        }
        var part = NotesModule.Excerpt(text: text, before: 0, after: 0)
        if let words, text.count > 500 {
            part = NotesModule.snippet(of: text, around: words) ?? part
        } else if text.unicodeScalars.count > Self.longest {
            let kept = text.unicodeScalars.prefix(Self.longest + NotesModule.context)
            part = NotesModule.Excerpt(text: String(String.UnicodeScalarView(kept)), before: 0, after: kept.count - Self.longest)
        }
        item.text = part.text
        if part.text != text { item.chars = text.unicodeScalars.count }
        if part.before + part.after > 0 { (item.before, item.after) = (part.before, part.after) }
        return item
    }

    private func read(_ args: ReadArgs) throws -> Results<Item> {
        let db = try SQLite(file)
        guard let chat = try conversations(in: db, limits: limits, maxDays: args.maxDays).first(where: { $0.id == args.id }) else {
            throw Self.notFound
        }
        let range = try range(since: args.since, until: args.until, cursor: args.cursor, maxDays: args.maxDays)
        let limit = min(max(args.limit ?? 30, 1), 100)
        var items: [Item] = []
        var room = Self.pageBytes
        var last: Cursor?
        var more = false
        try messages(in: db, chats: chat.rows, from: range.oldest, before: range.end) { message in
            try Task.checkCancellation()
            more = items.count == limit
            if more { return false }
            var item = item(message, words: nil)
            if message.hasAttachments, !message.unsent { item.attachments = try attachments(of: message, in: db) }
            item.reactions = try reactions(to: message, in: db)
            room -= try Self.encoder.encode(item).count
            more = room < 0 && !items.isEmpty
            if more { return false }
            items.append(item)
            last = Cursor(date: message.date, row: message.row)
            return true
        }
        return Results(id: chat.id, name: name(of: chat), items: items, nextCursor: more ? last?.description : nil)
    }

    private func search(_ args: SearchArgs) throws -> Results<Item> {
        let words = NotesModule.words(args.query)
        guard !words.isEmpty else { throw Self.badArguments("Give a word to search for.") }
        let db = try SQLite(file)
        let chats = try conversations(in: db, limits: limits, maxDays: args.maxDays)
        var one: Conversation?
        if let id = args.chatId, !id.isEmpty {
            one = chats.first { $0.id == id }
            guard one != nil else { throw Self.notFound }
        }
        let byRow = Dictionary((one.map { [$0] } ?? chats).flatMap { chat in chat.rows.map { ($0, chat) } }) { $1 }
        let range = try range(since: args.since, until: args.until, cursor: args.cursor, maxDays: args.maxDays)
        let limit = min(max(args.limit ?? 20, 1), 100)
        let deadline = ContinuousClock.now + Self.searchTime
        var items: [Item] = []
        var room = Self.pageBytes
        var last: Cursor?
        var more = false
        var ranOut = false
        try messages(in: db, chats: one?.rows, from: range.oldest, before: range.end) { message in
            try Task.checkCancellation()
            ranOut = last != nil && ContinuousClock.now > deadline
            more = ranOut || items.count == limit
            if more { return false }
            // A message held back must not be findable either: a match would
            // confirm a guess at the code in it.
            if let chat = byRow[message.chat], !message.unsent, let text = message.text, NotesModule.contains(words, in: text),
                !SignInCodes.found(in: text)
            {
                var item = item(message, words: words)
                (item.chatId, item.chat) = (chat.id, name(of: chat))
                room -= try Self.encoder.encode(item).count
                more = room < 0 && !items.isEmpty
                if more { return false }
                items.append(item)
            }
            last = Cursor(date: message.date, row: message.row)
            return true
        }
        return Results(
            items: items, nextCursor: more ? last?.description : nil, searchedBackTo: more ? last.map { Self.date($0.date) } : nil,
            note: ranOut ? "Older messages weren't searched yet. Use next_cursor to go on." : nil)
    }

    private func attachments(of message: Message, in db: SQLite) throws -> [String]? {
        var files: [String] = []
        try db.query(
            """
            SELECT a.transfer_name, a.mime_type FROM message_attachment_join j JOIN attachment a ON a.ROWID = j.attachment_id
            WHERE j.message_id = ? AND a.hide_attachment = 0 ORDER BY a.ROWID
            """, [.int(message.row)]
        ) { row in
            let name = row.text(0) ?? "Untitled"
            // Link previews and app data, not something anyone attached.
            if !name.hasSuffix(".pluginPayloadAttachment") { files.append(row.text(1).map { "\(name) (\($0))" } ?? name) }
            return true
        }
        return files.isEmpty ? nil : files
    }

    private static let reactionNames = ["❤️", "👍", "👎", "😂", "‼️", "❓"]

    /// Reactions are messages of their own that point at another one's parts.
    private func reactions(to message: Message, in db: SQLite) throws -> [String]? {
        let targets = ["bp:"] + (0..<4).map { "p:\($0)/" }
        var given: [(who: String, what: String)] = []
        try db.query(
            """
            SELECT m.associated_message_type, m.associated_message_emoji, m.is_from_me, h.id
            FROM message m LEFT JOIN handle h ON h.ROWID = m.handle_id
            WHERE m.associated_message_guid IN (?, ?, ?, ?, ?) AND m.associated_message_type BETWEEN 2000 AND 3999
            ORDER BY m.date, m.ROWID
            """, targets.map { .text($0 + message.guid) }
        ) { row in
            let type = Int(row.int(0))
            let who = row.bool(2) ? "me" : row.text(3).map(label) ?? "unknown"
            given.removeAll { $0.who == who }  // a new one replaces it, 3000 and up take it back
            if type < 3000 {
                let index = type - 2000
                given.append((who, Self.reactionNames.indices.contains(index) ? Self.reactionNames[index] : row.text(1) ?? "sticker"))
            }
            return true
        }
        return given.isEmpty ? nil : given.map { "\($0.what) \($0.who)" }
    }

    // MARK: Time

    /// A place in a list that's sorted newest first.
    struct Cursor: CustomStringConvertible {
        let date, row: Int64

        init(date: Int64, row: Int64) { (self.date, self.row) = (date, row) }

        /// Nil for no cursor. In base 36, because the gateway could take a
        /// long run of digits for a card number and mask it.
        init?(_ text: String?) throws {
            guard let text, !text.isEmpty else { return nil }
            let parts = text.split(separator: ".").compactMap { Int64($0, radix: 36) }
            guard parts.count == 2 else { throw ToolError(code: "bad_cursor", message: "That isn't a cursor from this tool.") }
            self.init(date: parts[0], row: parts[1])
        }

        var description: String { String(date, radix: 36) + "." + String(row, radix: 36) }
    }

    /// Messages counts nanoseconds from the start of 2001.
    static func date(_ stamp: Int64) -> Date { Date(timeIntervalSinceReferenceDate: Double(stamp) / 1e9) }
    static func stamp(_ date: Date) -> Int64 { Int64(exactly: (date.timeIntervalSinceReferenceDate * 1e9).rounded()) ?? 0 }

    private func oldest(limits: Limits, maxDays: Int?) -> Int64 {
        let days = [limits.days, maxDays.flatMap { $0 > 0 ? $0 : nil }].compactMap(\.self).min()
        return days.map { max(Self.stamp(.now - Double($0) * 86_400), 1) } ?? 1
    }

    private func range(since: String?, until: String?, cursor: String?, maxDays: Int?) throws -> (oldest: Int64, end: Cursor?) {
        var oldest = oldest(limits: limits, maxDays: maxDays)
        if let since = try Self.time(since) { oldest = max(oldest, Self.stamp(since)) }
        var end = try Cursor(cursor)
        if let until = try Self.time(until, endOfDay: true) {
            let limit = Cursor(date: Self.stamp(until), row: 0)
            if end.map({ $0.date >= limit.date }) ?? true { end = limit }
        }
        return (oldest, end)
    }

    /// A time with an offset, or a day where this Mac is. `endOfDay` gives
    /// the moment that day is over.
    static func time(_ text: String?, endOfDay: Bool = false) throws -> Date? {
        guard let text = text?.trimmingCharacters(in: .whitespaces), !text.isEmpty else { return nil }
        let day = DateFormatter()
        day.locale = Locale(identifier: "en_US_POSIX")
        day.isLenient = false
        day.dateFormat = "yyyy-MM-dd"
        if let start = day.date(from: text) {
            return endOfDay ? Calendar(identifier: .gregorian).date(byAdding: .day, value: 1, to: start) : start
        }
        guard let time = try? Date(text, strategy: .iso8601) else {
            throw badArguments("Dates look like 2026-03-01 or 2026-03-01T09:00:00Z.")
        }
        return time
    }
}
