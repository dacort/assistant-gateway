// Package connections stores the gateway's upstream accounts: which Google
// (and later other) accounts are connected, and their sealed credentials.
// Credentials are encrypted with the connection ID as associated data, so a
// secret can't be moved to another row and still decrypt.
package connections

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/secrets"
	"github.com/dacort/assistant-gateway/internal/sqlitedb"
)

var ErrNotFound = errors.New("connection not found")

type Connection struct {
	ID       string
	UserID   string // the gateway user it belongs to ("" = owner, before users existed)
	Provider string // "google"
	Account  string // the upstream identity, e.g. an email address
	Name     string // display name from the upstream, if it gave one
	Scopes   string // space separated, as granted
	// Requested is what the user asked the upstream for (provider-specific;
	// Google stores service names). Empty for connections made before users
	// could choose. Comparing it with Scopes shows a partial grant.
	Requested string
	Default   bool // used when a tool call names no account
	// NeedsReconnect is set when the upstream refused the stored credential
	// (Google's invalid_grant); connecting the account again clears it.
	NeedsReconnect bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// New is set by Save when it created the row; it isn't stored.
	New bool
}

type Store struct {
	db   *sql.DB
	keys *secrets.Keyring
}

const schema = `
CREATE TABLE IF NOT EXISTS connections (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL,
  account TEXT NOT NULL COLLATE NOCASE,
  name TEXT NOT NULL DEFAULT '',
  scopes TEXT NOT NULL,
  requested TEXT NOT NULL DEFAULT '',
  is_default INTEGER NOT NULL DEFAULT 0,
  needs_reconnect INTEGER NOT NULL DEFAULT 0,
  secret BLOB NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(user_id, provider, account)
);
`

// migrate rebuilds a single-user table (unique per provider and account)
// into the per-user one; existing rows become the owner's.
func migrate(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('connections') WHERE name = 'user_id'`).Scan(&n); err != nil {
		return err
	}
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'connections'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 1 {
		// Before any rebuild, so the copy below can always carry names over.
		if err := sqlitedb.AddColumns(db, sqlitedb.Col("connections", "name", "TEXT NOT NULL DEFAULT ''"),
			sqlitedb.Col("connections", "needs_reconnect", "INTEGER NOT NULL DEFAULT 0"),
			sqlitedb.Col("connections", "requested", "TEXT NOT NULL DEFAULT ''")); err != nil {
			return err
		}
	}
	if exists == 1 && n == 0 {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, q := range []string{
			`ALTER TABLE connections RENAME TO connections_v1`,
			schema,
			`INSERT INTO connections (id, provider, account, name, scopes, is_default, secret, created_at, updated_at)
			   SELECT id, provider, account, name, scopes, is_default, secret, created_at, updated_at FROM connections_v1`,
			`DROP TABLE connections_v1`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	_, err := db.Exec(schema)
	return err
}

func Open(path string, keys *secrets.Keyring) (*Store, error) {
	db, err := sqlitedb.Open(path, "")
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, keys: keys}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "conn_" + hex.EncodeToString(b)
}

// Save connects an account for a user, or replaces the credential of one
// they already connected. A user's first account for a provider becomes
// their default.
func (s *Store) Save(userID, provider, account, scopes string, secret []byte) (*Connection, error) {
	account = strings.TrimSpace(account)
	if provider == "" || account == "" {
		return nil, errors.New("connections: provider and account are required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var id string
	created := false
	err = tx.QueryRow(`SELECT id FROM connections WHERE user_id = ? AND provider = ? AND account = ?`, userID, provider, account).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id, created = newID(), true
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM connections WHERE user_id = ? AND provider = ?`, userID, provider).Scan(&n); err != nil {
			return nil, err
		}
		sealed, err := s.keys.Seal(secret, []byte(id))
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT INTO connections (id, user_id, provider, account, scopes, is_default, secret, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, userID, provider, account, scopes, n == 0, sealed, now(), now()); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		sealed, err := s.keys.Seal(secret, []byte(id))
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE connections SET scopes = ?, secret = ?, needs_reconnect = 0, updated_at = ? WHERE id = ?`,
			scopes, sealed, now(), id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	c, err := s.Get(id)
	if c != nil {
		c.New = created
	}
	return c, err
}

// UpdateSecret re-seals a credential, e.g. after the upstream rotated it.
func (s *Store) UpdateSecret(id string, secret []byte) error {
	sealed, err := s.keys.Seal(secret, []byte(id))
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE connections SET secret = ?, updated_at = ? WHERE id = ?`, sealed, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Secret(id string) ([]byte, error) {
	var sealed []byte
	if err := s.db.QueryRow(`SELECT secret FROM connections WHERE id = ?`, id).Scan(&sealed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.keys.Open(sealed, []byte(id))
}

const cols = `id, user_id, provider, account, name, scopes, requested, is_default, needs_reconnect, created_at, updated_at`

func scan(row interface{ Scan(...any) error }) (*Connection, error) {
	var c Connection
	var created, updated string
	if err := row.Scan(&c.ID, &c.UserID, &c.Provider, &c.Account, &c.Name, &c.Scopes, &c.Requested, &c.Default, &c.NeedsReconnect, &created, &updated); err != nil {
		return nil, err
	}
	c.CreatedAt, _ = time.Parse(time.RFC3339, created)
	c.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	return &c, nil
}

func (s *Store) Get(id string) (*Connection, error) {
	c, err := scan(s.db.QueryRow(`SELECT `+cols+` FROM connections WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// List returns a user's connections for a provider, default first, then oldest first.
func (s *Store) List(userID, provider string) ([]Connection, error) {
	rows, err := s.db.Query(`SELECT `+cols+` FROM connections WHERE user_id = ? AND provider = ? ORDER BY is_default DESC, created_at, account`, userID, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// ListProvider returns every user's connections for a provider, for
// maintenance commands run by the operator.
func (s *Store) ListProvider(provider string) ([]Connection, error) {
	rows, err := s.db.Query(`SELECT `+cols+` FROM connections WHERE provider = ? ORDER BY user_id, created_at, account`, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *Store) SetDefault(id string) error {
	c, err := s.Get(id)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE connections SET is_default = (id = ?) WHERE user_id = ? AND provider = ?`, id, c.UserID, c.Provider)
	return err
}

// Adopt gives rows from before users existed to the owner.
func (s *Store) Adopt(ownerID string) error {
	_, err := s.db.Exec(`UPDATE connections SET user_id = ? WHERE user_id = ''`, ownerID)
	return err
}

// DeleteUser removes every connection a user made.
func (s *Store) DeleteUser(userID string) error {
	_, err := s.db.Exec(`DELETE FROM connections WHERE user_id = ?`, userID)
	return err
}

// SetRequested records what the user asked the upstream for.
func (s *Store) SetRequested(id, requested string) error {
	res, err := s.db.Exec(`UPDATE connections SET requested = ?, updated_at = ? WHERE id = ?`, requested, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkNeedsReconnect records that the upstream no longer accepts the
// connection's credential. Save clears it.
func (s *Store) MarkNeedsReconnect(id string) error {
	res, err := s.db.Exec(`UPDATE connections SET needs_reconnect = 1, updated_at = ? WHERE id = ?`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete removes a connection; if it was the default, the oldest remaining
// connection for that provider takes over.
func (s *Store) Delete(id string) error {
	c, err := s.Get(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM connections WHERE id = ?`, id); err != nil {
		return err
	}
	if c.Default {
		if _, err := tx.Exec(`UPDATE connections SET is_default = 1 WHERE id =
			(SELECT id FROM connections WHERE user_id = ? AND provider = ? ORDER BY created_at, account LIMIT 1)`, c.UserID, c.Provider); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Rotate re-seals every secret that was sealed with a previous key. It
// returns how many it re-sealed; after it succeeds the previous key can go.
func (s *Store) Rotate() (int, error) {
	rows, err := s.db.Query(`SELECT id, secret FROM connections`)
	if err != nil {
		return 0, err
	}
	type pending struct {
		id     string
		sealed []byte
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.sealed); err != nil {
			rows.Close()
			return 0, err
		}
		if s.keys.NeedsRotation(p.sealed) {
			todo = append(todo, p)
		}
	}
	rows.Close()
	for _, p := range todo {
		plain, err := s.keys.Open(p.sealed, []byte(p.id))
		if err != nil {
			return 0, fmt.Errorf("connection %s: %w", p.id, err)
		}
		if err := s.UpdateSecret(p.id, plain); err != nil {
			return 0, err
		}
	}
	return len(todo), nil
}

// SetName records the account's display name. Save leaves it alone, so a
// reconnect that can't learn the name keeps the one already stored.
func (s *Store) SetName(id, name string) error {
	res, err := s.db.Exec(`UPDATE connections SET name = ?, updated_at = ? WHERE id = ?`, name, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
