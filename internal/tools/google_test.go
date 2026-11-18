package tools

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/dacort/assistant-gateway/internal/connections"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/dacort/assistant-gateway/internal/secrets"
)

func depsWithAccounts(t *testing.T, emails ...string) *Deps {
	t.Helper()
	kr, _ := secrets.NewKeyring("k")
	st, err := connections.Open(filepath.Join(t.TempDir(), "c.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, e := range emails {
		if _, err := st.Save(google.Provider, e, "", []byte(`{"access_token":"x","refresh_token":"y"}`)); err != nil {
			t.Fatal(err)
		}
	}
	return &Deps{Google: google.New("id", "secret", "http://localhost/cb", st)}
}

func TestGoogleAccountPolicy(t *testing.T) {
	ctx := context.Background()
	d := depsWithAccounts(t, "me@gmail.com", "work@example.com")
	open := caller{Profile: &policy.Profile{}}
	workOnly := caller{Profile: &policy.Profile{GoogleAccounts: []string{"work@example.com"}}}

	if a, err := googleAccount(ctx, d, open, ""); err != nil || a.Email != "me@gmail.com" {
		t.Fatalf("default = %v, %v", a, err)
	}
	// The default account is off-limits, so the first allowed one is used.
	if a, err := googleAccount(ctx, d, workOnly, ""); err != nil || a.Email != "work@example.com" {
		t.Fatalf("restricted default = %v, %v", a, err)
	}
	if _, err := googleAccount(ctx, d, workOnly, "me@gmail.com"); !errors.Is(err, errDenied) {
		t.Fatalf("disallowed account: err = %v, want denied", err)
	}
	none := caller{Profile: &policy.Profile{GoogleAccounts: []string{"other@x"}}}
	if _, err := googleAccount(ctx, d, none, ""); !errors.Is(err, errDenied) {
		t.Fatalf("no allowed accounts: err = %v, want denied", err)
	}

	st := googleConnector{}.Status(ctx, d, workOnly)
	if accts := st["accounts"].([]string); len(accts) != 1 || accts[0] != "work@example.com" || st["default_account"] != "work@example.com" {
		t.Fatalf("whoami should only show allowed accounts: %v", st)
	}
}

func TestGoogleNotConfigured(t *testing.T) {
	if _, err := googleAccount(context.Background(), &Deps{}, caller{Profile: &policy.Profile{}}, ""); err == nil {
		t.Fatal("expected an error when Google is not configured")
	}
}
