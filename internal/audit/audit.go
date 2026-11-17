// Package audit is an append-only SQLite log of every MCP tool call.
package audit

import (
	"database/sql"
	"encoding/json"
	"time"

	_ "modernc.org/sqlite"
)

type Entry struct {
	ID         int64
	Time       time.Time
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
	return &Log{db: db}, nil
}

func (l *Log) Close() error { return l.db.Close() }

func (l *Log) Record(e Entry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	_, err := l.db.Exec(`INSERT INTO calls
	  (ts, client_id, client_name, profile, tool, args, decision, reason, result_count, result_bytes, redactions, duration_ms)
	  VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.Time.UTC().Format(time.RFC3339Nano), e.ClientID, e.ClientName, e.Profile, e.Tool, e.Args,
		e.Decision, e.Reason, e.ResultN, e.ResultB, e.Redactions, e.DurationMS)
	return err
}

// Recent returns the newest entries first, optionally for one client ID.
func (l *Log) Recent(clientID string, limit int) ([]Entry, error) {
	q := `SELECT id, ts, client_id, client_name, profile, tool, args, decision, reason,
	  result_count, result_bytes, redactions, duration_ms FROM calls`
	var args []any
	if clientID != "" {
		q += ` WHERE client_id = ?`
		args = append(args, clientID)
	}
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
		if err := rows.Scan(&e.ID, &ts, &e.ClientID, &e.ClientName, &e.Profile, &e.Tool, &e.Args,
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

func (l *Log) Clients() ([]ClientSummary, error) {
	rows, err := l.db.Query(`SELECT client_id, MAX(client_name), COUNT(*), MAX(ts) FROM calls GROUP BY client_id ORDER BY MAX(ts) DESC`)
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
