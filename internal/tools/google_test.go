package tools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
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
		if _, err := st.Save("u", google.Provider, e, "", []byte(`{"access_token":"x","refresh_token":"y"}`)); err != nil {
			t.Fatal(err)
		}
	}
	return &Deps{Google: google.New("id", "secret", "http://localhost/cb", st)}
}

func TestGoogleAccountPolicy(t *testing.T) {
	ctx := context.Background()
	d := depsWithAccounts(t, "me@gmail.com", "work@example.com")
	open := caller{UserID: "u", Profile: &policy.Profile{}}
	workOnly := caller{UserID: "u", Profile: &policy.Profile{GoogleAccounts: []string{"work@example.com"}}}

	if accts, err := pickAccounts(ctx, d, open, ""); err != nil || emails(accts) != "me@gmail.com, work@example.com" {
		t.Fatalf("no account means every allowed one, default first: %v, %v", emails(accts), err)
	}
	if accts, err := pickAccounts(ctx, d, open, "WORK@example.com"); err != nil || len(accts) != 1 || accts[0].Email != "work@example.com" {
		t.Fatalf("named account = %v, %v", accts, err)
	}
	if accts, err := pickAccounts(ctx, d, workOnly, ""); err != nil || emails(accts) != "work@example.com" {
		t.Fatalf("restricted = %v, %v", emails(accts), err)
	}
	// Off-limits and unknown accounts get the same answer, naming only
	// what the client may use.
	for _, name := range []string{"me@gmail.com", "nobody@x"} {
		_, err := pickAccounts(ctx, d, workOnly, name)
		if !errors.Is(err, errDenied) || strings.Contains(err.Error(), "me@gmail.com, ") || !strings.Contains(err.Error(), "use one of: work@example.com") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	none := caller{UserID: "u", Profile: &policy.Profile{GoogleAccounts: []string{"other@x"}}}
	stranger := caller{UserID: "someone-else", Profile: &policy.Profile{}}
	if _, err := pickAccounts(ctx, d, stranger, ""); err != google.ErrNotConnected {
		t.Fatalf("another user reached u's accounts: %v", err)
	}
	if _, err := pickAccounts(ctx, d, none, ""); !errors.Is(err, errDenied) {
		t.Fatalf("no allowed accounts: err = %v, want denied", err)
	}

	st := googleConnector{}.Status(ctx, d, workOnly)
	accts := st["accounts"].([]map[string]any)
	if len(accts) != 1 || accts[0]["email"] != "work@example.com" || st["default_account"] != "work@example.com" {
		t.Fatalf("whoami should only show allowed accounts: %v", st)
	}
}

func TestGoogleNotConfigured(t *testing.T) {
	if _, err := pickAccounts(context.Background(), &Deps{}, caller{Profile: &policy.Profile{}}, ""); err == nil {
		t.Fatal("expected an error when Google is not configured")
	}
}

// fakePages serves numbered items per account, n per page, total items each.
// fanOut calls it from one goroutine per account, so counting is locked.
func fakePages(total map[string]int, calls map[string]int) fetchPage[string] {
	var mu sync.Mutex
	return func(_ context.Context, a *google.Account, limit int, token string) ([]string, string, error) {
		mu.Lock()
		calls[a.Email]++
		mu.Unlock()
		if total[a.Email] < 0 {
			return nil, "", errors.New("upstream down")
		}
		start := 0
		fmt.Sscan(token, &start)
		var out []string
		for i := start; i < total[a.Email] && len(out) < limit; i++ {
			out = append(out, fmt.Sprintf("%s#%d", a.Email, i))
		}
		next := ""
		if end := start + len(out); end < total[a.Email] {
			next = fmt.Sprint(end)
		}
		return out, next, nil
	}
}

func TestFanOutPagesEachAccountIndependently(t *testing.T) {
	accts := []*google.Account{{Email: "a@x"}, {Email: "b@x"}}
	total := map[string]int{"a@x": 5, "b@x": 2}
	calls := map[string]int{}
	ctx := context.Background()

	var seen []string
	cursor, pages := "", 0
	for {
		items, next, failed, err := fanOut(ctx, accts, 4, cursor, fakePages(total, calls))
		if err != nil || len(failed) > 0 {
			t.Fatal(err, failed)
		}
		if len(items) > 4 {
			t.Fatalf("page exceeded limit: %v", items)
		}
		seen = append(seen, items...)
		pages++
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != 7 {
		t.Fatalf("every item exactly once, got %v", seen)
	}
	// b runs out after page 1 and must not be asked again; a then gets the
	// whole limit.
	if calls["b@x"] != 1 || pages != 2 {
		t.Fatalf("calls %v, pages %d", calls, pages)
	}
}

func TestFanOutPartialFailure(t *testing.T) {
	accts := []*google.Account{{Email: "a@x"}, {Email: "b@x"}}
	items, _, failed, err := fanOut(context.Background(), accts, 10, "", fakePages(map[string]int{"a@x": 2, "b@x": -1}, map[string]int{}))
	if err != nil || len(items) != 2 || failed["b@x"] == "" {
		t.Fatalf("items %v failed %v err %v", items, failed, err)
	}
	_, _, _, err = fanOut(context.Background(), accts[1:], 10, "", fakePages(map[string]int{"b@x": -1}, map[string]int{}))
	if err == nil {
		t.Fatal("all accounts failing should be an error")
	}
	if _, _, _, err := fanOut(context.Background(), accts, 10, "!!", fakePages(nil, map[string]int{})); err == nil {
		t.Fatal("garbage cursor should be rejected")
	}
}

func TestSortByTime(t *testing.T) {
	mail := []string{"Mon, 16 Nov 2026 09:00:00 -0800", "garbage", "Tue, 17 Nov 2026 09:24:00 -0800"}
	sortByTime(mail, func(s string) string { return s }, true)
	if mail[0][:3] != "Tue" || mail[2] != "garbage" {
		t.Fatalf("newest first, unparseable last: %v", mail)
	}
	evs := []string{"2026-11-18T10:00:00-08:00", "2026-11-17", "2026-11-17T15:00:00-08:00"}
	sortByTime(evs, func(s string) string { return s }, false)
	if evs[0] != "2026-11-17" || evs[2] != "2026-11-18T10:00:00-08:00" {
		t.Fatalf("oldest first with all-day dates: %v", evs)
	}
}

func TestFindByIDTriesEachAccount(t *testing.T) {
	accts := []*google.Account{{Email: "a@x"}, {Email: "b@x"}, {Email: "c@x"}}
	owner := func(who string, other error) func(context.Context, *google.Account) (string, error) {
		return func(_ context.Context, a *google.Account) (string, error) {
			switch {
			case a.Email == who:
				return "found in " + who, nil
			case a.Email == "c@x" && other != nil:
				return "", other
			}
			return "", &google.APIError{Status: 404}
		}
	}
	ctx := context.Background()
	if v, err := findByID(ctx, accts, owner("b@x", nil)); err != nil || v != "found in b@x" {
		t.Fatalf("got %q %v", v, err)
	}
	// A broken account doesn't hide a hit in another one.
	if v, err := findByID(ctx, accts, owner("b@x", errors.New("token revoked"))); err != nil || v != "found in b@x" {
		t.Fatalf("got %q %v", v, err)
	}
	if _, err := findByID(ctx, accts, owner("nobody", nil)); err == nil || err.Error() != "not found in a@x, b@x, c@x" {
		t.Fatalf("got %v", err)
	}
	if _, err := findByID(ctx, accts, owner("nobody", errors.New("token revoked"))); err == nil || !strings.Contains(err.Error(), "c@x: token revoked") {
		t.Fatalf("real failures should surface: %v", err)
	}
}

func TestForServiceSkipsAccountsWithoutTheService(t *testing.T) {
	ctx := context.Background()
	kr, _ := secrets.NewKeyring("k")
	st, err := connections.Open(filepath.Join(t.TempDir(), "c.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	gmailOnly := "https://www.googleapis.com/auth/gmail.readonly"
	both := gmailOnly + " https://www.googleapis.com/auth/calendar.events.readonly"
	for e, scopes := range map[string]string{"me@gmail.com": gmailOnly, "work@example.com": both} {
		if _, err := st.Save("u", google.Provider, e, scopes, []byte(`{"access_token":"x","refresh_token":"y"}`)); err != nil {
			t.Fatal(err)
		}
	}
	g := google.New("id", "secret", "http://localhost/cb", st)
	g.AccountURL = "https://gw/account"
	d := &Deps{Google: g}
	c := caller{UserID: "u", Profile: &policy.Profile{}}

	accts, err := pickAccounts(ctx, d, c, "")
	if err != nil {
		t.Fatal(err)
	}
	can, skipped, err := forService(accts, google.Calendar)
	if err != nil || emails(can) != "work@example.com" || !strings.HasPrefix(skipped["me@gmail.com"], "scope_not_granted") {
		t.Fatalf("can=%s skipped=%v err=%v", emails(can), skipped, err)
	}
	if can, skipped, err := forService(accts, google.Gmail); err != nil || len(can) != 2 || len(skipped) != 0 {
		t.Fatalf("gmail: %d %v %v", len(can), skipped, err)
	}

	// Asking one account for a service it didn't allow says how to add it.
	one, _ := pickAccounts(ctx, d, c, "me@gmail.com")
	_, _, err = forService(one, google.Calendar)
	if !errors.Is(err, google.ErrNotGranted) || !strings.Contains(err.Error(), "Add Calendar") || !strings.Contains(err.Error(), "https://gw/account") {
		t.Fatalf("one account: %v", err)
	}

	if got := withSkipped(nil, skipped, "next"); got != nil {
		t.Fatalf("later pages repeat skipped accounts: %v", got)
	}
}
