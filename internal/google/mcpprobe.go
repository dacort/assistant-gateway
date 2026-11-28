package google

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

// WorkspaceMCP lists Google's Workspace MCP servers the gateway may move to
// (see the incremental auth plan). Each has /mcp/v1 and, without the tools
// that need Google's own confirmation, /mcp/v1self.
var WorkspaceMCP = map[Service]string{
	Gmail:    "https://gmailmcp.googleapis.com",
	Calendar: "https://calendarmcp.googleapis.com",
}

// ProbeCall is one read tool to try during a probe, with the arguments to
// send. Results are summarised, never printed, so mail stays private.
type ProbeCall struct {
	Tool string
	Args map[string]any
}

// ProbeReport says what one Workspace MCP endpoint did with one account's
// token: whether it connected, which tools it offers (with the argument
// names of the ones we care about), and how a read call went. It holds no
// mail or calendar content.
type ProbeReport struct {
	Account  string   `json:"account"`
	Endpoint string   `json:"endpoint"`
	Scopes   []string `json:"granted_scopes"`
	Error    string   `json:"error,omitempty"`
	// HTTPErrors holds the status and body of each non-2xx response, since
	// the MCP client reports only the status text.
	HTTPErrors []string            `json:"http_errors,omitempty"`
	Server     string              `json:"server,omitempty"`
	Tools      []string            `json:"tools,omitempty"`
	Inputs     map[string][]string `json:"inputs,omitempty"` // tool → input property names (required ones end in *)
	Calls      []ProbeCallResult   `json:"calls,omitempty"`
}

type ProbeCallResult struct {
	Tool    string   `json:"tool"`
	IsError bool     `json:"is_error,omitempty"`
	Error   string   `json:"error,omitempty"` // protocol error, or the text of an error result
	Keys    []string `json:"keys,omitempty"`  // top-level keys of structured content
	Bytes   int      `json:"bytes"`           // size of the result, to judge paging
}

// ProbeMCP connects to endpoint (e.g. https://gmailmcp.googleapis.com/mcp/v1)
// with the account's own token, lists its tools and makes the given read
// calls. It never fails: problems go in the report.
func (a *Account) ProbeMCP(ctx context.Context, endpoint string, calls []ProbeCall, describe []string) (r ProbeReport) {
	r = ProbeReport{Account: a.Email, Endpoint: endpoint, Scopes: grantedScopeNames(a)}
	if a.reconnect != nil {
		r.Error = a.reconnect.Error()
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "assistant-gateway-probe", Version: "0"}, nil)
	hc := oauth2.NewClient(ctx, a.ts)
	rec := &errorRecorder{base: hc.Transport}
	hc.Transport = rec
	defer func() { r.HTTPErrors = rec.errs }()
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: hc, MaxRetries: -1, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		r.Error = "connect: " + err.Error()
		return r
	}
	defer cs.Close()
	if init := cs.InitializeResult(); init != nil && init.ServerInfo != nil {
		r.Server = init.ServerInfo.Name + " " + init.ServerInfo.Version
	}
	tl, err := cs.ListTools(ctx, nil)
	if err != nil {
		r.Error = "tools/list: " + err.Error()
		return r
	}
	r.Inputs = map[string][]string{}
	for _, t := range tl.Tools {
		r.Tools = append(r.Tools, t.Name)
		if slices.Contains(describe, t.Name) {
			r.Inputs[t.Name] = inputNames(t.InputSchema)
		}
	}
	for _, c := range calls {
		res := ProbeCallResult{Tool: c.Tool}
		out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: c.Tool, Arguments: c.Args})
		if err != nil {
			res.Error = err.Error()
		} else {
			b, _ := json.Marshal(out)
			res.Bytes = len(b)
			res.IsError = out.IsError
			if out.IsError {
				for _, ct := range out.Content {
					if tc, ok := ct.(*mcp.TextContent); ok {
						res.Error = tc.Text
					}
				}
			}
			if m, ok := out.StructuredContent.(map[string]any); ok {
				for k := range m {
					res.Keys = append(res.Keys, k)
				}
				slices.Sort(res.Keys)
			}
		}
		r.Calls = append(r.Calls, res)
	}
	return r
}

// errorRecorder keeps the body of every non-2xx response (Google puts the
// reason, such as a disabled API or a missing scope, there) and passes the
// response on unchanged.
type errorRecorder struct {
	base http.RoundTripper
	mu   sync.Mutex
	errs []string
}

func (e *errorRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := e.base.RoundTrip(req)
	if err != nil || resp.StatusCode < 300 {
		return resp, err
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(b))
	e.mu.Lock()
	e.errs = append(e.errs, fmt.Sprintf("%s %s: %d %s; www-authenticate=%q", req.Method, req.URL.Path, resp.StatusCode,
		strings.TrimSpace(string(b)), resp.Header.Get("WWW-Authenticate")))
	e.mu.Unlock()
	return resp, nil
}

func grantedScopeNames(a *Account) []string {
	var out []string
	for _, s := range a.granted {
		out = append(out, string(s))
	}
	return out
}

// inputNames lists a JSON schema's property names, marking required ones.
func inputNames(schema any) []string {
	b, _ := json.Marshal(schema)
	var s struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	var out []string
	for k := range s.Properties {
		if slices.Contains(s.Required, k) {
			k += "*"
		}
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
