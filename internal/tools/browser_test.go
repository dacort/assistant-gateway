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
