package mcphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/auth"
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
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	srv := httptest.NewServer(LogRequests(logger, New(mcp.NewServer(&mcp.Implementation{Name: "gw"}, nil), nil)))
	defer srv.Close()

	init := post(t, srv.URL, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	if init.StatusCode != 200 || init.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("legacy initialize should get a stateful session: %d %v", init.StatusCode, init.Header)
	}
	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["client_protocol_version"] != "2025-06-18" || entry["client_name"] != "c" || entry["client_version"] != "1" {
		t.Fatalf("missing initialize details: %v", entry)
	}
	if res := post(t, srv.URL, "zzz", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != 400 {
		t.Fatalf("malformed version: got %d, want 400", res.StatusCode)
	}
}

func TestLogRequests(t *testing.T) {
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"client","version":"2"},"secret":"private-body"}}`
	for _, tt := range []struct {
		name, method, version, body string
		wantClient                  bool
	}{
		{"legacy initialize", http.MethodPost, "", initialize, true},
		{"legacy version header", http.MethodPost, "2025-11-25", initialize, true},
		{"stateless initialize", http.MethodPost, Stateless, initialize, false},
		{"other method", http.MethodPost, "", `{"method":"tools/call","params":{"clientInfo":{"name":"private-body"}}}`, false},
		{"invalid JSON", http.MethodPost, "", initialize[:len(initialize)-1], false},
		{"batch", http.MethodPost, "", "[" + initialize + "]", false},
		{"oversized", http.MethodPost, "", initialize + strings.Repeat(" ", maxInitializeLogBytes), false},
		{"get", http.MethodGet, "", initialize, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			req := httptest.NewRequest(tt.method, "/mcp", strings.NewReader(tt.body))
			req.Header.Set("MCP-Protocol-Version", tt.version)
			req.Header.Set("Mcp-Method", "example")
			req.Header.Set("Mcp-Session-Id", "private-session")
			req.Header.Set("Authorization", "auth-value")
			req.Header.Set("User-Agent", "test-agent")
			called := false
			handler := LogRequests(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				got, err := io.ReadAll(r.Body)
				if err != nil || string(got) != tt.body {
					t.Errorf("body changed: %q, err %v", got, err)
				}
			}))
			handler.ServeHTTP(httptest.NewRecorder(), req)
			if !called {
				t.Fatal("downstream handler not called")
			}
			var entry map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]any{
				"msg": "MCP request", "http_method": tt.method, "protocol_version": tt.version,
				"mcp_method": "example", "has_session": true, "user_agent": "test-agent",
			} {
				if entry[key] != want {
					t.Errorf("%s = %v, want %v", key, entry[key], want)
				}
			}
			if tt.wantClient {
				for key, want := range map[string]any{"client_protocol_version": "2025-11-25", "client_name": "client", "client_version": "2"} {
					if entry[key] != want {
						t.Errorf("%s = %v, want %v", key, entry[key], want)
					}
				}
			} else if _, ok := entry["client_name"]; ok {
				t.Errorf("unexpected initialize details: %v", entry)
			}
			for _, secret := range []string{"private-body", "private-session", "auth-value"} {
				if strings.Contains(logs.String(), secret) {
					t.Errorf("log contains %q: %s", secret, logs.String())
				}
			}
		})
	}
}

type failingBody struct{ closed bool }

func (b *failingBody) Read([]byte) (int, error) { return 0, errors.New("body read failed") }
func (b *failingBody) Close() error             { b.closed = true; return nil }

func TestLogRequestsRejectsUnreadableBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Body = &failingBody{}
	handler := LogRequests(slog.New(slog.NewJSONHandler(io.Discard, nil)), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("downstream handler called with an unreadable body")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestLogRequestsKeepsBodyCloser(t *testing.T) {
	body := &closeTracker{Reader: strings.NewReader("{}")}
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Body = body
	handler := LogRequests(slog.New(slog.NewJSONHandler(io.Discard, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body.Close()
	}))
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if !body.closed {
		t.Fatal("original body was not closed")
	}
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error { c.closed = true; return nil }

func TestLogRequestsCaller(t *testing.T) {
	var logs bytes.Buffer
	verify := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{UserID: "u1", Expiration: time.Now().Add(time.Hour),
			Extra: map[string]any{"client_id": "cid", "client_name": "Claude"}}, nil
	}
	handler := auth.RequireBearerToken(verify, nil)(LogRequests(slog.New(slog.NewJSONHandler(&logs, nil)),
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("User-Agent", strings.Repeat("a", 500))
	handler.ServeHTTP(httptest.NewRecorder(), req)
	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["user_id"] != "u1" || entry["oauth_client"] != "Claude" {
		t.Errorf("missing caller: %v", entry)
	}
	if ua, _ := entry["user_agent"].(string); len(ua) > 210 {
		t.Errorf("user agent not clipped: %d bytes", len(ua))
	}
}

func TestClip(t *testing.T) {
	if got := clip("short"); got != "short" {
		t.Errorf("clip(short) = %q", got)
	}
	// A multi-byte rune straddling the cut must not leave invalid UTF-8.
	got := clip(strings.Repeat("a", 199) + "é" + "tail")
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Errorf("clip = %q", got)
	}
}
