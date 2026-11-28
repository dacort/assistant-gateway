package google

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		return nil, map[string]any{"threads": []string{"secret subject"}, "nextPageToken": "x"}, nil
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
	r := a.ProbeMCP(context.Background(), ts.URL, []ProbeCall{{Tool: "search_threads", Args: map[string]any{"query": "x"}}}, []string{"search_threads"})
	if r.Error != "" || auth != "Bearer tok" || r.Server != "fake-gmail 1" {
		t.Fatalf("report %+v auth %q", r, auth)
	}
	if !reflect.DeepEqual(r.Inputs["search_threads"], []string{"pageSize", "query*"}) {
		t.Fatalf("inputs %v", r.Inputs)
	}
	if len(r.Calls) != 1 || r.Calls[0].IsError || !reflect.DeepEqual(r.Calls[0].Keys, []string{"nextPageToken", "threads"}) {
		t.Fatalf("calls %+v", r.Calls)
	}
}
