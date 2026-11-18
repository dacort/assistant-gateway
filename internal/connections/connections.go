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
	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("connection not found")

type Connection struct {
	ID        string
	Provider  string // "google"
	Account   string // the upstream identity, e.g. an email address
	Name      string // display name from the upstream, if it gave one
	Scopes    string // space separated, as granted
	Default   bool   // used when a tool call names no account
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Store struct {
	db   *sql.DB
	keys *secrets.Keyring
}

const schema = `
CREATE TABLE IF NOT EXISTS connections (
  id TEXT PRIMARY KEY,
  provider TEXT NOT NULL,
  account TEXT NOT NULL COLLATE NOCASE,
  name TEXT NOT NULL DEFAULT '',
  scopes TEXT NOT NULL,
  is_default INTEGER NOT NULL DEFAULT 0,
  secret BLOB NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE(provider, account)
);
`

func Open(path string, keys *secrets.Keyring) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := addColumn(db, "name", `ALTER TABLE connections ADD COLUMN name TEXT NOT NULL DEFAULT ''`); err != nil {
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

// Save connects an account, or replaces the credential of an account that is
// already connected. The first account for a provider becomes its default.
func (s *Store) Save(provider, account, scopes string, secret []byte) (*Connection, error) {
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
	err = tx.QueryRow(`SELECT id FROM connections WHERE provider = ? AND account = ?`, provider, account).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id = newID()
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM connections WHERE provider = ?`, provider).Scan(&n); err != nil {
			return nil, err
		}
		sealed, err := s.keys.Seal(secret, []byte(id))
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT INTO connections (id, provider, account, scopes, is_default, secret, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, provider, account, scopes, n == 0, sealed, now(), now()); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		sealed, err := s.keys.Seal(secret, []byte(id))
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE connections SET scopes = ?, secret = ?, updated_at = ? WHERE id = ?`,
			scopes, sealed, now(), id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Get(id)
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

const cols = `id, provider, account, name, scopes, is_default, created_at, updated_at`

func scan(row interface{ Scan(...any) error }) (*Connection, error) {
	var c Connection
	var created, updated string
	if err := row.Scan(&c.ID, &c.Provider, &c.Account, &c.Name, &c.Scopes, &c.Default, &created, &updated); err != nil {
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

// List returns a provider's connections, default first, then oldest first.
func (s *Store) List(provider string) ([]Connection, error) {
	rows, err := s.db.Query(`SELECT `+cols+` FROM connections WHERE provider = ? ORDER BY is_default DESC, created_at, account`, provider)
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
	_, err = s.db.Exec(`UPDATE connections SET is_default = (id = ?) WHERE provider = ?`, id, c.Provider)
	return err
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
			(SELECT id FROM connections WHERE provider = ? ORDER BY created_at, account LIMIT 1)`, c.Provider); err != nil {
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

// addColumn migrates databases created before the column existed.
func addColumn(db *sql.DB, column, ddl string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info('connections')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(ddl)
	return err
}
