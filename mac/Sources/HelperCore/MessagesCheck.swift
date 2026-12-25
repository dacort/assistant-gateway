import Foundation

extension MessagesModule {
    /// Tries the module on the real database and describes how that went in
    /// counts and timings, never contents. For finding out whether a macOS
    /// update changed something.
    public func check() async throws -> String {
        let db = try SQLite(file)
        let clock = ContinuousClock()
        var lines: [String] = []
        func timed<T>(_ what: String, _ run: () async throws -> T) async rethrows -> T {
            let start = clock.now
            let result = try await run()
            lines.append("\(what): \((clock.now - start).formatted(.units(allowed: [.seconds, .milliseconds])))")
            return result
        }

        let all = try conversations(in: db, limits: Limits(days: nil, hideUnanswered: false), maxDays: nil)
        let shared = try await timed("Finding the shared conversations") { try conversations(in: db, limits: limits, maxDays: nil) }
        lines.append("Conversations: \(shared.count) of \(all.count) shared, \(all.count { !$0.answered }) never answered")

        let rows = Set(shared.flatMap(\.rows))
        var count = (messages: 0, shared: 0, unreadable: 0, app: 0, unsent: 0, held: 0, numbers: 0)
        try await timed("Reading every message") {
            try messages(in: db, chats: nil, from: 1, before: nil) { message in
                count.messages += 1
                guard rows.contains(message.chat) else { return true }
                count.shared += 1
                let item = item(message, words: nil)
                if item.withheld != nil { count.held += 1 }
                switch item.kind {
                case "unreadable": count.unreadable += 1
                case "app": count.app += 1
                case "unsent": count.unsent += 1
                default: if SignInCodes.hasNumber(item.text ?? "") { count.numbers += 1 }
                }
                return true
            }
        }
        lines.append("Messages: \(count.messages), of which \(count.shared) in shared conversations")
        lines.append("In those: \(count.unreadable) unreadable, \(count.app) app, \(count.unsent) unsent, \(count.held) held back")
        lines.append("Not held back but with a number that could be a code: \(count.numbers)")

        let caller = Caller(clientID: "", name: "")
        _ = try await timed("list_chats") { try await call("list_chats", args: Data("{}".utf8), caller: caller) }
        if let busiest = shared.first {
            let args = try JSONEncoder().encode(["id": busiest.id])
            _ = try await timed("read_chat") { try await call("read_chat", args: args, caller: caller) }
        }
        let args = try JSONEncoder().encode(["query": UUID().uuidString])
        let found = try await timed("search_messages, finding nothing") { try await call("search_messages", args: args, caller: caller) }
        lines.append("That search went through everything: \(found.range(of: Data("next_cursor".utf8)) == nil ? "yes" : "no")")
        return lines.joined(separator: "\n")
    }
}
