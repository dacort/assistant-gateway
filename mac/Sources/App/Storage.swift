import AppKit
import HelperCore
import Security

/// The pairing, key included, as one Keychain item.
///
/// It belongs in the data protection keychain, where "this device only" is
/// enforced. That one needs an entitlement only a provisioning profile can
/// grant, so builds without one use the login keychain, where only this app
/// can read it without asking but backups and migrations include it.
enum KeyStore {
    private static let places = [true, false]  // whether to use data protection

    private static func query(protected: Bool) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: "com.dacort.assistant-gateway.mac",
            kSecAttrAccount as String: "pairing",
            kSecUseDataProtectionKeychain as String: protected,
        ]
    }

    static func load() throws -> Pairing? {
        for protected in places {
            var item: CFTypeRef?
            let query = query(protected: protected).merging([kSecReturnData as String: true]) { $1 }
            let status = SecItemCopyMatching(query as CFDictionary, &item)
            if status == errSecItemNotFound || (protected && status == errSecMissingEntitlement) { continue }
            guard status == errSecSuccess, let data = item as? Data else { throw KeychainError(status: status) }
            return try JSONDecoder().decode(Pairing.self, from: data)
        }
        return nil
    }

    static func save(_ pairing: Pairing) throws {
        let new: [String: Any] = [
            kSecValueData as String: try JSONEncoder().encode(pairing),
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        for protected in places {
            let query = query(protected: protected)
            // Updating in place keeps the old pairing if this fails.
            var status = SecItemUpdate(query as CFDictionary, new as CFDictionary)
            if status == errSecItemNotFound { status = SecItemAdd(query.merging(new) { $1 } as CFDictionary, nil) }
            if protected, status == errSecMissingEntitlement { continue }
            guard status == errSecSuccess else { throw KeychainError(status: status) }
            return
        }
    }

    static func delete() throws {
        for protected in places {
            let status = SecItemDelete(query(protected: protected) as CFDictionary)
            if status == errSecItemNotFound || (protected && status == errSecMissingEntitlement) { continue }
            guard status == errSecSuccess else { throw KeychainError(status: status) }
        }
    }

    struct KeychainError: LocalizedError {
        let status: OSStatus
        var errorDescription: String? {
            "The Keychain refused: " + (SecCopyErrorMessageString(status, nil) as String? ?? "error \(status)")
        }
    }
}

/// Read-only access to a folder, which the user grants by picking it. That
/// avoids Full Disk Access, which would open everything else too.
@MainActor
struct FolderAccess {
    static let notes = FolderAccess(key: "notesFolder", app: "Notes", path: "Library/Group Containers/group.com.apple.notes")
    static let messages = FolderAccess(key: "messagesFolder", app: "Messages", path: "Library/Messages")

    private let key, app: String
    private let folder: URL

    private init(key: String, app: String, path: String) {
        self.key = key
        self.app = app
        // NSHomeDirectory() is the sandbox container, so ask for the real home.
        folder = URL(fileURLWithPath: String(cString: getpwuid(getuid()).pointee.pw_dir))
            .appending(path: path, directoryHint: .isDirectory)
    }

    /// The folder granted earlier, open for as long as the app runs.
    func saved() -> URL? {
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

    func ask() throws -> URL? {
        let panel = NSOpenPanel()
        panel.message = "This is where \(app) keeps its data. Click Allow Reading to let the app search it. It can't change anything."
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

    func forget() { UserDefaults.standard.removeObject(forKey: key) }

    private func save(_ url: URL) throws {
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
