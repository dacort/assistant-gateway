package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/dacort/assistant-gateway/internal/mac"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Hosts decide whether to ask the user before a call from these hints, so a
// tool that can act must not claim to be read-only.
func TestBrowserToolHints(t *testing.T) {
	ctx := context.Background()
	s := mcp.NewServer(&mcp.Implementation{Name: "t"}, nil)
	Register(s, &Deps{Macs: mac.NewHub(nil)})
	ct, st := mcp.NewInMemoryTransports()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := map[string]bool{"browser_snapshot": true, "browser_status": true}
	seen := 0
	for _, tool := range res.Tools {
		want := true
		if strings.HasPrefix(tool.Name, "browser_") {
			seen++
			want = readOnly[tool.Name]
		}
		if tool.Annotations.ReadOnlyHint != want {
			t.Errorf("%s: ReadOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, want)
		}
	}
	if seen != 10 {
		t.Errorf("registered %d browser tools, want 10", seen)
	}
}

// Audit rows can't be deleted, so what an assistant types never goes in them.
func TestBrowserAuditArgs(t *testing.T) {
	got := auditArgs(browserTypeIn{Ref: "s1e1", Text: "pässword", Submit: true})
	if want := `{"ref":"s1e1","characters":8,"submit":true}`; got != want {
		t.Errorf("type logged as %s, want %s", got, want)
	}
	for in, want := range map[string]string{
		"https://shop.example/a?q=secret#frag":  "https://shop.example/a",
		"https://me:secret@shop.example:8443/a": "https://shop.example:8443/a",
		"shop.example/a?q=secret":               "shop.example/a",
		"shop.example:8443/a":                   "shop.example:8443/a",
		"me:secret@shop.example/a":              "me:",
		"data:text/html,secret":                 "data:",
		" https://shop.example/%zz?secret":      "https://shop.example/%zz",
		"https://shop.example/a@b":              "https://shop.example/a@b",
	} {
		if got := loggableURL(in); got != want {
			t.Errorf("loggableURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := auditArgs(browserOpenIn{URL: "https://shop.example/?q=secret", Tab: "t2"}); got != `{"url":"https://shop.example/","tab":"t2"}` {
		t.Errorf("open logged as %s", got)
	}
}
