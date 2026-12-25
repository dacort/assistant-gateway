// Package sqlitedb opens the gateway's SQLite files the same way everywhere:
// WAL, a busy timeout, one connection, and columns added to older files.
package sqlitedb

import (
	"database/sql"
	"strings"

	_ "modernc.org/sqlite"
)

// Column is a column added after a table first shipped.
type Column struct{ table, name, def string }

// Col names a column added to table later; def is its type and default,
// e.g. "TEXT NOT NULL DEFAULT ”".
func Col(table, name, def string) Column { return Column{table, name, def} }

// Open opens path, runs schema (CREATE ... IF NOT EXISTS statements; may be
// empty) and adds any of added that an older file lacks. path may carry its
// own query, e.g. "x.db?_pragma=secure_delete(on)".
func Open(path, schema string, added ...Column) (*sql.DB, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	db, err := sql.Open("sqlite", path+sep+"_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if schema != "" {
		if _, err := db.Exec(schema); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := AddColumns(db, added...); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// AddColumns adds each column its table doesn't have yet.
func AddColumns(db *sql.DB, cols ...Column) error {
	for _, c := range cols {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.name + ` ` + c.def); err != nil {
				return err
			}
		}
	}
	return nil
}
