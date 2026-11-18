package google

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/oauth2"
)

func TestSaveUsesUserinfoName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"email": "me@gmail.com", "name": "Me Myself"})
	}))
	t.Cleanup(srv.Close)
	old := userinfoURL
	userinfoURL = srv.URL
	t.Cleanup(func() { userinfoURL = old })

	g := newAccounts(t)
	c, err := g.save(context.Background(), "u", tok("a"))
	if err != nil || c.Account != "me@gmail.com" || c.Name != "Me Myself" {
		t.Fatalf("save = %+v, %v", c, err)
	}
	if a, _ := g.Account(context.Background(), "u", ""); a.Name != "Me Myself" {
		t.Fatalf("account name = %q", a.Name)
	}
}

func TestDisconnectRevokes(t *testing.T) {
	fakeGmail(t, map[string]string{"a": "me@gmail.com"})
	var revoked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		revoked = append(revoked, r.FormValue("token"))
	}))
	t.Cleanup(srv.Close)
	old := revokeURL
	revokeURL = srv.URL
	t.Cleanup(func() { revokeURL = old })

	g := newAccounts(t)
	c, err := g.save(context.Background(), "u", tok("a"))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Disconnect("u", c.ID); err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != "r-a" {
		t.Fatalf("revoked %v", revoked)
	}
	if list, _ := g.List(context.Background(), "u"); len(list) != 0 {
		t.Fatalf("still connected: %v", list)
	}
}

// writeDeployed writes a token file the way the interim multi-account build did.
func writeDeployed(t *testing.T, dir, key, email, name string, tk *oauth2.Token) {
	t.Helper()
	aead, err := legacyAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(map[string]any{"email": email, "name": name, "token": tk})
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	if err := os.WriteFile(filepath.Join(dir, email+".enc"), aead.Seal(nonce, nonce, plain, nil), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestImportDir(t *testing.T) {
	fakeGmail(t, map[string]string{"x": "dpc@example.com"})
	g := newAccounts(t)
	ctx := context.Background()
	dir := t.TempDir()
	writeDeployed(t, dir, "key", "me@gmail.com", "Me", tok("deployed-me"))
	writeDeployed(t, dir, "key", "dpc@example.com", "Work Me", tok("deployed-work"))
	if err := os.WriteFile(filepath.Join(dir, "junk.enc"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Reconnected since by the owner ("u" in newAccounts): its newer token
	// must win, and imports belong to the owner too.
	if _, err := g.save(ctx, "u", tok("x")); err != nil {
		t.Fatal(err)
	}

	n, err := g.ImportDir(dir, "key")
	if n != 1 || err == nil {
		t.Fatalf("imported %d, err %v (want 1 and an error for junk.enc)", n, err)
	}
	me, err := g.Account(ctx, "u", "me@gmail.com")
	if err != nil || me.Name != "Me" {
		t.Fatalf("imported account = %+v, %v", me, err)
	}
	if got, _ := me.ts.Token(); got.AccessToken != "deployed-me" {
		t.Fatalf("token = %q", got.AccessToken)
	}
	work, _ := g.Account(ctx, "u", "dpc@example.com")
	if got, _ := work.ts.Token(); got.AccessToken != "x" {
		t.Fatal("an import must not overwrite an account connected since")
	}
	if _, err := os.Stat(filepath.Join(dir, "me@gmail.com.enc.imported")); err != nil {
		t.Fatal("imported file should be renamed")
	}
	if _, err := os.Stat(filepath.Join(dir, "junk.enc")); err != nil {
		t.Fatal("a file that failed should stay for another try")
	}
	if n, _ := g.ImportDir(dir, "key"); n != 0 {
		t.Fatal("second run should import nothing")
	}
}

func TestIsNotFound(t *testing.T) {
	if !IsNotFound(&APIError{Status: 404}) || !IsNotFound(&APIError{Status: 400}) || IsNotFound(&APIError{Status: 401}) || IsNotFound(errors.New("x")) {
		t.Fatal("IsNotFound")
	}
}
