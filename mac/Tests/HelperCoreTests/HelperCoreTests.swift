import Foundation
import Testing

@testable import HelperCore

@Suite struct AddressTests {
    @Test(arguments: [
        ("gw.example.com", "https://gw.example.com"),
        (" https://gw.example.com/account ", "https://gw.example.com"),
        ("http://localhost:8080", "http://localhost:8080"),
    ])
    func accepts(typed: String, url: String) throws {
        #expect(try Pairing.gatewayURL(from: typed).absoluteString == url)
    }

    @Test(arguments: ["http://gw.example.com", "http://localhost.example.com", "ftp://gw.example.com", "https://a:b@gw.example.com", ""])
    func refuses(typed: String) {
        #expect(throws: GatewayError.self) { try Pairing.gatewayURL(from: typed) }
    }
}

@Suite struct NotesTextTests {
    @Test func everyWordMustMatchInAnyOrder() {
        let words = NotesModule.words("“Café” plan,")
        #expect(words == ["Café", "plan"])
        #expect(NotesModule.contains(words, in: "Plan for the new cafe"))
        #expect(!NotesModule.contains(words, in: "Plan for the garden"))
    }

    @Test func snippetSurroundsTheMatch() throws {
        let text = String(repeating: "before ", count: 80) + "tomatoes\n" + String(repeating: "after ", count: 80)
        let snippet = try #require(NotesModule.snippet(of: text, around: ["tomatoes"]))
        #expect(snippet.visible.contains("tomatoes after") && snippet.visible.count == 160)
        #expect(snippet.before == NotesModule.context && snippet.after == NotesModule.context)
        #expect(NotesModule.snippet(of: "short", around: ["absent"])?.visible == "short")
    }

    @Test func longNotesPage() {
        let text = String(repeating: "e", count: NotesModule.pageSize + 5)
        let first = NotesModule.page(text, from: 0)
        #expect(first.next == NotesModule.pageSize && first.total == text.count)
        #expect(first.excerpt.before == 0 && first.excerpt.after == 5)
        let last = NotesModule.page(text, from: first.next!)
        #expect(last.excerpt.visible == "eeeee" && last.excerpt.before == NotesModule.context && last.next == nil)
        #expect(NotesModule.page(text, from: 1_000_000).excerpt.visible.isEmpty)
    }

    /// Pages must join up to the whole text and fit the gateway's budget,
    /// whatever is in them.
    @Test(arguments: ["é", "日", "👩‍👩‍👧", "<", "\n", "\u{1}"])
    func pagesLoseNothing(_ piece: String) throws {
        let text = String(repeating: piece, count: 9_000)
        var joined = ""
        var offset: Int? = 0
        while let from = offset {
            let page = NotesModule.page(text, from: from)
            #expect(page.excerpt.visible.unicodeScalars.reduce(0) { $0 + NotesModule.jsonBytes($1) } <= NotesModule.pageBytes)
            joined.unicodeScalars.append(contentsOf: page.excerpt.visible.unicodeScalars)
            offset = page.next
            if let next = offset { try #require(next > from) }
        }
        #expect(joined == text)
    }

    @Test func folderPathsEndEvenInALoop() {
        let parents = ["grandchild": "child", "child": "top", "a": "b", "b": "a"]
        #expect(NotesModule.ancestry("grandchild", parents: parents) == ["grandchild", "child", "top"])
        #expect(NotesModule.ancestry("a", parents: parents) == ["a", "b"])  // a loop ends
    }
}

@Suite struct LineTests {
    @Test func callArguments() throws {
        let line = Data(#"{"type":"call","id":"1","tool":"t","args":{"query":"x","limit":3},"caller":{"client_id":"c","name":"Claude"}}"#.utf8)
        let args = try JSONDecoder().decode(NotesModule.SearchArgs.self, from: GatewayClient.args(in: line))
        #expect(args.query == "x" && args.limit == 3)
        #expect(try JSONDecoder().decode(GatewayClient.Line.self, from: line).caller?.name == "Claude")
        #expect(GatewayClient.args(in: Data(#"{"type":"call"}"#.utf8)) == Data("{}".utf8))
    }
}

@Suite struct EventQueueTests {
    @Test func keepsOrderWhenABatchDoesNotArrive() {
        var queue = EventQueue()
        for i in 0..<30 { queue.add(HelperEvent(kind: "k", detail: ["n": "\(i)", "url": String(repeating: "x", count: 900)])) }
        let batch = queue.take()
        #expect(batch.count == EventQueue.batch && batch[0].detail["url"]?.count == 500)
        queue.add(HelperEvent(kind: "k", detail: ["n": "30"]))
        queue.putBack(batch)
        #expect(queue.waiting.map { $0.detail["n"] } == (0...30).map { "\($0)" })
    }

    @Test func aRefusedBatchLosesOnlyTheBadEvent() {
        var queue = EventQueue()
        for i in 0..<5 { queue.add(HelperEvent(kind: "k", detail: ["n": "\(i)"])) }
        queue.refused(queue.take())
        queue.add(HelperEvent(kind: "k", detail: ["n": "5"]))
        var logged: [String] = []
        for _ in 0..<5 {
            let one = queue.take()
            #expect(one.count == 1)
            if one[0].detail["n"] == "2" { queue.refused(one) } else { logged.append(one[0].detail["n"]!) }
        }
        #expect(logged == ["0", "1", "3", "4"] && queue.take().map { $0.detail["n"] } == ["5"])
        #expect(queue.waiting.isEmpty)
    }

    @Test func oneCharacterCanBeLong() {
        let title = "a" + String(repeating: "\u{301}", count: 40_000)
        #expect(title.count == 1 && EventQueue.cut(title).utf8.count <= EventQueue.longest)
        #expect(EventQueue.cut("short é") == "short é")
    }

    @Test func dropsTheOldestWhenFull() {
        var queue = EventQueue()
        for i in 0..<(EventQueue.limit + 5) { queue.add(HelperEvent(kind: "k", detail: ["n": "\(i)"])) }
        #expect(queue.waiting.count == EventQueue.limit && queue.waiting[0].detail["n"] == "5")
    }
}
