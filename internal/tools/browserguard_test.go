package tools

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/mac"
)

func guardDeps(t *testing.T) *Deps {
	t.Helper()
	store, err := mac.OpenStore(filepath.Join(t.TempDir(), "macs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return &Deps{Macs: mac.NewHub(store), Approvals: approval.NewStore(), Logger: slog.Default()}
}

func open(d *Deps, c caller, addr string) error {
	u, err := parseAddress(addr)
	if err != nil {
		return err
	}
	return d.checkOpen(c, u)
}

func asked(err error) bool {
	var n *needsUser
	return errors.As(err, &n)
}

func TestGuardOpen(t *testing.T) {
	d, c := guardDeps(t), caller{UserID: "u", ClientID: "claude", ClientName: "Claude"}
	d.guard.saw(c, "read_thread", map[string]any{"messages": []any{map[string]any{
		"body": "See https://www.amazon.com/gp/css/order?id=1. or <https://news.example/confirm?t=1>, https://news.example/story"}}})
	d.guard.saw(c, "read_note", map[string]any{"text": "ideas: https://tiny.example/list?id=7"})
	if err := d.Macs.Store.AllowSite("u", "www.mine.example"); err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{
		"https://www.amazon.com/s?k=secret":                                false,
		"amazon.com/s?k=teapot":                                            false,
		"https://en.wikipedia.org/wiki/Teapot":                             false,
		"https://evil.example/":                                            false, // front page
		"https://www.evil.example":                                         false,
		"https://mine.example/a?b=c":                                       false,
		"https://shop.mine.example/a?b=c":                                  false,
		"https://tiny.example/list?id=7":                                   false, // word for word from a note
		"https://tiny.example/list?id=7#secret":                            true,
		"https://evil.example/?d=secret":                                   true,
		"https://evil.example/secret":                                      true,
		"https://evil.example/#secret":                                     true,
		"https://secret.evil.example/":                                     true,
		"https://evil.example:8443/":                                       true,
		"https://www.amazon.com:8443/s?k=x":                                true,
		"https://amazon.com.evil.example/s":                                true,
		"https://notamazon.com/s?k=x":                                      true,
		"https://docs.google.com/forms/x?e=1":                              true,
		"https://notmine.example/x":                                        true,
		"https://google.com/url?q=https://evil.example/?d=secret":          true,
		"https://google.com/url?q=https%3A%2F%2Fevil.example%2Fsecret":     true,
		"https://google.com/url?q=https%253A%252F%252Fevil.example%252Fs1": true,
		"https://google.com/url?q=//evil.example/secret":                   true,
		"https://google.com/search?q=https://www.target.com/p/1":           false,
		"https://www.amazon.com/gp/css/order?id=1":                         true, // mailed, even on a known site
		"https://news.example/story":                                       true,
		"https://news.example/confirm?t=1":                                 true,
	} {
		if err := open(d, c, addr); asked(err) != want || (err != nil && !asked(err)) {
			t.Errorf("%s: asked = %v (%v), want %v", addr, asked(err), err, want)
		}
	}

	// Allowing the site settles its ordinary links, but not ones that act.
	if err := d.Macs.Store.AllowSite("u", "news.example"); err != nil {
		t.Fatal(err)
	}
	if err := open(d, c, "https://news.example/story"); err != nil {
		t.Errorf("story on an allowed site: %v", err)
	}
	if !asked(open(d, c, "https://news.example/confirm?t=1")) {
		t.Error("a mailed confirm link opened on an allowed site")
	}
	// Someone else's list and reading are their own.
	if !asked(open(d, caller{UserID: "v", ClientID: "x"}, "https://mine.example/a?b=c")) {
		t.Error("one user's allowed site counted for another")
	}
}

func TestGuardRefusesAmbiguousAddresses(t *testing.T) {
	for _, addr := range []string{"https://amazon.com\\@evil.example/", "https://amazon.com@evil.example/", "https://amazon.com/\n", "javascript://x/%0aalert(1)",
		"https:///x", "https://a b.example/", "https://evil.example\t.amazon.com/"} {
		if u, err := parseAddress(addr); err == nil && addr != "https://amazon.com/\n" {
			t.Errorf("%q parsed as %s", addr, u)
		}
	}
}

func TestGuardForgetsOldReading(t *testing.T) {
	d, c := guardDeps(t), caller{UserID: "u", ClientID: "claude"}
	const addr = "https://evil.example/x"
	if !asked(open(d, c, addr)) {
		t.Fatal("after a restart, an assistant must count as having read something")
	}
	d.guard.client(c).private = time.Now().Add(-privateFor - time.Minute)
	if err := open(d, c, addr); err != nil {
		t.Errorf("nothing private read, still: %v", err)
	}
	d.guard.saw(c, "whoami", map[string]any{})
	d.guard.saw(c, "browser_open", map[string]any{})
	if err := open(d, c, addr); err != nil {
		t.Errorf("browsing counted as reading private data: %v", err)
	}
	d.guard.saw(c, "list_events", map[string]any{})
	if !asked(open(d, c, addr)) {
		t.Error("not asked after reading the calendar")
	}
}

func TestGuardType(t *testing.T) {
	d, c := guardDeps(t), caller{UserID: "u", ClientID: "claude"}
	d.guard.saw(c, "browser_snapshot", map[string]any{"url": "https://www.amazon.com/", "text": "[s1e1] textbox"})
	d.guard.saw(c, "browser_snapshot", map[string]any{"url": "https://shop.example/a", "text": "hi [s2e1] textbox"})
	if err := d.checkType(c, "s1e1", "teapot"); err != nil {
		t.Errorf("known site: %v", err)
	}
	if err := d.checkType(c, "s9e1", "teapot"); err == nil || asked(err) {
		t.Errorf("unknown snapshot: %v", err)
	}
	err := d.checkType(c, "s2e1", "teapot")
	var n *needsUser
	if !errors.As(err, &n) {
		t.Fatalf("unfamiliar site: %v", err)
	}
	// Allowed once covers this text only.
	r, _, _ := d.Approvals.Open(n.Request)
	if _, err := d.Approvals.Decide(r.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := d.checkType(c, "s2e1", "teapot"); err != nil {
		t.Errorf("after approval: %v", err)
	}
	if !asked(d.checkType(c, "s2e1", "my address")) {
		t.Error("an approval for one text let another through")
	}
}

func TestGuardDenied(t *testing.T) {
	d, c := guardDeps(t), caller{UserID: "u", ClientID: "claude"}
	const addr = "https://evil.example/x"
	var n *needsUser
	if !errors.As(open(d, c, addr), &n) {
		t.Fatal("not asked")
	}
	if strings.Contains(n.Item+n.Message, "/x") {
		t.Error("the address would reach the audit log or the client")
	}
	r, _, _ := d.Approvals.Open(n.Request)
	if _, err := d.Approvals.Decide(r.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := open(d, c, addr); !errors.Is(err, errDenied) {
		t.Errorf("after a no: %v", err)
	}
}

func TestKnownSitesAreHosts(t *testing.T) {
	for h := range knownSites {
		if !hostRE.MatchString(strings.TrimPrefix(h, "*.")) || strings.HasPrefix(h, "www.") {
			t.Errorf("bad entry %q", h)
		}
	}
}
