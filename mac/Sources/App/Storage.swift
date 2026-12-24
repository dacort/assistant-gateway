import AppKit
import HelperCore
import Security

/// The pairing, key included, as one Keychain item.
enum KeyStore {
    private static var query: [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: "com.dacort.assistant-gateway.mac",
            kSecAttrAccount as String: "pairing",
        ]
    }

    static func load() throws -> Pairing? {
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query.merging([kSecReturnData as String: true]) { $1 } as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = item as? Data else { throw KeychainError(status: status) }
        return try JSONDecoder().decode(Pairing.self, from: data)
    }

    static func save(_ pairing: Pairing) throws {
        try delete()
        let data = try JSONEncoder().encode(pairing)
        let item = query.merging([
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]) { $1 }
        let status = SecItemAdd(item as CFDictionary, nil)
        guard status == errSecSuccess else { throw KeychainError(status: status) }
    }

    static func delete() throws {
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw KeychainError(status: status) }
    }

    struct KeychainError: LocalizedError {
        let status: OSStatus
        var errorDescription: String? {
            "The Keychain refused: " + (SecCopyErrorMessageString(status, nil) as String? ?? "error \(status)")
        }
    }
}

/// Read-only access to the Notes folder, which the user grants by picking it.
/// That avoids Full Disk Access, which would open everything else too.
@MainActor
enum NotesAccess {
    private static let key = "notesFolder"
    // NSHomeDirectory() is the sandbox container, so ask for the real home.
    static let folder = URL(fileURLWithPath: String(cString: getpwuid(getuid()).pointee.pw_dir))
        .appending(path: "Library/Group Containers/group.com.apple.notes", directoryHint: .isDirectory)

    /// The folder granted earlier, open for as long as the app runs.
    static func saved() -> URL? {
        guard let data = UserDefaults.standard.data(forKey: key) else { return nil }
        var stale = false
        guard
            let url = try? URL(
                resolvingBookmarkData: data, options: .withSecurityScope, relativeTo: nil, bookmarkDataIsStale: &stale),
            url.startAccessingSecurityScopedResource()
        else { return nil }
        if stale { try? save(url) }
        return url
    }

    static func ask() throws -> URL? {
        let panel = NSOpenPanel()
        panel.message = "This is where Notes keeps its data. Click Allow Reading to let the app search it. It can't change anything."
        panel.prompt = "Allow Reading"
        panel.directoryURL = folder
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.showsHiddenFiles = true
        guard panel.runModal() == .OK, let url = panel.url else { return nil }
        guard url.standardizedFileURL.path == folder.standardizedFileURL.path else { throw WrongFolder() }
        try save(url)
        return saved()
    }

    static func forget() { UserDefaults.standard.removeObject(forKey: key) }

    private static func save(_ url: URL) throws {
        let data = try url.bookmarkData(
            options: [.withSecurityScope, .securityScopeAllowOnlyReadAccess], includingResourceValuesForKeys: nil, relativeTo: nil)
        UserDefaults.standard.set(data, forKey: key)
    }

    struct WrongFolder: LocalizedError {
        var errorDescription: String? { "That's a different folder. Leave the one that opens selected and click Allow Reading." }
    }
}

/// The app's own record of what assistants asked for: times, names and
/// outcomes, never contents.
enum LogFile {
    static let limit = 500
    private static let url = URL.applicationSupportDirectory.appending(path: "log.json")

    static func load() -> [LogEntry] {
        (try? JSONDecoder().decode([LogEntry].self, from: Data(contentsOf: url))) ?? []
    }

    static func save(_ entries: [LogEntry]) {
        try? FileManager.default.createDirectory(at: .applicationSupportDirectory, withIntermediateDirectories: true)
        try? JSONEncoder().encode(entries).write(to: url, options: .atomic)
    }
}
