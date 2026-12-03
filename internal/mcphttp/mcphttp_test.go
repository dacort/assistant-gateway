package mcphttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUsesStateless(t *testing.T) {
	for v, want := range map[string]bool{
		"": false, "2025-06-18": false, "2025-11-25": false,
		"2026-07-28": true, "2027-01-01": true, "zzz": false, "2026-07-28x": false,
	} {
		if got := UsesStateless(v); got != want {
			t.Errorf("UsesStateless(%q) = %v, want %v", v, got, want)
		}
	}
}

func post(t *testing.T, url, version, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if version != "" {
		req.Header.Set("MCP-Protocol-Version", version)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestRouting(t *testing.T) {
	srv := httptest.NewServer(New(mcp.NewServer(&mcp.Implementation{Name: "gw"}, nil), nil))
	defer srv.Close()

	init := post(t, srv.URL, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	if init.StatusCode != 200 || init.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("legacy initialize should get a stateful session: %d %v", init.StatusCode, init.Header)
	}
	if res := post(t, srv.URL, "zzz", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != 400 {
		t.Fatalf("malformed version: got %d, want 400", res.StatusCode)
	}
}
