import Foundation

/// A gateway this Mac is paired with. `key` is a secret.
public struct Pairing: Sendable, Hashable, Codable {
    public let gateway: URL
    public let id: String
    public let name: String
    public let key: String

    public init(gateway: URL, id: String, name: String, key: String) {
        self.gateway = gateway
        self.id = id
        self.name = name
        self.key = key
    }

    /// Reads a gateway address as a person types it. Only HTTPS is allowed,
    /// except to this Mac itself, because the key travels with every request.
    public static func gatewayURL(from text: String) throws -> URL {
        var text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if !text.contains("://") { text = "https://" + text }
        guard let parts = URLComponents(string: text), let host = parts.host, !host.isEmpty else {
            throw GatewayError.badAddress
        }
        let local = ["localhost", "127.0.0.1", "::1", "[::1]"].contains(host.lowercased())
        guard parts.scheme == "https" || (parts.scheme == "http" && local),
            parts.user == nil, parts.password == nil
        else { throw GatewayError.notSecure }
        var clean = URLComponents()
        clean.scheme = parts.scheme
        clean.host = host
        clean.port = parts.port
        guard let url = clean.url else { throw GatewayError.badAddress }
        return url
    }
}

public enum GatewayError: LocalizedError, Sendable, Hashable {
    case badAddress
    case notSecure
    case unpaired
    case refused(Int, String)

    public var errorDescription: String? {
        switch self {
        case .badAddress: "That doesn't look like a gateway address."
        case .notSecure: "The gateway address must start with https://."
        case .unpaired: "The gateway no longer knows this Mac. Pair it again."
        case .refused(let status, let message): message.isEmpty ? "The gateway answered with error \(status)." : message
        }
    }
}
