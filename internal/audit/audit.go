// Package audit is an append-only SQLite log of every MCP tool call.
package audit

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/sqlitedb"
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
	// user_id was added with users. Old rows keep "" and are shown as the owner's.
	db, err := sqlitedb.Open(path, schema, sqlitedb.Col("calls", "user_id", "TEXT NOT NULL DEFAULT ''"))
	if err != nil {
		return nil, err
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
	// Search matches tool or arguments (case-insensitive substring).
	Search string
	// Result is one of the Result* groups below; "" means all.
	Result string
	// Since keeps calls at or after this time; zero means all time.
	Since time.Time
}

// Result groups for Filter.Result, as shown on the Activity page.
const (
	ResultAllowed = "allowed" // allowed, nothing changed
	ResultChanged = "changed" // allowed, but some content masked or removed
	ResultHeld    = "held"    // withheld or waiting for approval
	ResultDenied  = "denied"  // denied or failed
)

var resultSQL = map[string]string{
	ResultAllowed: "decision = 'allow' AND redactions = ''",
	ResultChanged: "decision = 'allow' AND redactions != ''",
	ResultHeld:    "decision IN ('withheld','approval_required')",
	ResultDenied:  "decision IN ('deny','error')",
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
	if f.Search != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(f.Search) + "%"
		conds = append(conds, `(tool LIKE ? ESCAPE '\' OR args LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	if c, ok := resultSQL[f.Result]; ok {
		conds = append(conds, "("+c+")")
	}
	if !f.Since.IsZero() {
		// ts is RFC3339Nano in UTC, so string order is time order.
		conds = append(conds, "ts >= ?")
		args = append(args, f.Since.UTC().Format(time.RFC3339Nano))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// Recent returns the newest entries first.
func (l *Log) Recent(f Filter, limit int) ([]Entry, error) {
	return l.Page(f, limit, 0)
}

// Page returns up to limit entries, newest first, skipping offset.
func (l *Log) Page(f Filter, limit, offset int) ([]Entry, error) {
	q := `SELECT id, ts, user_id, client_id, client_name, profile, tool, args, decision, reason,
	  result_count, result_bytes, redactions, duration_ms FROM calls`
	where, args := f.where()
	q += where
	q += ` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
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

// Count returns how many entries match f.
func (l *Log) Count(f Filter) (int, error) {
	where, args := f.where()
	var n int
	err := l.db.QueryRow(`SELECT COUNT(*) FROM calls`+where, args...).Scan(&n)
	return n, err
}

// Bucket counts calls in one time slot by result group.
type Bucket struct {
	Start                          time.Time
	Allowed, Changed, Held, Denied int
}

// Histogram counts matching calls per slot of width step, from since to
// until. Slots are aligned to step in UTC; empty slots are included.
func (l *Log) Histogram(f Filter, since, until time.Time, step time.Duration) ([]Bucket, error) {
	since = since.UTC().Truncate(step)
	f.Since = since
	where, args := f.where()
	rows, err := l.db.Query(`SELECT ts, decision, redactions FROM calls`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	n := int(until.Sub(since)/step) + 1
	out := make([]Bucket, n)
	for i := range out {
		out[i].Start = since.Add(time.Duration(i) * step)
	}
	for rows.Next() {
		var ts, decision, red string
		if err := rows.Scan(&ts, &decision, &red); err != nil {
			return nil, err
		}
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			continue
		}
		i := int(t.Sub(since) / step)
		if i < 0 || i >= n {
			continue
		}
		switch ResultOf(decision, red) {
		case ResultAllowed:
			out[i].Allowed++
		case ResultChanged:
			out[i].Changed++
		case ResultHeld:
			out[i].Held++
		default:
			out[i].Denied++
		}
	}
	return out, rows.Err()
}

// ResultOf puts a call in one of the Result groups.
func ResultOf(decision, redactions string) string {
	switch decision {
	case "allow", "approved":
		if redactions != "" {
			return ResultChanged
		}
		return ResultAllowed
	case "withheld", "approval_required", "pending":
		return ResultHeld
	}
	return ResultDenied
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
