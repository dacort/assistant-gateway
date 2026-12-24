// Package mac connects users' own Macs to the gateway. A helper app on the
// Mac dials out and holds one streaming request open; tool calls go down
// that stream and results come back as separate requests, so the Mac never
// accepts a connection. See docs/mac-protocol.md.
package mac

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dacort/assistant-gateway/internal/sqlitedb"
)

// CodeTTL is how long a pairing code works.
const CodeTTL = 10 * time.Minute

var (
	ErrBadCode = errors.New("that pairing code is wrong, used or expired; create a new one on the gateway")
	ErrBadKey  = errors.New("this Mac isn't paired with the gateway")
)

// Mac is one paired computer.
type Mac struct {
	ID       string
	UserID   string
	Name     string
	Paired   time.Time
	LastSeen time.Time // zero if it never connected
}

// Store keeps paired Macs and unused pairing codes. Keys and codes are
// stored as hashes. Codes are on disk because an idle gateway may be
// stopped between showing a code and the Mac using it.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS macs (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  name TEXT NOT NULL,
  key_hash TEXT NOT NULL UNIQUE,
  paired_at INTEGER NOT NULL,
  last_seen INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS codes (
  hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS recorded_events (
  mac_id TEXT NOT NULL,
  id TEXT NOT NULL,
  at INTEGER NOT NULL,
  PRIMARY KEY (mac_id, id)
);
CREATE TABLE IF NOT EXISTS allowed_sites (
  user_id TEXT NOT NULL,
  host TEXT NOT NULL,
  added_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, host)
);
`

func OpenStore(path string) (*Store, error) {
	db, err := sqlitedb.Open(path, schema)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func hash(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

// No 0/O, 1/I/L or U, so a code survives being read aloud and typed.
// 32 symbols would be tidier, but 30 over 10 places is still 49 bits.
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTVWXYZ"

func newCode() string {
	var b strings.Builder
	for b.Len() < 10 {
		var r [1]byte
		_, _ = rand.Read(r[:])
		// Reject the tail so every symbol is equally likely.
		if n := len(codeAlphabet); int(r[0]) < 256/n*n {
			b.WriteByte(codeAlphabet[int(r[0])%n])
		}
	}
	return b.String()
}

// normalize drops dashes and spaces and ignores case.
func normalize(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToUpper(r)
	}, code)
}

// NewCode returns a one-time pairing code for the user, replacing any
// earlier one.
func (s *Store) NewCode(userID string) (string, error) {
	if userID == "" {
		return "", errors.New("a pairing code needs a user")
	}
	code := newCode()
	if _, err := s.db.Exec(`DELETE FROM codes WHERE user_id = ? OR expires_at <= ?`, userID, s.now().Unix()); err != nil {
		return "", err
	}
	if _, err := s.db.Exec(`INSERT INTO codes (hash, user_id, expires_at) VALUES (?, ?, ?)`,
		hash(code), userID, s.now().Add(CodeTTL).Unix()); err != nil {
		return "", err
	}
	return code[:5] + "-" + code[5:], nil
}

// Pair spends a code and returns the new Mac with its key, which is not
// stored and can't be shown again.
func (s *Store) Pair(code, name string) (Mac, string, error) {
	var userID string
	err := s.db.QueryRow(`DELETE FROM codes WHERE hash = ? AND expires_at > ? RETURNING user_id`,
		hash(normalize(code)), s.now().Unix()).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return Mac{}, "", ErrBadCode
	}
	if err != nil {
		return Mac{}, "", err
	}
	name = cleanName(name)
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	key := "agm_" + base64.RawURLEncoding.EncodeToString(b)
	m := Mac{ID: "mac_" + hex.EncodeToString(randomBytes(8)), UserID: userID, Name: name, Paired: s.now()}
	_, err = s.db.Exec(`INSERT INTO macs (id, user_id, name, key_hash, paired_at) VALUES (?, ?, ?, ?, ?)`,
		m.ID, m.UserID, m.Name, hash(key), m.Paired.Unix())
	return m, key, err
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func cleanName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	if name == "" {
		return "Mac"
	}
	return name
}

const cols = `id, user_id, name, paired_at, last_seen`

func scan(row interface{ Scan(...any) error }) (Mac, error) {
	var m Mac
	var paired, seen int64
	if err := row.Scan(&m.ID, &m.UserID, &m.Name, &paired, &seen); err != nil {
		return Mac{}, err
	}
	m.Paired = time.Unix(paired, 0)
	if seen > 0 {
		m.LastSeen = time.Unix(seen, 0)
	}
	return m, nil
}

// ByKey finds the Mac a key belongs to.
func (s *Store) ByKey(key string) (Mac, error) {
	m, err := scan(s.db.QueryRow(`SELECT `+cols+` FROM macs WHERE key_hash = ?`, hash(key)))
	if errors.Is(err, sql.ErrNoRows) {
		return Mac{}, ErrBadKey
	}
	return m, err
}

func (s *Store) List(userID string) ([]Mac, error) {
	rows, err := s.db.Query(`SELECT `+cols+` FROM macs WHERE user_id = ? ORDER BY paired_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mac
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) seen(id string) error {
	_, err := s.db.Exec(`UPDATE macs SET last_seen = ? WHERE id = ?`, s.now().Unix(), id)
	return err
}

// recorded reports whether the Mac's event is in the activity log already.
func (s *Store) recorded(macID, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM recorded_events WHERE mac_id = ? AND id = ?`, macID, id).Scan(&n)
	return n > 0, err
}

func (s *Store) markRecorded(macID, id string) error {
	if id == "" {
		return nil
	}
	// The app keeps an unsent event for a while, but not for a month.
	if _, err := s.db.Exec(`DELETE FROM recorded_events WHERE at < ?`, s.now().Add(-30*24*time.Hour).Unix()); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO recorded_events (mac_id, id, at) VALUES (?, ?, ?)`, macID, id, s.now().Unix())
	return err
}

func (s *Store) remove(userID, id string) error {
	res, err := s.db.Exec(`DELETE FROM macs WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("that Mac isn't yours")
	}
	return nil
}

func (s *Store) removeUser(userID string) error {
	if _, err := s.db.Exec(`DELETE FROM codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM allowed_sites WHERE user_id = ?`, userID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM macs WHERE user_id = ?`, userID)
	return err
}

// AllowSite lets the user's assistants use a site in the browser without
// asking again. It covers the site's subdomains.
func (s *Store) AllowSite(userID, host string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO allowed_sites (user_id, host, added_at) VALUES (?, ?, ?)`,
		userID, strings.TrimPrefix(host, "www."), s.now().Unix())
	return err
}

func (s *Store) ForgetSite(userID, host string) error {
	_, err := s.db.Exec(`DELETE FROM allowed_sites WHERE user_id = ? AND host = ?`, userID, host)
	return err
}

func (s *Store) Sites(userID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT host FROM allowed_sites WHERE user_id = ? ORDER BY host`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) SiteAllowed(userID, host string) (bool, error) {
	sites, err := s.Sites(userID)
	return slices.ContainsFunc(sites, func(h string) bool { return host == h || strings.HasSuffix(host, "."+h) }), err
}
