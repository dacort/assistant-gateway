import Foundation
import Network

/// A tiny HTTP server for the pages in Pages.swift. It logs every request, so "the blocked page was
/// never contacted" can be checked from the server's side.
public final class FixtureServer: @unchecked Sendable {
    private let listener: NWListener
    private let queue = DispatchQueue(label: "fixtures")
    private let lock = NSLock()
    private var seen: [String] = []
    /// Where /redirect-out and the escape links lead: a second server that is not exempt from the block.
    public var outside: UInt16 = 0

    public var port: UInt16 { listener.port?.rawValue ?? 0 }
    public var requests: [String] { lock.withLock { seen } }
    public func reset() { lock.withLock { seen = [] } }

    public init(port: UInt16 = 0) throws {
        let p = NWParameters.tcp
        p.allowLocalEndpointReuse = true
        p.requiredInterfaceType = .loopback
        listener = try NWListener(using: p, on: port == 0 ? .any : NWEndpoint.Port(rawValue: port)!)
        let ready = DispatchSemaphore(value: 0)
        listener.stateUpdateHandler = { if case .ready = $0 { ready.signal() } }
        listener.newConnectionHandler = { [weak self] c in
            guard let self else { return }
            c.start(queue: self.queue)
            self.read(c, Data())
        }
        listener.start(queue: queue)
        guard ready.wait(timeout: .now() + 5) == .success else { throw CocoaError(.featureUnsupported) }
    }
    public func stop() { listener.cancel() }

    private func read(_ c: NWConnection, _ sofar: Data) {
        c.receive(minimumIncompleteLength: 1, maximumLength: 65536) { [weak self] d, _, done, err in
            guard let self else { return c.cancel() }
            let all = sofar + (d ?? Data())
            guard let end = all.range(of: Data("\r\n\r\n".utf8)) else {
                if done || err != nil { c.cancel() } else { self.read(c, all) }
                return
            }
            let head = String(decoding: all[..<end.lowerBound], as: UTF8.self)
            let line = head.split(separator: "\r\n").first?.split(separator: " ").map(String.init) ?? []
            guard line.count >= 2 else { return c.cancel() }
            self.lock.withLock { self.seen.append(line[0] + " " + line[1]) }
            let r = self.respond(path: line[1])
            let extra = r.headers.map { "\($0): \($1)\r\n" }.joined()
            let out = "HTTP/1.1 \(r.status) X\r\nContent-Type: \(r.type)\r\nContent-Length: \(r.body.utf8.count)\r\nCache-Control: no-store\r\nConnection: close\r\nAccess-Control-Allow-Origin: *\r\n\(extra)\r\n\(r.body)"
            c.send(content: Data(out.utf8), completion: .contentProcessed { _ in c.cancel() })
        }
    }

    private struct Response { var status = 200; var type = "text/html; charset=utf-8"; var headers: [String: String] = [:]; var body = "" }
    private func respond(path: String) -> Response {
        let name = String(path.split(separator: "?", maxSplits: 1).first ?? "/")
        switch name {
        case "/redirect-out": return Response(status: 302, headers: ["Location": "http://127.0.0.1:\(outside)/outside"])
        case "/redirect-in": return Response(status: 302, headers: ["Location": "/plain"])
        case "/file.zip": return Response(type: "application/zip", headers: ["Content-Disposition": "attachment; filename=file.zip"], body: "PK")
        case "/slow": Thread.sleep(forTimeInterval: 2); return Response(body: Pages.html("Slow", "slow page"))
        default:
            guard let body = Pages.all[name] else { return Response(status: 404, body: Pages.html("Missing", "no such page")) }
            return Response(body: body.replacingOccurrences(of: "{PORT}", with: "\(port)").replacingOccurrences(of: "{OUT}", with: "\(outside)"))
        }
    }
}
