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
	a, err := s.Save("google", "me@example.com", "mail", []byte("tok-a"))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Default {
		t.Fatal("first account should be the default")
	}
	b, _ := s.Save("google", "work@example.com", "mail", []byte("tok-b"))
	if b.Default {
		t.Fatal("second account should not be the default")
	}
	// Reconnecting the same account (any case) replaces its secret, not the row.
	again, err := s.Save("google", "ME@example.com", "mail cal", []byte("tok-a2"))
	if err != nil || again.ID != a.ID {
		t.Fatalf("reconnect made a new row: %v %v", again, err)
	}
	if sec, _ := s.Secret(a.ID); string(sec) != "tok-a2" {
		t.Fatalf("secret = %q", sec)
	}

	if err := s.SetDefault(b.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List("google")
	if len(list) != 2 || list[0].ID != b.ID || !list[0].Default || list[1].Default {
		t.Fatalf("list after SetDefault = %+v", list)
	}

	if err := s.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List("google")
	if len(list) != 1 || !list[0].Default {
		t.Fatalf("default should move to the remaining account: %+v", list)
	}
}

func TestSecretBoundToRow(t *testing.T) {
	s := open(t, t.TempDir(), "k")
	a, _ := s.Save("google", "a@x", "", []byte("tok-a"))
	b, _ := s.Save("google", "b@x", "", []byte("tok-b"))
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
	c, _ := s.Save("google", "a@x", "", []byte("tok"))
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
	c, err := s.Save("google", "me@x", "", []byte("tok"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetName(c.ID, "Me"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save("google", "me@x", "", []byte("tok2")); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(c.ID); got.Name != "Me" {
		t.Fatalf("reconnect should keep the name, got %q", got.Name)
	}
}
