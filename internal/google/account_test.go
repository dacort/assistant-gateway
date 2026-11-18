package google

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacort/assistant-gateway/internal/connections"
	"github.com/dacort/assistant-gateway/internal/secrets"
	"golang.org/x/oauth2"
)

// fakeGmail answers the profile call with the address keyed by access token.
func fakeGmail(t *testing.T, emails map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		email, ok := emails[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || r.URL.Path != "/profile" {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"emailAddress": email})
	}))
	t.Cleanup(srv.Close)
	old := gmailBase
	gmailBase = srv.URL
	t.Cleanup(func() { gmailBase = old })
	// Unknown path, so userinfo fails like a grant without identity scopes.
	oldU := userinfoURL
	userinfoURL = srv.URL + "/userinfo"
	t.Cleanup(func() { userinfoURL = oldU })
}

func newAccounts(t *testing.T) *Accounts {
	t.Helper()
	kr, _ := secrets.NewKeyring("k")
	st, err := connections.Open(filepath.Join(t.TempDir(), "c.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := New("id", "secret", "http://localhost/cb", st)
	g.OwnerID = func() string { return "u" }
	return g
}

func tok(access string) *oauth2.Token {
	return &oauth2.Token{AccessToken: access, RefreshToken: "r-" + access, Expiry: time.Now().Add(time.Hour)}
}

func TestAccountResolution(t *testing.T) {
	fakeGmail(t, map[string]string{"a": "me@gmail.com", "b": "Work@Example.com"})
	g := newAccounts(t)
	ctx := context.Background()

	if _, err := g.Account(ctx, "u", ""); err != ErrNotConnected {
		t.Fatalf("no accounts: err = %v", err)
	}
	if _, err := g.save(ctx, "u", tok("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.save(ctx, "u", tok("b")); err != nil {
		t.Fatal(err)
	}

	def, err := g.Account(ctx, "u", "")
	if err != nil || def.Email != "me@gmail.com" {
		t.Fatalf("default = %v, %v", def, err)
	}
	work, err := g.Account(ctx, "u", "work@example.com")
	if err != nil || work.Email != "Work@Example.com" {
		t.Fatalf("by email = %v, %v", work, err)
	}
	_, err = g.Account(ctx, "u", "nobody@x")
	if err == nil || !strings.Contains(err.Error(), "me@gmail.com") {
		t.Fatalf("unknown account error should list connected ones: %v", err)
	}

	list, _ := g.List(ctx, "u")
	if err := g.SetDefault("u", list[1].ID); err != nil {
		t.Fatal(err)
	}
	if def, _ := g.Account(ctx, "u", ""); def.Email != "Work@Example.com" {
		t.Fatalf("default after SetDefault = %s", def.Email)
	}
}

func TestImportLegacy(t *testing.T) {
	fakeGmail(t, map[string]string{"old": "me@gmail.com"})
	g := newAccounts(t)
	ctx := context.Background()

	// Write a token file the way earlier versions did.
	path := filepath.Join(t.TempDir(), "google-token.enc")
	key := sha256.Sum256([]byte("legacy-key"))
	block, _ := aes.NewCipher(key[:])
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	plain, _ := json.Marshal(tok("old"))
	if err := os.WriteFile(path, aead.Seal(nonce, nonce, plain, nil), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := g.ImportLegacy(path, "wrong-key"); err == nil {
		t.Fatal("wrong key should fail loudly")
	}
	if err := g.ImportLegacy(path, "legacy-key"); err != nil {
		t.Fatal(err)
	}
	if pending, _ := g.LegacyImportPending(); !pending {
		t.Fatal("import should wait for first use")
	}
	a, err := g.Account(ctx, "u", "")
	if err != nil || a.Email != "me@gmail.com" {
		t.Fatalf("imported account = %v, %v", a, err)
	}
	if pending, _ := g.LegacyImportPending(); pending {
		t.Fatal("still pending after import")
	}
	if _, err := os.Stat(path + ".imported"); err != nil {
		t.Fatal("legacy file should be renamed after import")
	}
}

func TestImportLegacyRetriesWhenGoogleUnreachable(t *testing.T) {
	fakeGmail(t, map[string]string{}) // every profile call fails
	g := newAccounts(t)
	g.legacy = &legacyToken{path: filepath.Join(t.TempDir(), "x"), tok: tok("old")}
	if _, err := g.Account(context.Background(), "u", ""); err != ErrNotConnected {
		t.Fatalf("err = %v", err)
	}
	pending, err := g.LegacyImportPending()
	if !pending || err == nil {
		t.Fatalf("pending=%v err=%v; want pending with a reason", pending, err)
	}
}

func TestPersistingSourceSavesRotatedRefreshToken(t *testing.T) {
	var saved *oauth2.Token
	p := &persistingSource{
		base:    oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "x", RefreshToken: "new"}),
		refresh: "old",
		save:    func(t *oauth2.Token) error { saved = t; return nil },
	}
	if _, err := p.Token(); err != nil || saved == nil || saved.RefreshToken != "new" {
		t.Fatalf("rotated token not saved: %v %v", saved, err)
	}
	saved = nil
	p.Token()
	if saved != nil {
		t.Fatal("unchanged token saved again")
	}
}

func TestAccountsArePerUser(t *testing.T) {
	fakeGmail(t, map[string]string{"a": "me@gmail.com"})
	g := newAccounts(t)
	ctx := context.Background()
	c, err := g.save(ctx, "alice", tok("a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Account(ctx, "bob", ""); err != ErrNotConnected {
		t.Fatalf("bob reached alice's account: %v", err)
	}
	if err := g.Disconnect("bob", c.ID); err == nil {
		t.Fatal("bob disconnected alice's account")
	}
	if err := g.SetDefault("bob", c.ID); err == nil {
		t.Fatal("bob changed alice's default")
	}
}
