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
	Tool  string
	Label string // tells apart calls to the same tool
	Args  map[string]any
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
	// Approvals lists the confirmation forms Google sent (on /mcp/v1) and
	// what was answered, without the form's message.
	Approvals []ProbeApproval `json:"approvals,omitempty"`
}

// ProbeApproval is one form elicitation from a Workspace MCP server.
type ProbeApproval struct {
	Mode    string              `json:"mode"`
	Choices map[string][]string `json:"choices,omitempty"` // field → enum values offered
	Action  string              `json:"action"`            // accept, decline, cancel
	Answer  map[string]any      `json:"answer,omitempty"`
}

// Elicit answers a server's elicitation, e.g. by asking the operator.
type Elicit func(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error)

// clientCapabilitiesMeta declares form elicitation on each request, as
// Google's /mcp/v1 asks ("include _meta inside params on every tools/list
// and tools/call request").
func clientCapabilitiesMeta() mcp.Meta {
	return mcp.Meta{mcp.MetaKeyClientCapabilities: map[string]any{"elicitation": map[string]any{"form": map[string]any{}}}}
}

// EnumChoices returns each top-level property of a form schema that offers
// fixed values, with those values and their labels (enumNames) if given.
func EnumChoices(schema any) map[string][][2]string {
	b, _ := json.Marshal(schema)
	var s struct {
		Properties map[string]struct {
			Enum      []any    `json:"enum"`
			EnumNames []string `json:"enumNames"`
			OneOf     []struct {
				Const any    `json:"const"`
				Title string `json:"title"`
			} `json:"oneOf"`
		} `json:"properties"`
	}
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	out := map[string][][2]string{}
	for k, p := range s.Properties {
		for i, e := range p.Enum {
			label := ""
			if i < len(p.EnumNames) {
				label = p.EnumNames[i]
			}
			out[k] = append(out[k], [2]string{fmt.Sprint(e), label})
		}
		for _, o := range p.OneOf {
			out[k] = append(out[k], [2]string{fmt.Sprint(o.Const), o.Title})
		}
	}
	return out
}

type ProbeCallResult struct {
	Tool    string   `json:"tool"`
	IsError bool     `json:"is_error,omitempty"`
	Error   string   `json:"error,omitempty"` // protocol error, or the text of an error result
	Keys    []string `json:"keys,omitempty"`  // top-level keys of structured content
	// Omitted is Google's omittedContent note, which says what it left out
	// of a result (and why); it is cut short in case it quotes content.
	Omitted string `json:"omitted,omitempty"`
	// Counts is the length of each list in the structured content, so we
	// can compare what came back with what was withheld.
	Counts map[string]int `json:"counts,omitempty"`
	Bytes  int            `json:"bytes"` // size of the result, to judge paging
}

// ProbeMCP connects to endpoint (e.g. https://gmailmcp.googleapis.com/mcp/v1)
// with the account's own token, lists its tools and makes the given read
// calls. It never fails: problems go in the report.
//
// With elicit set, the client declares form elicitation (needed on /mcp/v1,
// where Google asks the user to approve calls) and elicit answers each form.
func (a *Account) ProbeMCP(ctx context.Context, endpoint string, calls []ProbeCall, describe []string, elicit Elicit) (r ProbeReport) {
	r = ProbeReport{Account: a.Email, Endpoint: endpoint, Scopes: grantedScopeNames(a)}
	if a.reconnect != nil {
		r.Error = a.reconnect.Error()
		return r
	}
	timeout := 45 * time.Second
	var opts *mcp.ClientOptions
	var meta mcp.Meta
	if elicit != nil {
		timeout = 10 * time.Minute // a person is answering
		meta = clientCapabilitiesMeta()
		opts = &mcp.ClientOptions{ElicitationHandler: func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			ap := ProbeApproval{Mode: req.Params.Mode, Choices: map[string][]string{}}
			for k, cs := range EnumChoices(req.Params.RequestedSchema) {
				for _, c := range cs {
					ap.Choices[k] = append(ap.Choices[k], c[0])
				}
			}
			res, err := elicit(ctx, req.Params)
			if err != nil {
				return nil, err
			}
			ap.Action, ap.Answer = res.Action, res.Content
			r.Approvals = append(r.Approvals, ap)
			return res, nil
		}}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "assistant-gateway-probe", Version: "0"}, opts)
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
	tl, err := cs.ListTools(ctx, &mcp.ListToolsParams{Meta: meta})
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
		res := ProbeCallResult{Tool: strings.TrimSpace(c.Tool + " " + c.Label)}
		out, err := cs.CallTool(ctx, &mcp.CallToolParams{Meta: meta, Name: c.Tool, Arguments: c.Args})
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
				for k, v := range m {
					res.Keys = append(res.Keys, k)
					if l, ok := v.([]any); ok {
						if res.Counts == nil {
							res.Counts = map[string]int{}
						}
						res.Counts[k] = len(l)
					}
				}
				slices.Sort(res.Keys)
				if o, ok := m["omittedContent"]; ok {
					b, _ := json.Marshal(o)
					res.Omitted = ends(string(b), 300, 0)
				}
			}
		}
		r.Calls = append(r.Calls, res)
	}
	return r
}

// errorRecorder notes every non-2xx response: status, response headers,
// the MCP request headers we sent, and the start and end of the body (Google
// puts reasons such as a disabled API or a missing scope there).
//
// Google's Workspace MCP servers send JSON-RPC results under 4xx statuses:
// a full tools/list under 403 when the MCP API isn't enabled in the project,
// and tool error results (isError) under 400. The MCP client drops any
// non-2xx response, so the probe passes such a response on as 200 (and says
// so) to see the result.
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
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(b))
	note := fmt.Sprintf("%s %s: %d; sent %s; headers %s; body %s", req.Method, req.URL.Path, resp.StatusCode,
		mcpHeaders(req.Header), responseHeaders(resp.Header), ends(strings.TrimSpace(string(b)), 400, 800))
	var rpc struct {
		Result json.RawMessage `json:"result"`
	}
	if resp.StatusCode < 500 && json.Unmarshal(b, &rpc) == nil && len(rpc.Result) > 0 {
		resp.StatusCode, resp.Status = http.StatusOK, "200 OK"
		note += " (carried a JSON-RPC result, so the probe used it as 200)"
	}
	e.mu.Lock()
	e.errs = append(e.errs, note)
	e.mu.Unlock()
	return resp, nil
}

// mcpHeaders shows the MCP-specific request headers, which change after
// initialize (protocol version, session ID).
func mcpHeaders(h http.Header) string {
	var out []string
	for k, v := range h {
		if strings.HasPrefix(strings.ToLower(k), "mcp-") || k == "Accept" || k == "Content-Type" {
			out = append(out, k+"="+strings.Join(v, ","))
		}
	}
	slices.Sort(out)
	return "[" + strings.Join(out, " ") + "]"
}

// responseHeaders shows response headers except cookies.
func responseHeaders(h http.Header) string {
	var out []string
	for k, v := range h {
		if k == "Set-Cookie" {
			continue
		}
		out = append(out, k+"="+strings.Join(v, ","))
	}
	slices.Sort(out)
	return "[" + strings.Join(out, " ") + "]"
}

// ends keeps the first head and last tail bytes of s.
func ends(s string, head, tail int) string {
	if len(s) <= head+tail {
		return s
	}
	return s[:head] + fmt.Sprintf(" …(%d bytes)… ", len(s)-head-tail) + s[len(s)-tail:]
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
		Properties map[string]struct {
			Enum  []any `json:"enum"`
			Items struct {
				Enum []any `json:"enum"`
			} `json:"items"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	var out []string
	for k, p := range s.Properties {
		name := k
		if slices.Contains(s.Required, k) {
			name += "*"
		}
		if e := append(p.Enum, p.Items.Enum...); len(e) > 0 {
			name += "=" + strings.Trim(fmt.Sprint(e), "[]")
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
