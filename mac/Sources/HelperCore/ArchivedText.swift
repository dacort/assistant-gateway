import Foundation

/// The text of an attributed string archived in the old "typedstream" format,
/// which is where Messages keeps most of its text.
///
/// Foundation's own reader is deprecated and crashes on damaged data, and all
/// that's wanted is the string. It's the first thing in the archive, so the
/// attributes after it are never looked at.
enum ArchivedText {
    /// Nil when this isn't such an archive or it's damaged.
    static func string(in archive: Data) -> String? {
        let bytes = [UInt8](archive)
        guard bytes.dropFirst(2).starts(with: "streamtyped".utf8),
            let name = bytes.firstRange(of: Array("NSString".utf8)),
            // A value of one type, "+", which is bytes with their count in front.
            let type = bytes[name.upperBound...].prefix(12).firstRange(of: [0x84, 0x01, 0x2B] as [UInt8])
        else { return nil }
        var at = type.upperBound

        func number(bytes count: Int) -> Int? {
            guard at + count <= bytes.count else { return nil }
            defer { at += count }
            return bytes[at..<at + count].reversed().reduce(0) { $0 << 8 | Int($1) }
        }
        guard let first = number(bytes: 1) else { return nil }
        let length: Int? =
            switch first {
            case 0x81: number(bytes: 2)
            case 0x82: number(bytes: 4)
            case ..<0x80: first
            default: nil
            }
        guard let length, at + length <= bytes.count else { return nil }
        return String(bytes: bytes[at..<at + length], encoding: .utf8)
    }
}
