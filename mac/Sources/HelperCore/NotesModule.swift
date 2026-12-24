import Foundation
import TopoText

/// Searches and reads Apple Notes, straight from its database. Read-only:
/// the folder grant doesn't allow writing, and TopoText never tries to.
public struct NotesModule: HelperModule {
    public let name = "Notes"
    public let tools = ["search_notes", "read_note"]

    private let store: Store
    private let excluded: Set<String>

    /// - Parameters:
    ///   - root: The Notes folder, with access already granted.
    ///   - excluded: IDs of folders to leave out, subfolders included.
    public init(root: URL, excluded: Set<String>) {
        store = Store(root: root)
        self.excluded = excluded
    }

    static let pageSize = 12_000
    static let searchTime = Duration.seconds(20)

    struct SearchArgs: Decodable {
        var query: String?
        var folder: String?
        var limit: Int?
        var cursor: String?
    }

    struct ReadArgs: Decodable {
        var id: String
        var offset: Int?
    }

    struct Summary: Encodable {
        let id, title: String
        let folder: String?
        let modified: Date?
        let snippet: String?
    }

    struct Results: Encodable {
        let items: [Summary]
        let nextCursor: String?
        let note: String?
    }

    struct Reading: Encodable {
        let id, title: String
        let folder: String?
        let created, modified: Date?
        let text: String
        let chars: Int
        let nextOffset: Int?
        let attachments: [String]?
    }

    public func call(_ tool: String, args: Data, caller: Caller) async throws -> Data {
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        encoder.keyEncodingStrategy = .convertToSnakeCase
        do {
            switch tool {
            case "search_notes": return try await encoder.encode(search(decode(args)))
            case "read_note": return try await encoder.encode(read(decode(args)))
            default: throw ToolError(code: "unknown_tool", message: "Notes doesn't offer \(tool).")
            }
        } catch let error as NotesError {
            throw Self.explain(error)
        }
    }

    private func decode<T: Decodable>(_ args: Data) throws -> T {
        do { return try JSONDecoder().decode(T.self, from: args) } catch {
            throw ToolError(code: "bad_arguments", message: "Those arguments don't fit this tool.")
        }
    }

    static func explain(_ error: NotesError) -> ToolError {
        switch error {
        case .noteNotFound, .noteLocked, .folderNotFound: notFound
        case .storeChanged: ToolError(code: "bad_cursor", message: "That cursor is out of date. Search again without it.")
        case .contentNotFound:
            ToolError(code: "not_synced", message: "That note has no contents on this Mac yet. It may still be syncing.")
        case .databaseBusy, .timedOut:
            ToolError(code: "busy", message: "Notes is busy on the user's Mac. Try again in a moment.")
        default:
            ToolError(code: "unreadable", message: "The user's Mac couldn't read Notes. They can check the gateway's app there.")
        }
    }

    // One answer for missing, locked, deleted and excluded notes, so an
    // assistant can't learn which it was.
    static let notFound = ToolError(code: "not_found", message: "No available note has that ID.")

    // MARK: Folders

    /// Folders to choose from in settings, as (ID, path).
    public func folders() async throws -> [(id: String, path: String)] {
        let all = try await store.folders().filter { !$0.isRecentlyDeleted }
        let accounts = Set(all.compactMap(\.account?.id))
        return all.map { folder in
            var path = Self.path(of: folder, in: all)
            if accounts.count > 1, let account = folder.account?.name { path = account + " › " + path }
            return (folder.id.description, path)
        }
    }

    static func path(of folder: Folder, in all: [Folder]) -> String {
        ancestry(folder.id.description, parents: parents(all)).reversed().compactMap { id in
            all.first { $0.id.description == id }?.name
        }.joined(separator: " › ")
    }

    static func parents(_ folders: [Folder]) -> [String: String] {
        Dictionary(uniqueKeysWithValues: folders.compactMap { folder in folder.parentID.map { (folder.id.description, $0.description) } })
    }

    /// The folder and everything above it, nearest first.
    static func ancestry(_ id: String, parents: [String: String]) -> [String] {
        var chain = [id]
        while let next = parents[chain.last!], !chain.contains(next) { chain.append(next) }
        return chain
    }

    /// Folders the user shares: not deleted, and not in an excluded folder.
    private func shared() async throws -> [Folder] {
        let all = try await store.folders()
        let parents = Self.parents(all)
        return all.filter { folder in
            !folder.isRecentlyDeleted
                && excluded.isDisjoint(with: Self.ancestry(folder.id.description, parents: parents))
        }
    }

    // MARK: Search

    private func search(_ args: SearchArgs) async throws -> Results {
        let shared = try await shared()
        var folders = shared
        if let name = args.folder?.trimmingCharacters(in: .whitespaces), !name.isEmpty {
            folders = shared.filter { $0.name.compare(name, options: [.caseInsensitive, .diacriticInsensitive]) == .orderedSame }
            guard !folders.isEmpty else { throw ToolError(code: "no_folder", message: "No available folder is called \(name).") }
        }
        guard !folders.isEmpty else { return Results(items: [], nextCursor: nil, note: nil) }
        let names = Dictionary(uniqueKeysWithValues: shared.map { ($0.id, $0.name) })
        let limit = min(max(args.limit ?? 10, 1), Note.FetchRequest.maximumLimit)
        var cursor: Note.FetchRequest.Cursor?
        if let text = args.cursor, !text.isEmpty {
            guard let parsed = Note.FetchRequest.Cursor(text) else { throw Self.explain(.storeChanged) }
            cursor = parsed
        }

        // TopoText matches one phrase, so it looks for the longest word and
        // the rest are checked here.
        let words = Self.words(args.query)
        let lead = words.max { $0.count < $1.count }
        var items: [Summary] = []
        let deadline = ContinuousClock.now + Self.searchTime
        repeat {
            try Task.checkCancellation()
            // Asking for exactly what's still needed means every match on a
            // page is used, so the page's cursor is also ours.
            let page = try await store.search(
                Note.FetchRequest(
                    query: lead, folderIDs: Set(folders.map(\.id)), limit: limit - items.count, scanLimit: 300, cursor: cursor))
            for note in page.notes where !note.isLocked {
                var snippet = note.snippet
                if !words.isEmpty {
                    let text = (try? await store.content(for: note.id).plainText()) ?? note.snippet ?? ""
                    guard Self.contains(words, in: note.title + "\n" + text) else { continue }
                    snippet = Self.snippet(of: text, around: words) ?? note.snippet
                }
                items.append(
                    Summary(
                        id: note.id.description, title: note.title, folder: note.folderID.flatMap { names[$0] },
                        modified: note.modificationDate, snippet: snippet))
            }
            cursor = page.nextCursor
        } while cursor != nil && items.count < limit && .now < deadline
        let partial = cursor != nil && items.count < limit
        return Results(
            items: items, nextCursor: cursor?.description,
            note: partial ? "Not every note was searched yet. Use next_cursor to go on." : nil)
    }

    static let loose: String.CompareOptions = [.caseInsensitive, .diacriticInsensitive]

    static func words(_ query: String?) -> [String] {
        (query ?? "").split(whereSeparator: \.isWhitespace)
            .map { $0.trimmingCharacters(in: CharacterSet(charactersIn: "\"“”'‘’,.;:!?()")) }
            .filter { !$0.isEmpty }
    }

    static func contains(_ words: [String], in text: String) -> Bool {
        words.allSatisfy { text.range(of: $0, options: loose) != nil }
    }

    /// Up to about 160 characters around the first matching word.
    static func snippet(of text: String, around words: [String]) -> String? {
        let flat = text.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        guard !flat.isEmpty else { return nil }
        let hit = words.compactMap { flat.range(of: $0, options: loose)?.lowerBound }.min() ?? flat.startIndex
        let start = flat.index(hit, offsetBy: -50, limitedBy: flat.startIndex) ?? flat.startIndex
        let end = flat.index(start, offsetBy: 160, limitedBy: flat.endIndex) ?? flat.endIndex
        return (start > flat.startIndex ? "…" : "") + flat[start..<end] + (end < flat.endIndex ? "…" : "")
    }

    // MARK: Read

    private func read(_ args: ReadArgs) async throws -> Reading {
        guard let id = Note.ID(args.id) else { throw Self.notFound }
        let note = try await store.note(for: id)
        guard !note.isLocked, !note.isRecentlyDeleted, let folderID = note.folderID,
            let folder = try await shared().first(where: { $0.id == folderID })
        else { throw Self.notFound }
        let content = try await store.content(for: id)
        let page = Self.page(content.markdown(), from: args.offset ?? 0)
        let files = content.paragraphs.flatMap(\.runs).compactMap(\.attachment)
            .filter { !$0.kind.isInline && $0.kind != .table && $0.kind != .webLink }
            .map { $0.fileName ?? $0.title ?? "Untitled" }
        return Reading(
            id: args.id, title: note.title, folder: folder.name, created: note.creationDate, modified: note.modificationDate,
            text: page.text, chars: page.total, nextOffset: page.next, attachments: files.isEmpty ? nil : files)
    }

    static func page(_ text: String, from offset: Int) -> (text: String, total: Int, next: Int?) {
        let total = text.count
        let start = min(max(offset, 0), total)
        let end = min(start + pageSize, total)
        return (String(text.dropFirst(start).prefix(end - start)), total, end < total ? end : nil)
    }
}
