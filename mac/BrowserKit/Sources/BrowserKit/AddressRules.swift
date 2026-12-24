import Foundation

/// Sites the owner has closed to the assistant, or the only ones it may visit.
/// An entry covers the host and its subdomains.
public struct SiteRules: Sendable, Equatable {
    public var blocked: Set<String>
    /// When set, pages (top-level addresses) outside these sites are refused. Resources and
    /// embedded frames are not limited by it, because most sites load from other hosts.
    public var allowOnly: Set<String>?

    public init(blocked: Set<String> = [], allowOnly: Set<String>? = nil) {
        self.blocked = Set(blocked.compactMap(AddressRules.normalizedHost))
        self.allowOnly = allowOnly.map { Set($0.compactMap(AddressRules.normalizedHost)) }
    }
}

struct AddressRules: Sendable {
    var sites = SiteRules()
    /// "host:port" pairs exempt from the local-address block. Only tests and the harness can set
    /// it (package access), so no app configuration can open the local network.
    var localExceptions: Set<String> = []

    static let localSuffixes = ["localhost", "local", "internal", "home.arpa", "lan", "intranet", "corp", "home", "localdomain"]

    /// Why an address may not be opened, or nil if it may.
    func refusal(_ url: URL, mainFrame: Bool) -> String? {
        let scheme = url.scheme?.lowercased() ?? ""
        if !mainFrame, ["about", "blob", "data"].contains(scheme) { return nil }
        if url.absoluteString == "about:blank" { return nil }
        guard scheme == "http" || scheme == "https" else { return "only web pages (http and https) can be opened" }
        guard let host = Self.host(url) else { return "the address has no valid host" }
        if isException(url, host: host) { return nil }
        if Self.isLocal(host: host) { return "local and private network addresses are blocked" }
        if sites.blocked.contains(where: { Self.covers($0, host) }) { return "this site is on the blocked list" }
        if mainFrame, let only = sites.allowOnly, !only.contains(where: { Self.covers($0, host) }) { return "this site is not on the allowed list" }
        return nil
    }

    /// The host in the encoded (xn--) form site lists use, with any %-escapes undone.
    static func host(_ url: URL) -> String? { url.host().flatMap { normalizedHost($0.removingPercentEncoding ?? $0) } }

    func isException(_ url: URL, host: String) -> Bool {
        !localExceptions.isEmpty && localExceptions.contains("\(host):\(url.port ?? (url.scheme == "https" ? 443 : 80))")
    }

    static func covers(_ site: String, _ host: String) -> Bool { host == site || host.hasSuffix("." + site) }

    /// Accepts a bare host or a full address, since people paste both into a site list.
    static func normalizedHost(_ s: String) -> String? {
        var h = s.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if h.contains("://") { h = URL(string: h)?.host(percentEncoded: false) ?? "" }
        if h.hasPrefix("[") && h.hasSuffix("]") { h = String(h.dropFirst().dropLast()) }
        while h.hasSuffix(".") { h.removeLast() }
        if h.hasPrefix("*.") { h.removeFirst(2) }
        if h.isEmpty || h.contains(where: { $0.isWhitespace || "/?#@".contains($0) }) { return nil }
        // Site lists may hold international names, but URLs always carry the encoded form.
        if !h.allSatisfy(\.isASCII) { h = URL(string: "https://\(h)/")?.host(percentEncoded: false) ?? h }
        return h
    }

    static func isLocal(host: String) -> Bool {
        if let ip = IPAddress(host) { return ip.isLocal }
        // Names without a dot resolve through the search domain, so they are always local.
        if !host.contains(".") { return true }
        return localSuffixes.contains { covers($0, host) }
    }

    /// What the assistant typed, as an address. Bare hosts get https.
    static func parse(_ raw: String) -> URL? {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !s.isEmpty, !s.contains(where: { $0.isWhitespace || $0.isNewline }) else { return nil }
        let hasScheme = s.range(of: "^[a-zA-Z][a-zA-Z0-9+.-]*:(?![0-9]+(/|$|\\?|#))", options: .regularExpression) != nil
        return URL(string: hasScheme ? s : "https://" + s)
    }

    /// The address as it may appear in logs: no query, fragment or sign-in part, since any of
    /// them can hold typed text or tokens. Other schemes are cut to the scheme (mailto: holds a person).
    static func loggable(_ url: URL?) -> String {
        guard let url, var c = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return "" }
        guard ["http", "https"].contains(c.scheme?.lowercased() ?? "") else { return (c.scheme ?? "") + ":" }
        c.query = nil; c.fragment = nil; c.user = nil; c.password = nil
        return c.string ?? ""
    }

    // MARK: content rules

    /// The same blocks for what pages load themselves (fetch, images, scripts, sockets), which never
    /// reaches the navigation delegate. WebKit's rule regexes have no alternation or {n}, hence one rule each.
    func contentRules() -> String {
        let start = "^[a-z]+://([^/@]*@)?", end = "[:/]", rest = "[0-9.]+"
        var hosts = Self.localSuffixes.map { "([^/:@]*\\.)?" + NSRegularExpression.escapedPattern(for: $0) + "\\.?" }
        hosts += ["0\\.", "10\\.", "127\\.", "169\\.254\\.", "192\\.168\\.", "192\\.0\\.0\\.", "198\\.1[89]\\.",
                  "172\\.1[6-9]\\.", "172\\.2[0-9]\\.", "172\\.3[01]\\.",
                  "100\\.6[4-9]\\.", "100\\.[7-9][0-9]\\.", "100\\.1[01][0-9]\\.", "100\\.12[0-7]\\.",
                  "22[4-9]\\.", "2[345][0-9]\\."].map { $0 + rest }
        hosts += ["\\[::1?\\]", "\\[::ffff:[0-9a-f:]+\\]", "\\[f[cd][0-9a-f]*:[0-9a-f:]*\\]", "\\[fe[89a-f][0-9a-f]:[0-9a-f:]*\\]"]
        hosts.append("[^/:@.\\[]+")
        hosts += sites.blocked.sorted().map { "([^/:@]*\\.)?" + NSRegularExpression.escapedPattern(for: $0) + "\\.?" }
        var rules: [[String: Any]] = hosts.map { ["trigger": ["url-filter": start + $0 + end], "action": ["type": "block"]] }
        for e in localExceptions.sorted() {
            rules.append(["trigger": ["url-filter": "^[a-z]+://" + NSRegularExpression.escapedPattern(for: e) + "/"], "action": ["type": "ignore-previous-rules"]])
        }
        return String(decoding: try! JSONSerialization.data(withJSONObject: rules, options: .sortedKeys), as: UTF8.self)
    }
}

/// An IP literal in any spelling a browser accepts, including 0x7f.1 and 2130706433.
struct IPAddress: Equatable, Sendable {
    let bytes: [UInt8]

    init?(_ s: String) {
        var v4 = in_addr(), v6 = in6_addr()
        // inet_aton also accepts trailing text after a space, which a host can't contain.
        if s.first?.isNumber == true, !s.contains(" "), inet_aton(s, &v4) == 1 {
            bytes = withUnsafeBytes(of: v4) { Array($0) }
        } else if s.contains(":"), inet_pton(AF_INET6, s.split(separator: "%", maxSplits: 1).first.map(String.init) ?? s, &v6) == 1 {
            bytes = withUnsafeBytes(of: v6) { Array($0) }
        } else { return nil }
    }
    init(bytes: [UInt8]) { self.bytes = bytes }

    var isLocal: Bool {
        if bytes.count == 4 {
            switch (bytes[0], bytes[1]) {
            case (0, _), (10, _), (127, _), (169, 254), (192, 168), (172, 16...31), (100, 64...127), (198, 18...19), (224..., _): return true
            case (192, 0): return bytes[2] == 0
            default: return false
            }
        }
        let head = bytes[0..<12]
        // IPv4 carried inside IPv6: mapped, compatible, NAT64 and 6to4.
        if head.elementsEqual([0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff]) || head.elementsEqual([0, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0]) || head.allSatisfy({ $0 == 0 }) {
            return IPAddress(bytes: Array(bytes[12...])).isLocal
        }
        if bytes[0] == 0x20 && bytes[1] == 0x02 { return IPAddress(bytes: Array(bytes[2..<6])).isLocal }
        return bytes[0] & 0xfe == 0xfc || bytes[0] == 0xff || (bytes[0] == 0xfe && bytes[1] & 0x80 == 0x80)
    }
}

enum HostResolver {
    /// True when a public-looking name points into the local network (localtest.me, split DNS).
    /// WebKit resolves the name again itself, so this can't stop DNS rebinding.
    static func resolvesToLocal(_ host: String) async -> Bool {
        if IPAddress(host) != nil { return false }
        return await withCheckedContinuation { done in
            let once = Once()
            let finish: @Sendable (Bool) -> Void = { if once.take() { done.resume(returning: $0) } }
            DispatchQueue.global(qos: .userInitiated).async { finish(lookup(host)) }
            DispatchQueue.global().asyncAfter(deadline: .now() + 3) { finish(false) }
        }
    }

    private static func lookup(_ host: String) -> Bool {
        var hints = addrinfo(), list: UnsafeMutablePointer<addrinfo>?
        hints.ai_socktype = SOCK_STREAM
        guard getaddrinfo(host, nil, &hints, &list) == 0 else { return false }
        defer { freeaddrinfo(list) }
        var next = list
        while let a = next {
            let raw = UnsafeRawPointer(a.pointee.ai_addr!)
            switch a.pointee.ai_family {
            case AF_INET: if IPAddress(bytes: withUnsafeBytes(of: raw.load(as: sockaddr_in.self).sin_addr) { Array($0) }).isLocal { return true }
            case AF_INET6: if IPAddress(bytes: withUnsafeBytes(of: raw.load(as: sockaddr_in6.self).sin6_addr) { Array($0) }).isLocal { return true }
            default: break
            }
            next = a.pointee.ai_next
        }
        return false
    }
}

final class Once: @unchecked Sendable {
    private let lock = NSLock()
    private var taken = false
    func take() -> Bool { lock.withLock { if taken { return false }; taken = true; return true } }
}
