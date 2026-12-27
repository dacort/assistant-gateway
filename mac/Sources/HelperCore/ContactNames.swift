import Foundation

/// Names for the phone numbers and email addresses Messages stores.
public struct ContactNames: Sendable {
    private var names: [String: Set<String>] = [:]

    public init() {}

    public mutating func add(_ name: String, handles: [String]) {
        guard !name.isEmpty else { return }
        for key in Set(handles.flatMap(Self.keys)) { names[key, default: []].insert(name) }
    }

    /// Everyone who has this number or address, since people share them.
    public func name(for handle: String) -> String? {
        for key in Self.keys(handle) {
            if let found = names[key] { return found.sorted().joined(separator: " / ") }
        }
        return nil
    }

    /// Ways to look a handle up, best first. A number saved without its
    /// country code still matches on its last ten digits; shorter ones could
    /// belong to someone else.
    private static func keys(_ handle: String) -> [String] {
        if handle.contains("@") { return [handle.trimmingCharacters(in: .whitespaces).lowercased()] }
        let digits = handle.filter { $0.isASCII && $0.isNumber }
        guard !digits.isEmpty else { return [] }
        return digits.count > 10 ? [digits, String(digits.suffix(10))] : [digits]
    }
}
