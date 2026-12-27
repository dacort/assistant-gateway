import Foundation
import SQLite3
import Testing

@testable import HelperCore

/// A small chat.db with the columns the module reads, made up from scratch.
private final class Fixture {
    let root = FileManager.default.temporaryDirectory.appending(path: "messages-\(UUID())", directoryHint: .isDirectory)
    private var db: OpaquePointer?
    private var rows: Int64 = 0
    let now = Date.now

    init() throws {
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        #expect(sqlite3_open(root.appending(path: "chat.db").path(), &db) == SQLITE_OK)
        run(
            """
            PRAGMA journal_mode = WAL;
            CREATE TABLE chat (ROWID INTEGER PRIMARY KEY, chat_identifier TEXT, display_name TEXT, style INTEGER);
            CREATE TABLE handle (ROWID INTEGER PRIMARY KEY, id TEXT);
            CREATE TABLE message (ROWID INTEGER PRIMARY KEY, guid TEXT, text TEXT, attributedBody BLOB, handle_id INTEGER DEFAULT 0,
                date INTEGER, is_from_me INTEGER DEFAULT 0, item_type INTEGER DEFAULT 0, associated_message_guid TEXT,
                associated_message_type INTEGER DEFAULT 0, associated_message_emoji TEXT, date_edited INTEGER DEFAULT 0,
                date_retracted INTEGER DEFAULT 0, cache_has_attachments INTEGER DEFAULT 0);
            CREATE TABLE chat_handle_join (chat_id INTEGER, handle_id INTEGER);
            CREATE TABLE chat_message_join (chat_id INTEGER, message_id INTEGER, message_date INTEGER);
            CREATE TABLE attachment (ROWID INTEGER PRIMARY KEY, transfer_name TEXT, mime_type TEXT, hide_attachment INTEGER DEFAULT 0);
            CREATE TABLE message_attachment_join (message_id INTEGER, attachment_id INTEGER);
            INSERT INTO handle VALUES (1, '+14155550101'), (2, 'bo@example.com'), (3, '+14155550103'), (4, '72645');
            INSERT INTO chat VALUES (1, '+14155550101', '', 45), (2, 'chat77', 'Book club', 43), (3, '+14155550103', '', 45),
                (4, '72645', '', 45), (5, '+14155550101', '', 45);
            INSERT INTO chat_handle_join VALUES (1, 1), (2, 1), (2, 2), (3, 3), (4, 4), (5, 1);
            """)
    }

    deinit {
        sqlite3_close(db)
        try? FileManager.default.removeItem(at: root)
    }

    func run(_ sql: String) {
        let status = sqlite3_exec(db, sql, nil, nil, nil)
        #expect(status == SQLITE_OK, "\(String(cString: sqlite3_errmsg(db)))")
    }

    /// Adds a message `ago` minutes old. `from` is a handle's row, 0 for the user.
    @discardableResult
    func add(_ text: String?, chat: Int, from: Int, ago: Double, archived: Bool = false, set: String = "") -> Int64 {
        rows += 1
        let date = MessagesModule.stamp(now - ago * 60)
        run(
            """
            INSERT INTO message (ROWID, guid, handle_id, date, is_from_me) VALUES (\(rows), 'g\(rows)', \(from), \(date), \(from == 0 ? 1 : 0));
            INSERT INTO chat_message_join VALUES (\(chat), \(rows), \(date));
            """)
        if let text {
            let hex = archived ? NSArchiver.archivedData(withRootObject: NSAttributedString(string: text)) : Data(text.utf8)
            let value = "X'" + hex.map { String(format: "%02x", $0) }.joined() + "'"
            run("UPDATE message SET \(archived ? "attributedBody = \(value)" : "text = CAST(\(value) AS TEXT)") WHERE ROWID = \(rows)")
        }
        if !set.isEmpty { run("UPDATE message SET \(set) WHERE ROWID = \(rows)") }
        return rows
    }

    func call(_ tool: String, _ args: [String: Any] = [:], limits: MessagesModule.Limits = .init()) async throws -> [String: Any] {
        var names = ContactNames()
        names.add("Ann Lee", handles: ["(415) 555-0101"])
        let module = MessagesModule(root: root, limits: limits, names: names)
        let result = try await module.call(
            tool, args: JSONSerialization.data(withJSONObject: args), caller: Caller(clientID: "c", name: "Claude"))
        return try #require(JSONSerialization.jsonObject(with: result) as? [String: Any])
    }

    func items(_ tool: String, _ args: [String: Any] = [:], limits: MessagesModule.Limits = .init()) async throws -> [[String: Any]] {
        try #require(try await call(tool, args, limits: limits)["items"] as? [[String: Any]])
    }

    /// The error a call fails with, or nil if it works.
    func failure(_ tool: String, _ args: [String: Any] = [:], limits: MessagesModule.Limits = .init()) async -> ToolError? {
        do { _ = try await call(tool, args, limits: limits) } catch { return error as? ToolError }
        return nil
    }

    static let ann = MessagesModule.id(for: "+14155550101")
    static let club = MessagesModule.id(for: "chat77")
    static let stranger = MessagesModule.id(for: "+14155550103")
}

private func texts(_ items: [[String: Any]]) -> [String?] { items.map { $0["text"] as? String } }

@Suite struct MessagesTests {
    @Test func listsConversationsTheUserTakesPartIn() async throws {
        let f = try Fixture()
        f.add("hi", chat: 1, from: 0, ago: 50)
        f.add("over on SMS", chat: 5, from: 1, ago: 5)  // same person, other service
        f.add("next book?", chat: 2, from: 2, ago: 20)
        f.add("the long one", chat: 2, from: 0, ago: 10)
        f.add("you won a prize", chat: 3, from: 3, ago: 1)
        f.add("old", chat: 4, from: 0, ago: 60 * 24 * 400)

        let items = try await f.items("list_chats")
        #expect(items.map { $0["name"] as? String } == ["Ann Lee", "Book club"])
        #expect((items[0]["last_message"] as? [String: Any])?["text"] as? String == "over on SMS")
        #expect(items[1]["group"] as? Bool == true && (items[1]["people"] as? [[String: Any]])?.count == 2)

        #expect(try await f.items("list_chats", limits: .init(days: nil, hideUnanswered: false)).count == 4)
        #expect(try await f.items("list_chats", ["max_days": 1], limits: .init(days: nil)).count == 2)
        #expect(try await f.items("list_chats", ["query": "0101"]).count == 2)
        #expect(try await f.items("list_chats", ["query": "club"], limits: .init(hidden: [Fixture.club])).isEmpty)

        let first = try await f.call("list_chats", ["limit": 1])
        let next = try await f.call("list_chats", ["limit": 1, "cursor": try #require(first["next_cursor"])])
        #expect((next["items"] as? [[String: Any]])?.first?["id"] as? String == Fixture.club && next["next_cursor"] == nil)
    }

    @Test func hiddenConversationsLookMissing() async throws {
        let f = try Fixture()
        f.add("secret plan", chat: 1, from: 0, ago: 5)
        f.add("secret prize", chat: 3, from: 3, ago: 5)
        let limits = MessagesModule.Limits(hidden: [Fixture.ann])
        for id in [Fixture.ann, Fixture.stranger, "cnope"] {
            #expect(await f.failure("read_chat", ["id": id], limits: limits) == MessagesModule.notFound)
            #expect(await f.failure("search_messages", ["query": "secret", "chat_id": id], limits: limits) == MessagesModule.notFound)
        }
        #expect(try await f.items("search_messages", ["query": "secret"], limits: limits).isEmpty)
    }

    @Test func readsAConversation() async throws {
        let f = try Fixture()
        f.add("first", chat: 2, from: 0, ago: 60)
        let photo = f.add("\u{FFFC}look", chat: 2, from: 1, ago: 50, archived: true, set: "cache_has_attachments = 1")
        f.run(
            """
            INSERT INTO attachment VALUES (1, 'IMG_1.HEIC', 'image/heic', 0), (2, 'x.pluginPayloadAttachment', NULL, 0);
            INSERT INTO message_attachment_join VALUES (\(photo), 1), (\(photo), 2);
            """)
        func react(_ type: Int, _ from: Int, _ ago: Double) {
            f.add("Loved…", chat: 2, from: from, ago: ago, set: "associated_message_type = \(type), associated_message_guid = 'p:0/g\(photo)'")
        }
        react(2000, 0, 45)
        react(2001, 2, 44)
        react(2003, 2, 43)  // changed
        react(3000, 0, 42)  // taken back
        f.add(nil, chat: 2, from: 2, ago: 30, set: "date_edited = 1")
        f.add("fixed typo", chat: 2, from: 2, ago: 20, set: "date_edited = 1")
        f.add(nil, chat: 2, from: 2, ago: 15, set: "item_type = 2")  // renamed the group
        f.add(nil, chat: 2, from: 2, ago: 12, set: "attributedBody = X'0102'")
        f.add("Your code is 123456", chat: 2, from: 2, ago: 10)

        let items = try await f.items("read_chat", ["id": Fixture.club])
        #expect(texts(items) == [nil, nil, "fixed typo", nil, "look", "first"])
        #expect(items[0]["withheld"] as? String == "sign_in_code" && items[0]["from"] as? String == "bo@example.com")
        #expect(items[1]["kind"] as? String == "unreadable" && items[3]["kind"] as? String == "unsent")
        #expect(items[2]["edited"] as? Bool == true)
        #expect(items[4]["attachments"] as? [String] == ["IMG_1.HEIC (image/heic)"])
        #expect(items[4]["reactions"] as? [String] == ["😂 bo@example.com"])
        #expect(items[4]["from"] as? String == "Ann Lee" && items[5]["from"] as? String == "me")
    }

    @Test func pagesLoseNothing() async throws {
        let f = try Fixture()
        f.add("m0", chat: 1, from: 0, ago: 100)
        // Several in the same instant, and enough text to fill a page early.
        for i in 1..<40 { f.add("m\(i) " + String(repeating: "x", count: 900), chat: i % 2 == 0 ? 1 : 5, from: 1, ago: Double(40 - i / 4)) }
        var seen: [String] = []
        var args: [String: Any] = ["id": Fixture.ann]
        repeat {
            let page = try await f.call("read_chat", args)
            seen += texts(try #require(page["items"] as? [[String: Any]])).map { String($0!.prefix { $0 != " " }) }
            args["cursor"] = page["next_cursor"]
        } while args["cursor"] != nil
        #expect(seen == (0..<40).reversed().map { "m\($0)" })
    }

    @Test func longMessagesAreCutWithRoomToMask() async throws {
        let f = try Fixture()
        f.add(String(repeating: "y", count: 9_000), chat: 1, from: 0, ago: 1)
        let item = try #require(try await f.items("read_chat", ["id": Fixture.ann]).first)
        #expect((item["text"] as? String)?.count == MessagesModule.longest + NotesModule.context)
        #expect(item["after"] as? Int == NotesModule.context && item["chars"] as? Int == 9_000)
    }

    @Test func searchesAllOfItNewestFirst() async throws {
        let f = try Fixture()
        f.add("hello", chat: 1, from: 0, ago: 5_000)
        f.add("Café at the old pier", chat: 1, from: 1, ago: 4_000, archived: true)
        for i in 0..<3_000 { f.add("filler", chat: 1, from: 1, ago: 3_500 - Double(i)) }
        f.add("pier cafe again?", chat: 5, from: 1, ago: 2)
        f.add("café pier code: 4821", chat: 1, from: 1, ago: 1)

        let items = try await f.items("search_messages", ["query": "cafe pier"])
        #expect(texts(items) == ["pier cafe again?", "Café at the old pier"])
        #expect(items[0]["chat"] as? String == "Ann Lee" && items[0]["chat_id"] as? String == Fixture.ann)
        #expect(try await f.items("search_messages", ["query": "4821"]).isEmpty)

        let first = try await f.call("search_messages", ["query": "cafe", "limit": 1, "chat_id": Fixture.ann])
        let cursor = try #require(first["next_cursor"] as? String)
        #expect(texts(try await f.items("search_messages", ["query": "cafe", "cursor": cursor])) == ["Café at the old pier"])
        #expect(await f.failure("search_messages", ["query": " "])?.code == "bad_arguments")
    }

    @Test func datesNarrowIt() async throws {
        let f = try Fixture()
        let day = 60.0 * 24
        for ago in [10, 5, 1] { f.add("d\(ago)", chat: 1, from: 0, ago: Double(ago) * day) }
        let format = Date.ISO8601FormatStyle(timeZone: .current).year().month().day()
        let five = (f.now - 5 * 86_400).formatted(format)
        #expect(texts(try await f.items("read_chat", ["id": Fixture.ann, "since": five, "until": five])) == ["d5"])
        #expect(texts(try await f.items("read_chat", ["id": Fixture.ann, "since": five])) == ["d1", "d5"])
        #expect(texts(try await f.items("read_chat", ["id": Fixture.ann], limits: .init(days: 7))) == ["d1", "d5"])
        for bad in ["yesterday", "2026-13-01"] {
            #expect(await f.failure("read_chat", ["id": Fixture.ann, "since": bad])?.code == "bad_arguments")
        }
    }

    @Test func theCheckCountsWithoutQuoting() async throws {
        let f = try Fixture()
        f.add("see you at the pier", chat: 1, from: 0, ago: 9)
        f.add("Your code is 482913", chat: 1, from: 1, ago: 8)
        f.add("order 482913 shipped", chat: 1, from: 1, ago: 7)
        f.add("you won a prize", chat: 3, from: 3, ago: 1)
        let report = try await MessagesModule(root: f.root, limits: .init()).check()
        #expect(report.contains("1 of 2 shared") && report.contains("4, of which 3") && report.contains("1 held back"))
        #expect(report.contains("could be a code: 1") && report.contains("everything: yes"))
        for word in ["pier", "482913", "prize", "0101"] { #expect(!report.contains(word)) }
    }

    @Test func saysWhenItCannotRead() async throws {
        let module = MessagesModule(root: URL(filePath: "/nowhere"), limits: .init())
        let error = await #expect(throws: ToolError.self) {
            try await module.call("list_chats", args: Data("{}".utf8), caller: Caller(clientID: "c", name: "Claude"))
        }
        #expect(error?.code == "unreadable")
    }

    @Test func cursorsHaveNoLongNumbers() throws {
        for stamp in stride(from: Int64(700_000_000_000_000_000), to: 900_000_000_000_000_000, by: 1_234_567_891_234_567) {
            let text = MessagesModule.Cursor(date: stamp, row: 153_730).description
            #expect(text.range(of: #"\d{12}"#, options: .regularExpression) == nil)
            #expect(try MessagesModule.Cursor(text)?.date == stamp)
        }
        #expect(throws: ToolError.self) { try MessagesModule.Cursor("nonsense!") }
    }
}

@Suite struct ArchivedTextTests {
    @Test(arguments: ["Hello", "", "é👩‍👩‍👧", String(repeating: "a", count: 127), String(repeating: "b", count: 128), String(repeating: "日", count: 30_000)])
    func readsWhatFoundationWrites(_ text: String) {
        let styled = NSMutableAttributedString(string: text)
        if !text.isEmpty { styled.addAttribute(.init("part"), value: NSNumber(value: 1), range: NSRange(location: 0, length: 1)) }
        for value in [NSAttributedString(string: text), styled] {
            let archive = NSArchiver.archivedData(withRootObject: value)
            #expect(ArchivedText.string(in: archive) == text)
            for cut in stride(from: 0, to: min(archive.count, 90), by: 7) {
                _ = ArchivedText.string(in: archive.prefix(cut))  // damaged, so anything but a crash
            }
        }
    }

    @Test func refusesOtherData() { #expect(ArchivedText.string(in: Data("NSString".utf8)) == nil) }
}

@Suite struct ContactNamesTests {
    @Test func matchesHowNumbersAreSaved() {
        var names = ContactNames()
        names.add("Ann", handles: ["(415) 555-0101", "Ann@Example.com"])
        names.add("Bo", handles: ["+1 415-555-0101", "555-0102"])
        #expect(names.name(for: "+14155550101") == "Bo")  // the exact number wins
        #expect(names.name(for: "4155550101") == "Ann / Bo")
        #expect(names.name(for: "ann@example.com") == "Ann")
        #expect(names.name(for: "+14155550102") == nil)  // 555-0102 could be in any area code
        #expect(names.name(for: "72645") == nil)
    }
}

@Suite struct SignInCodesTests {
    @Test(arguments: [
        "Your code is 123456", "123456 is your code", "G-482913 is your Google verification code.",
        "Your verification code: 4821", "<#> 123-456 is your WhatsApp code", "Use 123 456 to verify your account",
        "Your one-time passcode is 90210455. It expires in 10 minutes.", "KX7Q2P is your sign-in code", "Security code: A1B2C3",
        "Your login code: KXQPRT", "code 1 2 3 4 5 6", "@bank.example #482913", "Tu código es 482913", "Votre code : 482913",
        "Ihr Bestätigungscode lautet 482913", "您的验证码是482913", "認証コード：482913", "[PayApp] 인증번호 482913",
        "Ваш код 482913", "Never share this. OTP 482913 for $250.00 at Shop", "PIN 4821 for locker", "482913 to log in to Shop",
        "Your promo code is SAVE20. Your verification code is 482913", "Reset your password: https://ex.example/r/abc",
        "Tap to sign in: ex.example/l/8sQ", "wifi password is hunter22 or 12345678", "Your code is\n482913",
        "482913", "482 913.", "\n4821 👍",
    ])
    func heldBack(_ text: String) { #expect(SignInCodes.found(in: text)) }

    @Test(arguments: [
        "See you at 1400", "The zip code is 98101", "Use promo code SAVE20 for 20% off", "Call me at 415-555-0101 about the code",
        "Call (415) 555-0101, code red", "New dress code from 2026-01-05", "The code review took $1500", "lunch at 12:30?",
        "Look https://example.com/menu", "I pushed the code, tests pass", "Order 482913 has shipped", "Sign in at the front desk",
        "$1500", "12/25", "415-555-0101", "2 pm", "482913 Main St",
    ])
    func shown(_ text: String) { #expect(!SignInCodes.found(in: text)) }
}
