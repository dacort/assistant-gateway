package connections

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/dacort/assistant-gateway/internal/secrets"
)

func open(t *testing.T, dir string, keys ...string) *Store {
	t.Helper()
	kr, err := secrets.NewKeyring(keys[0], keys[1:]...)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(dir, "c.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSaveListDefault(t *testing.T) {
	s := open(t, t.TempDir(), "k")
	a, err := s.Save("u1", "google", "me@example.com", "mail", []byte("tok-a"))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Default {
		t.Fatal("first account should be the default")
	}
	b, _ := s.Save("u1", "google", "work@example.com", "mail", []byte("tok-b"))
	if b.Default {
		t.Fatal("second account should not be the default")
	}
	// Reconnecting the same account (any case) replaces its secret, not the row.
	again, err := s.Save("u1", "google", "ME@example.com", "mail cal", []byte("tok-a2"))
	if err != nil || again.ID != a.ID {
		t.Fatalf("reconnect made a new row: %v %v", again, err)
	}
	if sec, _ := s.Secret(a.ID); string(sec) != "tok-a2" {
		t.Fatalf("secret = %q", sec)
	}

	if err := s.SetDefault(b.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List("u1", "google")
	if len(list) != 2 || list[0].ID != b.ID || !list[0].Default || list[1].Default {
		t.Fatalf("list after SetDefault = %+v", list)
	}

	if err := s.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List("u1", "google")
	if len(list) != 1 || !list[0].Default {
		t.Fatalf("default should move to the remaining account: %+v", list)
	}
}

func TestSecretBoundToRow(t *testing.T) {
	s := open(t, t.TempDir(), "k")
	a, _ := s.Save("u1", "google", "a@x", "", []byte("tok-a"))
	b, _ := s.Save("u1", "google", "b@x", "", []byte("tok-b"))
	// Copy a's ciphertext onto b's row: it must not decrypt there.
	if _, err := s.db.Exec(`UPDATE connections SET secret = (SELECT secret FROM connections WHERE id = ?) WHERE id = ?`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Secret(b.ID); err == nil {
		t.Fatal("secret moved between rows still decrypted")
	}
}

func TestRotate(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, "old")
	c, _ := s.Save("u1", "google", "a@x", "", []byte("tok"))
	s.Close()

	s = open(t, dir, "new", "old")
	n, err := s.Rotate()
	if err != nil || n != 1 {
		t.Fatalf("Rotate = %d, %v", n, err)
	}
	s.Close()

	s = open(t, dir, "new")
	if sec, err := s.Secret(c.ID); err != nil || string(sec) != "tok" {
		t.Fatalf("after rotation, new key alone: %q, %v", sec, err)
	}
}

func TestNameAndMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.db")
	// A database from before the name column existed.
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE connections (id TEXT PRIMARY KEY, provider TEXT NOT NULL,
		account TEXT NOT NULL COLLATE NOCASE, scopes TEXT NOT NULL, is_default INTEGER NOT NULL DEFAULT 0,
		secret BLOB NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(provider, account))`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s := open(t, dir, "k")
	c, err := s.Save("u1", "google", "me@x", "", []byte("tok"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetName(c.ID, "Me"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save("u1", "google", "me@x", "", []byte("tok2")); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(c.ID); got.Name != "Me" {
		t.Fatalf("reconnect should keep the name, got %q", got.Name)
	}
}

// Production after #6: names stored, no user_id yet. The per-user rebuild
// must carry the names over.
func TestMigrateKeepsNames(t *testing.T) {
	dir := t.TempDir()
	kr, _ := secrets.NewKeyring("k")
	path := filepath.Join(dir, "c.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := kr.Seal([]byte("tok"), []byte("conn_old"))
	if _, err := db.Exec(`CREATE TABLE connections (id TEXT PRIMARY KEY, provider TEXT NOT NULL, account TEXT NOT NULL COLLATE NOCASE,
		  name TEXT NOT NULL DEFAULT '', scopes TEXT NOT NULL, is_default INTEGER NOT NULL DEFAULT 0, secret BLOB NOT NULL,
		  created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(provider, account))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO connections VALUES ('conn_old', 'google', 'me@x', 'Me', '', 1, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, sealed); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path, kr)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if c, err := s.Get("conn_old"); err != nil || c.Name != "Me" {
		t.Fatalf("name lost in migration: %+v %v", c, err)
	}
}

func TestPerUser(t *testing.T) {
	s := open(t, t.TempDir(), "k")
	a, _ := s.Save("alice", "google", "shared@x", "", []byte("a"))
	b, err := s.Save("bob", "google", "shared@x", "", []byte("b"))
	if err != nil || a.ID == b.ID || !b.Default {
		t.Fatalf("two users connecting the same account should get separate rows: %v %v", b, err)
	}
	if l, _ := s.List("alice", "google"); len(l) != 1 || l[0].ID != a.ID {
		t.Fatalf("alice sees %v", l)
	}
	if err := s.DeleteUser("bob"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List("bob", "google"); len(l) != 0 {
		t.Fatalf("bob's connections survived DeleteUser: %v", l)
	}
}

func TestMigrateSingleUserTable(t *testing.T) {
	dir := t.TempDir()
	kr, _ := secrets.NewKeyring("k")
	path := filepath.Join(dir, "c.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := kr.Seal([]byte("tok"), []byte("conn_old"))
	for _, q := range []string{
		`CREATE TABLE connections (id TEXT PRIMARY KEY, provider TEXT NOT NULL, account TEXT NOT NULL COLLATE NOCASE,
		  scopes TEXT NOT NULL, is_default INTEGER NOT NULL DEFAULT 0, secret BLOB NOT NULL,
		  created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(provider, account))`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO connections VALUES ('conn_old', 'google', 'me@x', '', 1, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, sealed); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path, kr)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Adopt("owner"); err != nil {
		t.Fatal(err)
	}
	l, _ := s.List("owner", "google")
	if len(l) != 1 || l[0].Account != "me@x" || !l[0].Default {
		t.Fatalf("migrated rows = %v", l)
	}
	if sec, err := s.Secret("conn_old"); err != nil || string(sec) != "tok" {
		t.Fatalf("secret after migration: %q %v", sec, err)
	}
}
