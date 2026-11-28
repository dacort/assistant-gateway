package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dacort/assistant-gateway/internal/connections"
	"github.com/dacort/assistant-gateway/internal/secrets"
)

// fakeGitHub serves the App's OAuth endpoints and enough of the API: access
// tokens are "ghu_<n>", refresh tokens "ghr_<n>", and each refresh rotates
// both and retires the old refresh token.
type fakeGitHub struct {
	mu        sync.Mutex
	n         int
	live      map[string]bool // access tokens GitHub accepts
	refresh   map[string]bool // refresh tokens GitHub accepts
	expiresIn int
	refreshes int
	revoked   []string
}

func (f *fakeGitHub) issue() map[string]any {
	f.n++
	a, r := "ghu_"+string(rune('0'+f.n)), "ghr_"+string(rune('0'+f.n))
	f.live[a], f.refresh[r] = true, true
	return map[string]any{"access_token": a, "refresh_token": r, "expires_in": f.expiresIn, "refresh_token_expires_in": 15552000, "token_type": "bearer"}
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/login/oauth/access_token":
		r.ParseForm()
		if r.PostForm.Get("client_id") != "cid" || r.PostForm.Get("client_secret") != "csecret" {
			json.NewEncoder(w).Encode(map[string]string{"error": "incorrect_client_credentials"})
			return
		}
		if r.PostForm.Get("grant_type") == "refresh_token" {
			rt := r.PostForm.Get("refresh_token")
			if !f.refresh[rt] {
				json.NewEncoder(w).Encode(map[string]string{"error": "bad_refresh_token"})
				return
			}
			delete(f.refresh, rt)
			f.refreshes++
		} else if r.PostForm.Get("code") != "good-code" {
			json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
			return
		}
		json.NewEncoder(w).Encode(f.issue())
	case r.Method == http.MethodDelete && r.URL.Path == "/applications/cid/grant":
		var body struct {
			AccessToken string `json:"access_token"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.revoked = append(f.revoked, body.AccessToken)
		w.WriteHeader(http.StatusNoContent)
	default:
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !f.live[tok] && tok != "pat" {
			w.WriteHeader(401)
			w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		switch r.URL.Path {
		case "/user":
			w.Write([]byte(`{"login":"alice-gh"}`))
		case "/user/installations":
			w.Write([]byte(`{"total_count":1,"installations":[{"id":9,"account":{"login":"alice-gh"},"repository_selection":"selected","html_url":"https://github.com/settings/installations/9"}]}`))
		case "/user/installations/9/repositories":
			w.Write([]byte(`{"total_count":3,"repositories":[]}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"Not Found"}`))
		}
	}
}

func setupApp(t *testing.T, expiresIn int) (*Accounts, *fakeGitHub) {
	t.Helper()
	f := &fakeGitHub{live: map[string]bool{}, refresh: map[string]bool{}, expiresIn: expiresIn}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	oldBase, oldOAuth := Base, OAuthBase
	Base, OAuthBase = srv.URL, srv.URL
	t.Cleanup(func() { Base, OAuthBase = oldBase, oldOAuth })

	kr, _ := secrets.NewKeyring("k")
	st, err := connections.Open(filepath.Join(t.TempDir(), "c.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a := NewAccounts(st, "")
	a.App = NewApp("cid", "csecret", "my-gateway", "https://gw.example/account/github/callback")
	a.AccountURL = "https://gw.example/account"
	return a, f
}

func TestAppConnectRefreshAndReconnect(t *testing.T) {
	a, f := setupApp(t, 1) // access tokens are stale at once, so every call refreshes
	ctx := context.Background()

	if u := a.App.AuthURL("st"); !strings.Contains(u, "client_id=cid") || !strings.Contains(u, "state=st") ||
		!strings.Contains(u, "redirect_uri=https%3A%2F%2Fgw.example%2Faccount%2Fgithub%2Fcallback") {
		t.Fatalf("auth URL %s", u)
	}
	if _, err := a.ConnectApp(ctx, "alice", "bad-code", LevelRead); err == nil {
		t.Fatal("a refused code connected")
	}
	c, err := a.ConnectApp(ctx, "alice", "good-code", LevelRead)
	if err != nil || c.Account != "alice-gh" {
		t.Fatalf("connect: %v %v", c, err)
	}
	if s := a.State("alice"); s.Source != SourceApp || s.Level != LevelRead || s.Login != "alice-gh" {
		t.Fatalf("state %+v", s)
	}

	// A stale token is refreshed, and the rotated pair is stored, so the
	// next call refreshes with the new refresh token.
	for i := range 2 {
		cl, err := a.Client("alice")
		if err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
		ins, err := cl.Installations(ctx)
		if err != nil || len(ins) != 1 || ins[0].Account != "alice-gh" || ins[0].AllRepos || ins[0].Repos != 3 {
			t.Fatalf("installations %d: %+v %v", i, ins, err)
		}
	}
	if f.refreshes != 2 {
		t.Fatalf("refreshes = %d, want 2", f.refreshes)
	}

	// Repos the App can't see 404 with a hint the assistant can pass on.
	cl, _ := a.Client("alice")
	if _, err := cl.ReadIssue(ctx, "someone/private", 1); err == nil || !strings.Contains(err.Error(), "Change repos") {
		t.Fatalf("404 without hint: %v", err)
	}

	// GitHub refuses the refresh token (6 months unused, or revoked): the
	// connection is marked and calls fail fast with a reconnect message.
	f.mu.Lock()
	f.refresh = map[string]bool{}
	f.mu.Unlock()
	if _, err := a.Client("alice"); !errors.Is(err, ErrNeedsReconnect) || !strings.Contains(err.Error(), "https://gw.example/account") {
		t.Fatalf("after refusal: %v", err)
	}
	if !a.State("alice").NeedsReconnect {
		t.Fatal("not marked for reconnect")
	}
	before := f.refreshes
	if _, err := a.Client("alice"); !errors.Is(err, ErrNeedsReconnect) || f.refreshes != before {
		t.Fatalf("asked GitHub again: %v", err)
	}

	// Connecting again clears the mark.
	if _, err := a.ConnectApp(ctx, "alice", "good-code", LevelRead); err != nil {
		t.Fatal(err)
	}
	if a.State("alice").NeedsReconnect {
		t.Fatal("still marked after reconnecting")
	}
}

func TestAppUnauthorizedMarksReconnect(t *testing.T) {
	a, f := setupApp(t, 28800)
	ctx := context.Background()
	if _, err := a.ConnectApp(ctx, "alice", "good-code", LevelRead); err != nil {
		t.Fatal(err)
	}
	// The user revokes the App on GitHub: the access token stops working.
	f.mu.Lock()
	f.live = map[string]bool{}
	f.mu.Unlock()
	cl, err := a.Client("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.ListPRs(ctx, "alice-gh/demo", "", 5, 1); !errors.Is(err, ErrNeedsReconnect) {
		t.Fatalf("401: %v", err)
	}
	if !a.State("alice").NeedsReconnect {
		t.Fatal("401 didn't mark the connection")
	}
}

func TestAppAndTokenReplaceEachOther(t *testing.T) {
	a, f := setupApp(t, 28800)
	ctx := context.Background()
	if _, err := a.Connect(ctx, "alice", "pat"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectApp(ctx, "alice", "good-code", LevelRead); err != nil {
		t.Fatal(err)
	}
	if s := a.State("alice"); s.Source != SourceApp {
		t.Fatalf("app didn't replace the PAT: %+v", s)
	}
	// Same login: the row is updated in place, back to a PAT.
	if _, err := a.Connect(ctx, "alice", "pat"); err != nil {
		t.Fatal(err)
	}
	if s := a.State("alice"); s.Source != SourceToken || s.Level != "" {
		t.Fatalf("PAT didn't replace the app: %+v", s)
	}
	if cl, _ := a.Client("alice"); cl.token != "pat" {
		t.Fatalf("client token %q", cl.token)
	}

	// Disconnecting an App connection revokes its authorization at GitHub.
	if _, err := a.ConnectApp(ctx, "alice", "good-code", LevelRead); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect("alice"); err != nil {
		t.Fatal(err)
	}
	// Once when the PAT replaced the first App connection, once now.
	if len(f.revoked) != 2 {
		t.Fatalf("revoked %v", f.revoked)
	}
	if _, err := a.Client("alice"); err != ErrNotConnected {
		t.Fatalf("after disconnect: %v", err)
	}
}
