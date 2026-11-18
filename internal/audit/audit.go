// Package audit is an append-only SQLite log of every MCP tool call.
package audit

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Entry struct {
	ID         int64
	Time       time.Time
	UserID     string // "" for calls from before users existed (the owner's)
	ClientID   string
	ClientName string
	Profile    string
	Tool       string
	Args       string
	Decision   string // allow | deny | error | withheld
	Reason     string
	ResultN    int
	ResultB    int
	Redactions string
	DurationMS int64
}

type Log struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS calls (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  client_id TEXT NOT NULL,
  client_name TEXT NOT NULL,
  profile TEXT NOT NULL,
  tool TEXT NOT NULL,
  args TEXT NOT NULL,
  decision TEXT NOT NULL,
  reason TEXT NOT NULL,
  result_count INTEGER NOT NULL,
  result_bytes INTEGER NOT NULL,
  redactions TEXT NOT NULL,
  duration_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS calls_client ON calls(client_id, id);
-- Append-only at the storage layer, so a bug elsewhere in the gateway
-- cannot quietly rewrite history.
CREATE TRIGGER IF NOT EXISTS calls_no_update BEFORE UPDATE ON calls
  BEGIN SELECT RAISE(ABORT, 'audit log is append-only'); END;
CREATE TRIGGER IF NOT EXISTS calls_no_delete BEFORE DELETE ON calls
  BEGIN SELECT RAISE(ABORT, 'audit log is append-only'); END;
`

func Open(path string) (*Log, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	// Added with users. Old rows keep "" and are shown as the owner's.
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('calls') WHERE name = 'user_id'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		if _, err := db.Exec(`ALTER TABLE calls ADD COLUMN user_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return nil, err
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS calls_user ON calls(user_id, id)`); err != nil {
		return nil, err
	}
	return &Log{db: db}, nil
}

func (l *Log) Close() error { return l.db.Close() }

func (l *Log) Record(e Entry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	_, err := l.db.Exec(`INSERT INTO calls
	  (ts, user_id, client_id, client_name, profile, tool, args, decision, reason, result_count, result_bytes, redactions, duration_ms)
	  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.Time.UTC().Format(time.RFC3339Nano), e.UserID, e.ClientID, e.ClientName, e.Profile, e.Tool, e.Args,
		e.Decision, e.Reason, e.ResultN, e.ResultB, e.Redactions, e.DurationMS)
	return err
}

// Filter narrows Recent and Clients. Users lists the user IDs to include
// (nil means everyone); pass "" alongside the owner's ID to include calls
// from before users existed.
type Filter struct {
	Users    []string
	ClientID string
}

func (f Filter) where() (string, []any) {
	var conds []string
	var args []any
	if f.Users != nil {
		if len(f.Users) == 0 {
			return " WHERE 0", nil
		}
		conds = append(conds, "user_id IN (?"+strings.Repeat(",?", len(f.Users)-1)+")")
		for _, u := range f.Users {
			args = append(args, u)
		}
	}
	if f.ClientID != "" {
		conds = append(conds, "client_id = ?")
		args = append(args, f.ClientID)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// Recent returns the newest entries first.
func (l *Log) Recent(f Filter, limit int) ([]Entry, error) {
	q := `SELECT id, ts, user_id, client_id, client_name, profile, tool, args, decision, reason,
	  result_count, result_bytes, redactions, duration_ms FROM calls`
	where, args := f.where()
	q += where
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := l.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.UserID, &e.ClientID, &e.ClientName, &e.Profile, &e.Tool, &e.Args,
			&e.Decision, &e.Reason, &e.ResultN, &e.ResultB, &e.Redactions, &e.DurationMS); err != nil {
			return nil, err
		}
		e.Time, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

type ClientSummary struct {
	ClientID   string
	ClientName string
	Calls      int
	Last       string
}

func (l *Log) Clients(f Filter) ([]ClientSummary, error) {
	where, args := f.where()
	rows, err := l.db.Query(`SELECT client_id, MAX(client_name), COUNT(*), MAX(ts) FROM calls`+where+` GROUP BY client_id ORDER BY MAX(ts) DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClientSummary
	for rows.Next() {
		var c ClientSummary
		if err := rows.Scan(&c.ClientID, &c.ClientName, &c.Calls, &c.Last); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func JSON(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
