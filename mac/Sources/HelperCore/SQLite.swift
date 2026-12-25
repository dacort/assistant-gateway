import Foundation
import SQLite3

/// A database opened for reading only, for as long as one call takes.
final class SQLite {
    struct Failure: Error {
        let code: Int32
        let message: String
        var isBusy: Bool { [SQLITE_BUSY, SQLITE_LOCKED].contains(code & 0xff) }
    }

    enum Value {
        case int(Int64)
        case text(String)
    }

    /// The current row. Only valid inside the closure it's passed to.
    struct Row {
        fileprivate let statement: OpaquePointer

        func int(_ column: Int32) -> Int64 { sqlite3_column_int64(statement, column) }
        func bool(_ column: Int32) -> Bool { int(column) != 0 }
        func text(_ column: Int32) -> String? { sqlite3_column_text(statement, column).map { String(cString: $0) } }
        func data(_ column: Int32) -> Data? {
            sqlite3_column_blob(statement, column).map { Data(bytes: $0, count: Int(sqlite3_column_bytes(statement, column))) }
        }
    }

    private var handle: OpaquePointer?

    init(_ file: URL) throws {
        let status = sqlite3_open_v2(file.path(percentEncoded: false), &handle, SQLITE_OPEN_READONLY, nil)
        guard status == SQLITE_OK else {
            defer { sqlite3_close(handle) }
            throw failure(status)
        }
        sqlite3_busy_timeout(handle, 2_000)
    }

    deinit { sqlite3_close(handle) }

    /// Runs a query, handing over rows until `each` returns false.
    func query(_ sql: String, _ values: [Value] = [], each: (Row) throws -> Bool) throws {
        var statement: OpaquePointer?
        let status = sqlite3_prepare_v2(handle, sql, -1, &statement, nil)
        guard status == SQLITE_OK, let statement else { throw failure(status) }
        defer { sqlite3_finalize(statement) }
        for (index, value) in zip(Int32(1)..., values) {
            switch value {
            case .int(let number): sqlite3_bind_int64(statement, index, number)
            case .text(let text):
                sqlite3_bind_text(statement, index, text, -1, unsafeBitCast(-1, to: sqlite3_destructor_type.self))
            }
        }
        while true {
            switch sqlite3_step(statement) {
            case SQLITE_ROW: if try !each(Row(statement: statement)) { return }
            case SQLITE_DONE: return
            // An error part way must not pass for the end of the results.
            case let status: throw failure(status)
            }
        }
    }

    private func failure(_ status: Int32) -> Failure {
        Failure(code: status, message: handle.map { String(cString: sqlite3_errmsg($0)) } ?? "out of memory")
    }
}
