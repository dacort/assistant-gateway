package google

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// An expired or revoked refresh token marks the account for reconnecting,
// gives callers a message they can act on, and stops asking Google until the
// account is connected again.
func TestInvalidGrantNeedsReconnect(t *testing.T) {
	var refreshes atomic.Int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
	}))
	t.Cleanup(tokenSrv.Close)
	old := endpoint
	endpoint = oauth2.Endpoint{TokenURL: tokenSrv.URL, AuthStyle: oauth2.AuthStyleInParams}
	t.Cleanup(func() { endpoint = old })
	fakeGmail(t, map[string]string{})

	g := newAccounts(t)
	g.AccountURL = "https://gw.example/account"
	ctx := context.Background()
	expired := granting(&oauth2.Token{AccessToken: "old", RefreshToken: "r-old", Expiry: time.Now().Add(-time.Hour)})
	if _, err := g.saveAs("u", "me@gmail.com", "", expired); err != nil {
		t.Fatal(err)
	}

	a, err := g.Account(ctx, "u", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = a.SearchMail(ctx, "", 5, "")
	if !errors.Is(err, ErrNeedsReconnect) {
		t.Fatalf("want ErrNeedsReconnect, got %v", err)
	}
	for _, want := range []string{"me@gmail.com", "https://gw.example/account", "Reconnect"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "oauth2") {
		t.Errorf("message leaks the raw oauth2 error: %q", err)
	}

	conns, _ := g.List(ctx, "u")
	if !conns[0].NeedsReconnect {
		t.Fatal("connection not marked for reconnect")
	}
	n := refreshes.Load()
	a, err = g.Account(ctx, "u", "")
	if err != nil || !a.NeedsReconnect() {
		t.Fatalf("account after refusal: %v, needs reconnect %v", err, a != nil && a.NeedsReconnect())
	}
	if _, _, err := a.SearchMail(ctx, "", 5, ""); !errors.Is(err, ErrNeedsReconnect) {
		t.Fatalf("second call: %v", err)
	}
	if refreshes.Load() != n {
		t.Error("asked Google again after it refused the token")
	}

	// Connecting it again clears the mark.
	if _, err := g.saveAs("u", "me@gmail.com", "", tok("new")); err != nil {
		t.Fatal(err)
	}
	conns, _ = g.List(ctx, "u")
	if conns[0].NeedsReconnect {
		t.Fatal("reconnect didn't clear the mark")
	}
	if a, _ := g.Account(ctx, "u", ""); a.NeedsReconnect() {
		t.Fatal("account still needs reconnecting after reconnect")
	}
}

func TestAuthURLHint(t *testing.T) {
	g := newAccounts(t)
	if u := g.AuthURL("s", "", []Service{Gmail}); strings.Contains(u, "login_hint") {
		t.Errorf("unexpected hint: %s", u)
	}
	if u := g.AuthURL("s", "me@gmail.com", []Service{Gmail}); !strings.Contains(u, "login_hint=me%40gmail.com") {
		t.Errorf("no hint: %s", u)
	}
}
