package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dacort/assistant-gateway/internal/connections"
	"github.com/dacort/assistant-gateway/internal/secrets"
)

func TestAccounts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"login":"alice-gh"}`))
	}))
	defer srv.Close()
	old := Base
	Base = srv.URL
	defer func() { Base = old }()

	kr, _ := secrets.NewKeyring("k")
	st, err := connections.Open(filepath.Join(t.TempDir(), "c.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := NewAccounts(st, "env-token")
	a.OwnerID = func() string { return "owner" }

	// The environment token is the owner's alone.
	if c, err := a.Client("owner"); err != nil || c.token != "env-token" {
		t.Fatalf("owner: %v %v", c, err)
	}
	if _, err := a.Client("alice"); err != ErrNotConnected {
		t.Fatalf("member got a client without a token: %v", err)
	}

	ctx := context.Background()
	if _, err := a.Connect(ctx, "alice", "bad"); err == nil {
		t.Fatal("a token GitHub rejects was stored")
	}
	c, err := a.Connect(ctx, "alice", " good ")
	if err != nil || c.Account != "alice-gh" {
		t.Fatalf("connect: %v %v", c, err)
	}
	if login, src := a.Status("alice"); login != "alice-gh" || src != "token" {
		t.Fatalf("status = %q %q", login, src)
	}
	if cl, err := a.Client("alice"); err != nil || cl.token != "good" {
		t.Fatalf("alice's client: %v %v", cl, err)
	}
	if err := a.Disconnect("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Client("alice"); err != ErrNotConnected {
		t.Fatalf("after disconnect: %v", err)
	}
}
