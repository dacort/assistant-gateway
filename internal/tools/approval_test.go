package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/mcphttp"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const approvalPolicy = `
profiles:
  default:
    tools:
      read_thread: { allow: true }
    drop:
      - name: sign_in_code
        approvable: true
        fields: { subject: '(?i)sign-in code' }
      - name: password_reset
        fields: { subject: '(?i)password reset' }
    redact:
      - name: one_time_code
        approvable: true
        pattern: '\b\d{6}\b'
      - name: magic_link
        pattern: 'https?://\S*token=\S+'
`

type gw struct {
	deps   *Deps
	server *mcp.Server
	// url, when set, makes connect go over Streamable HTTP through the
	// gateway's handler instead of in-memory transports.
	url string
}

// both runs a test with in-memory transports and over HTTP, where the
// stateful/stateless split decides whether elicitation still works.
func both(t *testing.T, test func(t *testing.T, g *gw)) {
	t.Run("memory", func(t *testing.T) { test(t, newGateway(t)) })
	t.Run("http", func(t *testing.T) {
		g := newGateway(t)
		srv := httptest.NewServer(mcphttp.New(g.server, nil))
		t.Cleanup(srv.Close)
		g.url = srv.URL
		test(t, g)
	})
}

func newGateway(t *testing.T) *gw {
	t.Helper()
	pol, err := policy.Parse([]byte(approvalPolicy))
	if err != nil {
		t.Fatal(err)
	}
	log, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	d := &Deps{Policy: pol, Audit: log, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Approvals: approval.NewStore(), PublicURL: "https://gw.test"}
	s := mcp.NewServer(&mcp.Implementation{Name: "gw"}, nil)
	add(s, d, "read_thread", "test", func(ctx context.Context, c caller, in threadIn) (any, error) {
		subject := "Your sign-in code"
		if in.ThreadID == "reset" {
			subject = "Password reset"
		}
		return map[string]any{"account": "me@x", "thread_id": in.ThreadID, "subject": subject, "from": "GitHub",
			"body": "Your code is 482913. Or use https://x.test/login?token=abc"}, nil
	})
	return &gw{deps: d, server: s}
}

func (g *gw) connect(t *testing.T, opts *mcp.ClientOptions, version string) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	var ct mcp.Transport = &mcp.StreamableClientTransport{Endpoint: g.url}
	if g.url == "" {
		var st mcp.Transport
		st, ct = mcp.NewInMemoryTransports()
		ss, err := g.server.Connect(ctx, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ss.Close() })
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "assistant"}, opts).Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, thread string) (map[string]any, *mcp.CallToolResult, error) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "read_thread", Arguments: map[string]any{"thread_id": thread}})
	if err != nil || res.StructuredContent == nil {
		return nil, res, err
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out, res, nil
}

func onlyPending(t *testing.T, g *gw) approval.Request {
	t.Helper()
	p, err := g.deps.Approvals.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 1 {
		t.Fatalf("want one pending approval, got %d", len(p))
	}
	if p[0].Summary["subject"] != "Your sign-in code" {
		t.Fatalf("owner should see what is being released: %v", p[0].Summary)
	}
	return p[0]
}

func checkReleased(t *testing.T, out map[string]any) {
	t.Helper()
	body, _ := out["body"].(string)
	if !strings.Contains(body, "482913") {
		t.Fatalf("approved item should include the code: %v", out)
	}
	if strings.Contains(body, "token=abc") {
		t.Fatalf("non-approvable rules must still apply: %q", body)
	}
}

func TestApprovalFallbackLink(t *testing.T) {
	both(t, func(t *testing.T, g *gw) {
		cs := g.connect(t, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}}, "2025-11-25")

		out, _, err := call(t, cs, "t1")
		if err != nil {
			t.Fatal(err)
		}
		ap, _ := out["approval"].(map[string]any)
		req := onlyPending(t, g)
		if ap["url"] != "https://gw.test/account/approvals/"+req.ID {
			t.Fatalf("fallback should carry the approval link: %v", out)
		}
		if strings.Contains(out["reason"].(string), "Your sign-in code") {
			t.Fatalf("the subject is for the owner only: %v", out["reason"])
		}

		// Asking again before a decision reuses the request.
		if _, _, err := call(t, cs, "t1"); err != nil {
			t.Fatalf("retry while pending: %v", err)
		}
		if p, _ := g.deps.Approvals.Pending(); len(p) != 1 {
			t.Fatalf("retry while pending: %d pending", len(p))
		}

		if _, err := g.deps.Approvals.Decide(req.ID, true); err != nil {
			t.Fatal(err)
		}
		out, _, err = call(t, cs, "t1")
		if err != nil {
			t.Fatal(err)
		}
		checkReleased(t, out)

		// The approval covers that item only.
		if out, _, _ := call(t, cs, "t2"); out["withheld"] != true {
			t.Fatalf("another item must not be released: %v", out)
		}
	})
}

func TestApprovalDenied(t *testing.T) {
	both(t, func(t *testing.T, g *gw) {
		cs := g.connect(t, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}}, "2025-11-25")
		if _, _, err := call(t, cs, "t1"); err != nil {
			t.Fatal(err)
		}
		if _, err := g.deps.Approvals.Decide(onlyPending(t, g).ID, false); err != nil {
			t.Fatal(err)
		}
		out, _, _ := call(t, cs, "t1")
		if out["withheld"] != true || !strings.Contains(out["reason"].(string), "declined") || out["approval"] != nil {
			t.Fatalf("denied item should stay withheld without a new request: %v", out)
		}
	})
}

func TestNonApprovableRuleNeverAsks(t *testing.T) {
	both(t, func(t *testing.T, g *gw) {
		cs := g.connect(t, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}}, "2025-11-25")
		out, _, _ := call(t, cs, "reset")
		if p, _ := g.deps.Approvals.Pending(); out["withheld"] != true || out["approval"] != nil || len(p) != 0 {
			t.Fatalf("password resets are never approvable: %v", out)
		}
	})
}

func urlClient(elicited chan *mcp.ElicitParams, completed chan string) *mcp.ClientOptions {
	return &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}},
		ElicitationHandler: func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			elicited <- r.Params
			return &mcp.ElicitResult{Action: "accept"}, nil
		},
		ElicitationCompleteHandler: func(_ context.Context, r *mcp.ElicitationCompleteNotificationRequest) {
			completed <- r.Params.ElicitationID
		},
	}
}

func TestApprovalURLElicitationRequiredError(t *testing.T) {
	both(t, func(t *testing.T, g *gw) {
		completed := make(chan string, 1)
		cs := g.connect(t, urlClient(make(chan *mcp.ElicitParams, 1), completed), "2025-11-25")

		_, _, err := call(t, cs, "t1")
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != mcp.CodeURLElicitationRequired {
			t.Fatalf("want URL elicitation required error, got %v", err)
		}
		req := onlyPending(t, g)
		if !strings.Contains(string(rpcErr.Data), "/account/approvals/"+req.ID) {
			t.Fatalf("error should point at the approval page: %s", rpcErr.Data)
		}

		if _, err := g.deps.Approvals.Decide(req.ID, true); err != nil {
			t.Fatal(err)
		}
		select {
		case id := <-completed:
			if id != req.ID {
				t.Fatalf("completed %q, want %q", id, req.ID)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("client was not told the elicitation completed")
		}
		out, _, err := call(t, cs, "t1")
		if err != nil {
			t.Fatal(err)
		}
		checkReleased(t, out)
	})
}

func TestApprovalMultiRoundTrip(t *testing.T) {
	both(t, func(t *testing.T, g *gw) {
		elicited := make(chan *mcp.ElicitParams, 4)
		cs := g.connect(t, urlClient(elicited, make(chan string, 1)), "2026-07-28")

		// The SDK client fulfils the URL input request and retries at once,
		// before the owner has decided, so the retry gets the pending note
		// rather than a second prompt.
		out, _, err := call(t, cs, "t1")
		if err != nil {
			t.Fatal(err)
		}
		req := onlyPending(t, g)
		select {
		case p := <-elicited:
			if p.Mode != "url" || !strings.HasSuffix(p.URL, "/account/approvals/"+req.ID) {
				t.Fatalf("elicitation: %+v", p)
			}
		default:
			t.Fatal("client was never asked")
		}
		if len(elicited) != 0 {
			t.Fatal("the owner should be prompted once per request")
		}
		if ap, _ := out["approval"].(map[string]any); ap["status"] != "pending" {
			t.Fatalf("retry before a decision should say pending: %v", out)
		}

		if _, err := g.deps.Approvals.Decide(req.ID, true); err != nil {
			t.Fatal(err)
		}
		out, _, err = call(t, cs, "t1")
		if err != nil {
			t.Fatal(err)
		}
		checkReleased(t, out)
	})
}

func TestStillLiftable(t *testing.T) {
	got := stillLiftable(map[string]bool{"sign_in_code": true, "token_links": true},
		map[string]bool{"sign_in_code": true})
	if len(got) != 1 || !got["sign_in_code"] {
		t.Fatalf("a rule no longer approvable must stay applied: %v", got)
	}
}
