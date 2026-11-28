package google

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

func TestProbeMCPSendsTheAccountTokenAndSummarises(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-gmail", Version: "1"}, nil)
	type in struct {
		Query    string `json:"query"`
		PageSize int    `json:"pageSize,omitempty"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "search_threads"}, func(ctx context.Context, _ *mcp.CallToolRequest, a in) (*mcp.CallToolResult, map[string]any, error) {
		return nil, map[string]any{"threads": []any{"secret subject"}, "nextPageToken": "x"}, nil
	})
	var auth string
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	a := &Account{Email: "me@gmail.com", granted: []Service{Gmail},
		ts: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok", TokenType: "Bearer"})}
	r := a.ProbeMCP(context.Background(), ts.URL, []ProbeCall{{Tool: "search_threads", Args: map[string]any{"query": "x"}}}, []string{"search_threads"}, nil)
	if r.Error != "" || auth != "Bearer tok" || r.Server != "fake-gmail 1" {
		t.Fatalf("report %+v auth %q", r, auth)
	}
	if !reflect.DeepEqual(r.Inputs["search_threads"], []string{"pageSize", "query*"}) {
		t.Fatalf("inputs %v", r.Inputs)
	}
	if len(r.Calls) != 1 || r.Calls[0].IsError || !reflect.DeepEqual(r.Calls[0].Keys, []string{"nextPageToken", "threads"}) || r.Calls[0].Counts["threads"] != 1 {
		t.Fatalf("calls %+v", r.Calls)
	}
}

func TestProbeMCPKeepsGoogleErrorBodies(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
		http.Error(w, `{"error":{"status":"PERMISSION_DENIED","message":"API not enabled"}}`, 403)
	}))
	t.Cleanup(ts.Close)
	a := &Account{Email: "me@gmail.com", ts: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"})}
	r := a.ProbeMCP(context.Background(), ts.URL, nil, nil, nil)
	if r.Error == "" || len(r.HTTPErrors) == 0 || !strings.Contains(r.HTTPErrors[0], "API not enabled") || !strings.Contains(r.HTTPErrors[0], "insufficient_scope") {
		t.Fatalf("%+v", r)
	}
}

// Google's Workspace MCP servers answer tools/list with a full result under
// HTTP 403; the probe should use the result and go on to the calls.
func TestProbeMCPUsesResultsSentAs403(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-gmail", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "search_threads"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, map[string]any, error) {
		return nil, map[string]any{"omittedContent": "threads: needs view=FULL"}, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{JSONResponse: true})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		code := rec.Code
		if code == 200 && strings.Contains(rec.Body.String(), `"tools":[`) {
			code = 403
		}
		w.WriteHeader(code)
		w.Write(rec.Body.Bytes())
	}))
	t.Cleanup(ts.Close)
	a := &Account{Email: "me@gmail.com", ts: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"})}
	r := a.ProbeMCP(context.Background(), ts.URL, []ProbeCall{{Tool: "search_threads", Args: map[string]any{}}}, nil, nil)
	if r.Error != "" || !reflect.DeepEqual(r.Tools, []string{"search_threads"}) || len(r.Calls) != 1 || r.Calls[0].Error != "" || r.Calls[0].Omitted != `"threads: needs view=FULL"` {
		t.Fatalf("%+v", r)
	}
	if len(r.HTTPErrors) != 1 || !strings.Contains(r.HTTPErrors[0], "used it as 200") || !strings.Contains(r.HTTPErrors[0], "Mcp-Protocol-Version=") {
		t.Fatalf("%q", r.HTTPErrors)
	}
}

// On /mcp/v1 Google asks for approval with a form (multi round-trip input
// request); the probe answers through elicit and records the choices.
func TestProbeMCPAnswersApprovalForms(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-gmail", Version: "1"}, nil)
	var gotMeta bool
	mcp.AddTool(srv, &mcp.Tool{Name: "search_threads"}, func(ctx context.Context, req *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, map[string]any, error) {
		_, gotMeta = req.Params.Meta[mcp.MetaKeyClientCapabilities]
		if len(req.Params.InputResponses) == 0 {
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"approval_choice": &mcp.ElicitParams{
				Mode: "form", Message: "Allow reading mail?",
				RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{
					"approval_choice": map[string]any{"type": "string", "enum": []any{"ALLOW_ONCE", "DENY_ONCE"}, "enumNames": []any{"Allow once", "Don't allow"}},
				}},
			}}}, nil, nil
		}
		if c := req.Params.InputResponses["approval_choice"].(*mcp.ElicitResult).Content["approval_choice"]; c != "ALLOW_ONCE" {
			return nil, nil, fmt.Errorf("choice %v", c)
		}
		return nil, map[string]any{"threads": []any{"t1", "t2"}}, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	a := &Account{Email: "me@gmail.com", ts: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"})}
	var asked string
	elicit := func(_ context.Context, p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		asked = p.Message
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approval_choice": "ALLOW_ONCE"}}, nil
	}
	r := a.ProbeMCP(context.Background(), ts.URL, []ProbeCall{{Tool: "search_threads", Args: map[string]any{}}}, nil, elicit)
	if r.Error != "" || len(r.Calls) != 1 || r.Calls[0].Error != "" || r.Calls[0].Counts["threads"] != 2 {
		t.Fatalf("%+v", r)
	}
	if asked != "Allow reading mail?" || !gotMeta || len(r.Approvals) != 1 ||
		!reflect.DeepEqual(r.Approvals[0].Choices["approval_choice"], []string{"ALLOW_ONCE", "DENY_ONCE"}) || r.Approvals[0].Answer["approval_choice"] != "ALLOW_ONCE" {
		t.Fatalf("asked %q meta %v approvals %+v", asked, gotMeta, r.Approvals)
	}
}
