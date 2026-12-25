import CryptoKit
import Foundation
import Testing

@testable import HelperCore

/// Runs GatewayClient against the real gateway:
///
///     go build -o /tmp/gateway . && cd mac && GATEWAY_BIN=/tmp/gateway swift test
@Suite(.enabled(if: Gateway.binary != nil, "set GATEWAY_BIN to a built gateway"))
struct GatewayTests {
    @Test(.timeLimit(.minutes(1)))
    func pairAnswerReconnectAndRemove() async throws {
        let gateway = try Gateway()
        defer { gateway.stop() }
        try await gateway.start()
        try await gateway.setUp()
        let token = try await gateway.connectAssistant()

        let address = try Pairing.gatewayURL(from: gateway.url.absoluteString)
        let code = try await gateway.pairingCode()
        let pairing = try await GatewayClient.pair(gateway: address, code: code, name: "Test Mac")
        await #expect(throws: GatewayError.self, "the code works once") {
            try await GatewayClient.pair(gateway: address, code: code, name: "Second")
        }

        let (states, state) = AsyncStream.makeStream(of: GatewayClient.State.self)
        let (entries, entry) = AsyncStream.makeStream(of: LogEntry.self)
        var seen = states.makeAsyncIterator()
        var logged = entries.makeAsyncIterator()
        let client = GatewayClient(
            pairing: pairing, version: "test", modules: [StandIn()],
            onState: { state.yield($0) }, onLog: { entry.yield($0) })
        let running = Task { await client.run() }
        defer { running.cancel() }

        while let next = await seen.next(), next != .connected {}
        let found = try await gateway.call("search_notes", ["query": "garden", "limit": 500], token: token)
        #expect(!found.isError)
        // The limit is the policy's, so the call went through it.
        #expect(found.text.contains("garden for Test Assistant, limit 25"))
        #expect(await logged.next()?.outcome == "Answered")
        let missing = try await gateway.call("read_note", ["id": "gone"], token: token)
        #expect(missing.isError && missing.text.contains("No available note"))
        #expect(await logged.next()?.outcome == "Failed: not_found")
        try await client.send([HelperEvent(kind: "browser_visit", detail: ["url": "https://shop.example/"])])

        // Turning a tool off reaches the gateway without restarting the app.
        await client.update(modules: [])
        while let next = await seen.next(), next != .connected {}
        let off = try await gateway.call("search_notes", ["query": "x"], token: token)
        #expect(off.isError && off.text.contains("turned off"))
        await client.update(modules: [StandIn()])
        while let next = await seen.next(), next != .connected {}

        gateway.stop()
        var dropped = false
        while let next = await seen.next() {
            if case .offline = next { dropped = true; break }
        }
        #expect(dropped)
        try await gateway.start()
        while let next = await seen.next(), next != .connected {}
        #expect(try await !gateway.call("search_notes", ["query": "again"], token: token).isError)

        try await GatewayClient.unpair(pairing)
        try await GatewayClient.unpair(pairing)  // already gone is fine
        while let next = await seen.next(), next != .unpaired {}
        await running.value  // it gives up rather than trying again
    }
}

private struct StandIn: HelperModule {
    let name = "Stand-in"
    let tools = ["search_notes", "read_note"]

    func call(_ tool: String, args: Data, caller: Caller) async throws -> Data {
        guard tool == "search_notes" else { throw NotesModule.notFound }
        let args = try JSONDecoder().decode(NotesModule.SearchArgs.self, from: args)
        return try JSONEncoder().encode(["items": [["title": "\(args.query ?? "") for \(caller.name), limit \(args.limit ?? 0)"]]])
    }
}

/// A gateway process with its own data folder, and what its owner and an
/// assistant do with it. Stopping it keeps the data for the next start.
private final class Gateway {
    static let binary = ProcessInfo.processInfo.environment["GATEWAY_BIN"]

    let url: URL
    private let port: UInt16
    private let password = UUID().uuidString
    private let data = FileManager.default.temporaryDirectory.appending(path: "gateway-test-" + UUID().uuidString)
    private var process: Process?
    private let web = URLSession(configuration: .ephemeral, delegate: StayPut(), delegateQueue: nil)

    init() throws {
        port = try Self.freePort()
        url = URL(string: "http://localhost:\(port)")!
    }

    deinit { try? FileManager.default.removeItem(at: data) }

    func start() async throws {
        let repo = URL(filePath: #filePath).appending(path: "../../../..").standardized
        let process = Process()
        process.executableURL = URL(filePath: Self.binary!)
        // Only this, so the developer's own tokens never reach it.
        process.environment = [
            "LISTEN_ADDR": "localhost:\(port)", "PUBLIC_URL": url.absoluteString, "DATA_DIR": data.path,
            "POLICY_PATH": repo.appending(path: "policy.yaml").path, "ADMIN_PASSWORD": password,
        ]
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        try process.run()
        self.process = process
        while process.isRunning {
            if let (_, response) = try? await web.data(from: url.appending(path: "healthz")),
                (response as? HTTPURLResponse)?.statusCode == 200
            { return }
            try await Task.sleep(for: .milliseconds(50))
        }
        throw Failure("the gateway exited with status \(process.terminationStatus)")
    }

    func stop() {
        process?.terminate()
        process?.waitUntilExit()
        process = nil
    }

    // MARK: The owner

    func setUp() async throws {
        _ = try await post("setup", form: ["email": "owner@example.test", "password": password], expect: 303)
    }

    func pairingCode() async throws -> String {
        let (page, _) = try await post("account/mac", form: [:], expect: 200)
        guard let code = page.firstMatch(of: /value="([A-Z0-9]{5}-[A-Z0-9]{5})"/) else { throw Failure("no code on the page") }
        return String(code.1)
    }

    // MARK: An assistant

    /// Registers, is approved with the admin password, and returns its token.
    func connectAssistant() async throws -> String {
        struct Client: Decodable { let client_id: String }
        struct Token: Decodable { let access_token: String }
        let redirect = "http://127.0.0.1:65530/callback"
        let verifier = UUID().uuidString + UUID().uuidString
        let challenge = Data(SHA256.hash(data: Data(verifier.utf8))).base64EncodedString()
            .replacing("+", with: "-").replacing("/", with: "_").replacing("=", with: "")
        let (registered, _) = try await post(
            "register", json: ["client_name": "Test Assistant", "redirect_uris": [redirect]], expect: 201)
        let id = try JSONDecoder().decode(Client.self, from: Data(registered.utf8)).client_id
        let (_, approved) = try await post(
            "authorize",
            form: [
                "client_id": id, "redirect_uri": redirect, "state": "s", "code_challenge": challenge, "decision": "allow",
                "password": password,
            ], expect: 302)
        let landing = URLComponents(string: approved.value(forHTTPHeaderField: "Location") ?? "")
        guard let code = landing?.queryItems?.first(where: { $0.name == "code" })?.value else { throw Failure("no code") }
        let (token, _) = try await post(
            "token",
            form: [
                "grant_type": "authorization_code", "code": code, "client_id": id, "redirect_uri": redirect,
                "code_verifier": verifier,
            ], expect: 200)
        return try JSONDecoder().decode(Token.self, from: Data(token.utf8)).access_token
    }

    /// One tool call in the sessionless protocol, which survives a restart.
    func call(_ tool: String, _ args: [String: Any], token: String) async throws -> (isError: Bool, text: String) {
        struct Answer: Decodable {
            struct Result: Decodable {
                struct Content: Decodable { let text: String? }
                let isError: Bool?
                let content: [Content]
            }
            let result: Result
        }
        let version = "2026-07-28"
        let meta: [String: Any] = [
            "io.modelcontextprotocol/protocolVersion": version,
            "io.modelcontextprotocol/clientInfo": ["name": "test", "version": "0"],
            "io.modelcontextprotocol/clientCapabilities": [String: Any](),
        ]
        let (body, _) = try await post(
            "mcp",
            json: [
                "jsonrpc": "2.0", "id": 1, "method": "tools/call",
                "params": ["name": tool, "arguments": args, "_meta": meta],
            ],
            headers: [
                "Authorization": "Bearer " + token, "Accept": "application/json, text/event-stream",
                "MCP-Protocol-Version": version, "Mcp-Method": "tools/call", "Mcp-Name": tool,
            ], expect: 200)
        // The answer is plain JSON or the data line of an event stream.
        let line = body.split(separator: "\n").last { $0.hasPrefix("data:") }?.dropFirst(5) ?? body[...]
        let result = try JSONDecoder().decode(Answer.self, from: Data(line.utf8)).result
        return (result.isError ?? false, result.content.compactMap(\.text).joined())
    }

    // MARK: HTTP

    private func post(_ path: String, form: [String: String], expect status: Int) async throws -> (String, HTTPURLResponse) {
        var fields = URLComponents()
        fields.queryItems = form.map { URLQueryItem(name: $0.key, value: $0.value) }
        var headers = ["Content-Type": "application/x-www-form-urlencoded"]
        if path.hasPrefix("account/") {  // /token would take it for client credentials
            headers["Authorization"] = "Basic " + Data("owner:\(password)".utf8).base64EncodedString()
        }
        return try await post(path, Data((fields.percentEncodedQuery ?? "").utf8), headers: headers, expect: status)
    }

    private func post(
        _ path: String, json: [String: Any], headers: [String: String] = [:], expect status: Int
    ) async throws -> (String, HTTPURLResponse) {
        try await post(
            path, JSONSerialization.data(withJSONObject: json),
            headers: headers.merging(["Content-Type": "application/json"]) { $1 }, expect: status)
    }

    private func post(
        _ path: String, _ body: Data, headers: [String: String], expect status: Int
    ) async throws -> (String, HTTPURLResponse) {
        var request = URLRequest(url: url.appending(path: path))
        request.httpMethod = "POST"
        request.httpBody = body
        request.allHTTPHeaderFields = headers
        let (data, response) = try await web.data(for: request)
        let text = String(decoding: data, as: UTF8.self)
        guard let response = response as? HTTPURLResponse, response.statusCode == status else {
            throw Failure("/\(path) answered \((response as? HTTPURLResponse)?.statusCode ?? 0): \(text.prefix(300))")
        }
        return (text, response)
    }

    private static func freePort() throws -> UInt16 {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        defer { close(fd) }
        var address = sockaddr_in()
        address.sin_family = sa_family_t(AF_INET)
        address.sin_addr.s_addr = inet_addr("127.0.0.1")
        var size = socklen_t(MemoryLayout<sockaddr_in>.size)
        let bound = withUnsafeMutablePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(fd, $0, size) == 0 && getsockname(fd, $0, &size) == 0 }
        }
        guard bound else { throw Failure("no free port") }
        return UInt16(bigEndian: address.sin_port)
    }

    struct Failure: Error, CustomStringConvertible {
        let description: String
        init(_ description: String) { self.description = description }
    }
}

/// Redirects are answers here: consent puts its code in one.
private final class StayPut: NSObject, URLSessionTaskDelegate {
    func urlSession(
        _ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest
    ) async -> URLRequest? { nil }
}
