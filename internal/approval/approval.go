// Package approval tracks owner approvals for items the gateway withheld.
// A client that reads a withheld item gets a request; the owner approves or
// denies it on an admin page; while the approval lasts, that client can read
// that one item with the approvable rules lifted.
//
// Requests are kept in SQLite (approvals.db in the data directory), so a
// pending request or a grant survives a deploy or Fly stopping the idle
// machine. Expired rows are deleted every SweepEvery, and the file uses
// secure_delete, so withheld items' subjects and senders don't linger on disk.
package approval

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/sqlitedb"
)

type Status string

const (
	Pending  Status = "pending"
	Approved Status = "approved"
	Denied   Status = "denied"
)

const (
	// PendingTTL is how long the owner has to decide.
	PendingTTL = 10 * time.Minute
	// GrantTTL is how long an approval releases the item, long enough to
	// page through a long message. A read doesn't use the grant up: paging
	// and client retries are separate calls for the same item.
	GrantTTL = 10 * time.Minute
	// SweepEvery is how often expired rows are deleted.
	SweepEvery = time.Minute
)

type Request struct {
	ID string
	// UserID owns the assistant and the data; only they decide.
	UserID     string
	ClientID   string
	ClientName string
	Tool       string
	// Item identifies what was withheld (account and ID), so a retry is
	// matched however the client phrases its arguments.
	Item    string
	Rule    string
	Lift    map[string]bool
	Summary map[string]string
	// Message tells the client what is being asked, when it isn't about a
	// withheld item. Site is the website it is about, and Remember says the
	// user may allow that site from now on.
	Message  string
	Site     string
	Remember bool
	Status   Status
	Created  time.Time
	Expires  time.Time
	// Uses counts reads released under this approval.
	Uses int
}

const schema = `
CREATE TABLE IF NOT EXISTS approvals (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  client_id TEXT NOT NULL,
  client_name TEXT NOT NULL,
  tool TEXT NOT NULL,
  item TEXT NOT NULL,
  rule TEXT NOT NULL,
  lift TEXT NOT NULL,
  summary TEXT NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  site TEXT NOT NULL DEFAULT '',
  remember INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL CHECK (status IN ('pending','approved','denied')),
  created_at INTEGER NOT NULL,
  decided_at INTEGER,
  expires_at INTEGER NOT NULL,
  uses INTEGER NOT NULL DEFAULT 0,
  last_used_at INTEGER
);
-- One open question per client and item, so retries reuse it.
CREATE UNIQUE INDEX IF NOT EXISTS approvals_one_pending ON approvals(client_id, item) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS approvals_lookup ON approvals(client_id, item, created_at);
CREATE INDEX IF NOT EXISTS approvals_pending ON approvals(status, user_id, created_at);
CREATE INDEX IF NOT EXISTS approvals_expiry ON approvals(expires_at);
`

type Store struct {
	db  *sql.DB
	now func() time.Time

	// Decision hooks belong to live MCP sessions, which don't survive a
	// restart either, so they stay in memory. After a restart the client's
	// retry finds the decision in the database.
	mu    sync.Mutex
	hooks map[string][]func(Status)

	stop     chan struct{}
	stopped  chan struct{}
	stopOnce sync.Once
}

// Open opens (or creates) the approvals database at path, drops rows that
// expired while the gateway was down, and keeps deleting expired rows every
// SweepEvery until Close.
func Open(path string) (*Store, error) { return open(path, time.Now, SweepEvery) }

func open(path string, now func() time.Time, every time.Duration) (*Store, error) {
	// secure_delete overwrites deleted rows, so an expired request's subject
	// isn't left readable in free pages.
	db, err := sqlitedb.Open(path+"?_pragma=secure_delete(on)", schema)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, now: now, hooks: map[string][]func(Status){},
		stop: make(chan struct{}), stopped: make(chan struct{})}
	if err := s.sweep(); err != nil {
		db.Close()
		return nil, err
	}
	go s.sweepLoop(every)
	return s, nil
}

func (s *Store) sweepLoop(every time.Duration) {
	defer close(s.stopped)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			_ = s.sweep() // the next tick retries; reads filter by expiry anyway
		}
	}
}

// NewStore returns a store in an in-memory database, for tests.
func NewStore() *Store {
	s, err := Open(":memory:")
	if err != nil {
		panic("approval: in-memory store: " + err.Error())
	}
	return s
}

func (s *Store) Close() error {
	s.stopOnce.Do(func() { close(s.stop); <-s.stopped })
	return s.db.Close()
}

var ErrNotFound = errors.New("approval request not found or expired")

const cols = `id, user_id, client_id, client_name, tool, item, rule, lift, summary, message, site, remember, status, created_at, expires_at, uses`

func ms(t time.Time) int64 { return t.UnixMilli() }

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Request, error) {
	var r Request
	var lift, summary, status string
	var created, expires int64
	if err := row.Scan(&r.ID, &r.UserID, &r.ClientID, &r.ClientName, &r.Tool, &r.Item, &r.Rule,
		&lift, &summary, &r.Message, &r.Site, &r.Remember, &status, &created, &expires, &r.Uses); err != nil {
		return Request{}, err
	}
	if err := json.Unmarshal([]byte(lift), &r.Lift); err != nil {
		return Request{}, err
	}
	if err := json.Unmarshal([]byte(summary), &r.Summary); err != nil {
		return Request{}, err
	}
	r.Status = Status(status)
	r.Created = time.UnixMilli(created).UTC()
	r.Expires = time.UnixMilli(expires).UTC()
	return r, nil
}

// Current returns the live request for this client and item, if any.
func (s *Store) Current(clientID, item string) (Request, bool, error) {
	r, err := scan(s.db.QueryRow(`SELECT `+cols+` FROM approvals
	  WHERE client_id = ? AND item = ? AND expires_at > ?
	  ORDER BY created_at DESC, rowid DESC LIMIT 1`, clientID, item, ms(s.now())))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, false, nil
	}
	if err != nil {
		return Request{}, false, err
	}
	return r, true, nil
}

// Open creates a pending request, or returns the live one for the same
// client and item so retries don't pile up requests. created reports which;
// callers prompt the owner only for a new request, because a client may
// retry before the owner has decided.
func (s *Store) Open(r Request) (out Request, created bool, err error) {
	// Expired rows go first, so an old pending row can't block a new one.
	if err := s.sweep(); err != nil {
		return Request{}, false, err
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	r.ID = base64.RawURLEncoding.EncodeToString(b)
	r.Status = Pending
	r.Created = s.now().UTC().Truncate(time.Millisecond)
	r.Expires = r.Created.Add(PendingTTL)
	r.Uses = 0
	lift, _ := json.Marshal(nonNil(r.Lift))
	summary, _ := json.Marshal(nonNil(r.Summary))
	res, err := s.db.Exec(`INSERT INTO approvals
	  (id, user_id, client_id, client_name, tool, item, rule, lift, summary, message, site, remember, status, created_at, expires_at)
	  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
		r.ID, r.UserID, r.ClientID, r.ClientName, r.Tool, r.Item, r.Rule, string(lift), string(summary),
		r.Message, r.Site, r.Remember, string(Pending), ms(r.Created), ms(r.Expires))
	if err != nil {
		return Request{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return r, true, nil
	}
	// A request for this client and item is already waiting.
	out, err = scan(s.db.QueryRow(`SELECT `+cols+` FROM approvals
	  WHERE client_id = ? AND item = ? AND status = 'pending'`, r.ClientID, r.Item))
	if errors.Is(err, sql.ErrNoRows) {
		// It was decided between the insert and this read.
		if cur, ok, err := s.Current(r.ClientID, r.Item); err != nil || ok {
			return cur, false, err
		}
		return Request{}, false, ErrNotFound
	}
	return out, false, err
}

func nonNil[V any](m map[string]V) map[string]V {
	if m == nil {
		return map[string]V{}
	}
	return m
}

// OnDecide registers f to run once the owner decides, e.g. to tell an MCP
// client its URL elicitation is complete.
func (s *Store) OnDecide(id string, f func(Status)) {
	// Held across the check and the append, and in Decide across the update
	// and taking the hooks, so a decision can't slip in between.
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, err := s.Get(id); err != nil || r.Status != Pending {
		return
	}
	s.hooks[id] = append(s.hooks[id], f)
}

func (s *Store) Get(id string) (Request, error) {
	r, err := scan(s.db.QueryRow(`SELECT `+cols+` FROM approvals WHERE id = ? AND expires_at > ?`, id, ms(s.now())))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	return r, err
}

// Decide records the owner's answer. Only pending requests can be decided.
func (s *Store) Decide(id string, approve bool) (Request, error) {
	r, err := s.Get(id)
	if err != nil {
		return Request{}, err
	}
	if r.Status != Pending {
		return r, errors.New("already " + string(r.Status))
	}
	st := Denied
	if approve {
		st = Approved
	}
	now := s.now()
	// A denial also stands for GrantTTL so a looping client can't
	// immediately reopen the question.
	s.mu.Lock()
	res, err := s.db.Exec(`UPDATE approvals SET status = ?, decided_at = ?, expires_at = ?
	  WHERE id = ? AND status = 'pending' AND expires_at > ?`, string(st), ms(now), ms(now.Add(GrantTTL)), id, ms(now))
	var n int64
	if err == nil {
		n, _ = res.RowsAffected()
	}
	var hooks []func(Status)
	if n == 1 {
		hooks = s.hooks[id]
		delete(s.hooks, id)
	}
	s.mu.Unlock()
	if err != nil {
		return Request{}, err
	}
	if n != 1 {
		// Decided or expired between the read and the write.
		if r, err := s.Get(id); err == nil {
			return r, errors.New("already " + string(r.Status))
		}
		return Request{}, ErrNotFound
	}
	out, err := s.Get(id)
	if err != nil {
		return Request{}, err
	}
	for _, f := range hooks {
		f(out.Status)
	}
	return out, nil
}

// Use counts one read released under an approval.
func (s *Store) Use(id string) error {
	_, err := s.db.Exec(`UPDATE approvals SET uses = uses + 1, last_used_at = ? WHERE id = ?`, ms(s.now()), id)
	return err
}

// DeleteUser removes a removed user's requests and grants.
func (s *Store) DeleteUser(userID string) error {
	_, err := s.db.Exec(`DELETE FROM approvals WHERE user_id = ?`, userID)
	return err
}

// Pending lists requests awaiting a decision, oldest first, for the given
// users, or for everyone when none are given.
func (s *Store) Pending(userIDs ...string) ([]Request, error) {
	q := `SELECT ` + cols + ` FROM approvals WHERE status = 'pending' AND expires_at > ?`
	args := []any{ms(s.now())}
	if len(userIDs) > 0 {
		q += ` AND user_id IN (?` + strings.Repeat(",?", len(userIDs)-1) + `)`
		for _, u := range userIDs {
			args = append(args, u)
		}
	}
	rows, err := s.db.Query(q+` ORDER BY created_at, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// sweep deletes expired requests and grants, and forgets their hooks.
func (s *Store) sweep() error {
	res, err := s.db.Exec(`DELETE FROM approvals WHERE expires_at <= ?`, ms(s.now()))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		// secure_delete scrubs the main file, but the WAL still holds the
		// frames that wrote the row. Checkpoint and empty it.
		if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.hooks {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM approvals WHERE id = ?`, id).Scan(&n); err == nil && n == 0 {
			delete(s.hooks, id)
		}
	}
	return nil
}
