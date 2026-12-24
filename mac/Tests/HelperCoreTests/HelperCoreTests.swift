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
        let text = String(repeating: "before ", count: 40) + "tomatoes\n" + String(repeating: "after ", count: 40)
        let snippet = try #require(NotesModule.snippet(of: text, around: ["tomatoes"]))
        #expect(snippet.contains("tomatoes after") && snippet.hasPrefix("…") && snippet.hasSuffix("…"))
        #expect(snippet.count < 170)
        #expect(NotesModule.snippet(of: "short", around: ["absent"]) == "short")
    }

    @Test func longNotesPage() {
        let text = String(repeating: "é", count: NotesModule.pageSize + 5)
        let first = NotesModule.page(text, from: 0)
        #expect(first.next == NotesModule.pageSize && first.total == text.count)
        let last = NotesModule.page(text, from: first.next!)
        #expect(last.text.count == 5 && last.next == nil)
        #expect(NotesModule.page(text, from: 1_000_000).text.isEmpty)
    }

    @Test func excludedFoldersCoverSubfolders() {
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
