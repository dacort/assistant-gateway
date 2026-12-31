// Package tools registers the gateway's MCP tools. Every tool goes through
// the same wrapper: resolve the caller, check policy, run, scrub, audit.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/mac"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Deps struct {
	Policy *policy.File
	Audit  *audit.Log
	Google *google.Accounts // nil when Google isn't configured
	GitHub *github.Accounts
	Macs   *mac.Hub // users' own Macs, reached through the helper app
	Logger *slog.Logger
	// Approvals releases withheld items on the owner's say-so; nil disables it.
	Approvals *approval.Store
	PublicURL string

	guard guard
	names map[string]bool // every tool registered through add
}

// caller is who is calling: the gateway user, through which assistant client.
type caller struct {
	UserID     string // "" in single-owner data from before users existed
	UserEmail  string
	ClientID   string
	ClientName string
	Profile    *policy.Profile
	// Protocol and Elicitation are what the client declared, for whoami.
	Protocol    string
	Elicitation []string
}

// callerFrom reads the identity the OAuth server put on the token.
func callerFrom(ti *auth.TokenInfo) caller {
	c := caller{ClientID: "anonymous", ClientName: "anonymous"}
	if ti == nil {
		return c
	}
	c.UserID = ti.UserID
	if v, ok := ti.Extra["client_id"].(string); ok {
		c.ClientID = v
	}
	if v, ok := ti.Extra["client_name"].(string); ok {
		c.ClientName = v
	}
	if v, ok := ti.Extra["user_email"].(string); ok {
		c.UserEmail = v
	}
	return c
}

// List-shaped results use {"items": [...]} so policy truncation and the
// audit item count can find them.
type handler[In any] func(ctx context.Context, c caller, in In) (any, error)

var errDenied = errors.New("denied by gateway policy")

// forAudit is implemented by arguments that can hold something the log must not
// keep, since audit rows can never be deleted.
type forAudit interface{ forAudit() any }

func auditArgs(in any) string {
	if f, ok := in.(forAudit); ok {
		in = f.forAudit()
	}
	return audit.JSON(in)
}

// add registers a read-only tool. Everything goes through addAnnotated.
func add[In any](s *mcp.Server, d *Deps, name, desc string, h handler[In]) {
	addAnnotated(s, d, name, desc, &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}, h)
}

func addAnnotated[In any](s *mcp.Server, d *Deps, name, desc string, ann *mcp.ToolAnnotations, h handler[In]) {
	tool := &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: ann,
	}
	if d.names == nil {
		d.names = map[string]bool{}
	}
	d.names[name] = true
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		var ti *auth.TokenInfo
		if req.Extra != nil {
			ti = req.Extra.TokenInfo
		}
		c := callerFrom(ti)
		c.Protocol = req.ProtocolVersion()
		c.Elicitation = elicitationModes(req.ClientCapabilities())
		c.Profile = d.Policy.ProfileFor(c.ClientID, c.ClientName, c.UserEmail)
		e := audit.Entry{UserID: c.UserID, ClientID: c.ClientID, ClientName: c.ClientName, Profile: c.Profile.Name, Tool: name, Args: auditArgs(in)}
		record := func() {
			e.DurationMS = time.Since(start).Milliseconds()
			if err := d.Audit.Record(e); err != nil {
				// Failing open on audit would defeat its purpose, but a write
				// error here is already after the fact; make it loud instead.
				d.Logger.Error("audit write failed", "err", err, "tool", name, "client", c.ClientID)
			}
		}

		if !c.Profile.Rule(name).Allow {
			e.Decision, e.Reason = "deny", "tool not allowed for profile "+c.Profile.Name
			record()
			return nil, nil, fmt.Errorf("%w: %s is not allowed for this client", errDenied, name)
		}

		raw, err := h(ctx, c, in)
		var ask *needsUser
		if errors.As(err, &ask) {
			r, created, oerr := d.Approvals.Open(ask.Request)
			if oerr != nil {
				e.Decision, e.Reason = "error", "approval store: "+oerr.Error()
				record()
				return nil, nil, errors.New("internal error opening an approval request")
			}
			e.Decision, e.Reason = "approval_required", r.Rule+": "+r.Site+" (request "+r.ID+")"
			record()
			return d.askApproval(req, c, r, created)
		}
		var fromMac *mac.ToolError
		if errors.As(err, &fromMac) {
			// The Mac's wording gets the same masking as its results.
			rep := &policy.Report{Redactions: map[string]int{}}
			err = errors.New(clip(c.Profile.RedactString(fromMac.Message, rep), maxMacError))
			if !rep.Empty() {
				e.Redactions = audit.JSON(rep)
			}
		}
		if err != nil {
			e.Decision, e.Reason = "error", err.Error()
			if errors.Is(err, errDenied) {
				e.Decision = "deny"
			}
			record()
			return nil, nil, err
		}

		maxItems := c.Profile.Rule(name).MaxResults
		cleaned, rep, err := c.Profile.Apply(raw, maxItems, nil)
		released := ""
		if err == nil && rep.RootDropped != "" && rep.RootApprovable && d.Approvals != nil {
			if item := itemKey(rep.Root); item != "" {
				cur, ok, aerr := d.Approvals.Current(c.ClientID, item)
				switch {
				case aerr != nil:
					// Fail closed: the item stays withheld.
					e.Decision, e.Reason = "error", "approval store: "+aerr.Error()
					record()
					return nil, nil, errors.New("internal error checking approvals")
				case ok && cur.Status == approval.Approved:
					// A grant can outlive a deploy now, so lift only what
					// today's policy still allows for this rule.
					cleaned, rep, err = c.Profile.Apply(raw, maxItems, stillLiftable(cur.Lift, c.Profile.Lift(rep.RootDropped)))
					released = cur.ID
					if uerr := d.Approvals.Use(cur.ID); uerr != nil {
						d.Logger.Warn("approval use not counted", "err", uerr, "approval", cur.ID)
					}
				case ok && cur.Status == approval.Denied:
					cleaned["reason"] = "the owner declined to release this item; don't ask again"
				default:
					r, created, oerr := d.Approvals.Open(approval.Request{
						UserID: c.UserID, ClientID: c.ClientID, ClientName: c.ClientName, Tool: name, Item: item,
						Rule: rep.RootDropped, Lift: c.Profile.Lift(rep.RootDropped), Summary: rep.Root,
					})
					if oerr != nil {
						e.Decision, e.Reason = "error", "approval store: "+oerr.Error()
						record()
						return nil, nil, errors.New("internal error opening an approval request")
					}
					e.Decision, e.Reason = "approval_required", rep.RootDropped+" (request "+r.ID+")"
					record()
					return d.askApproval(req, c, r, created)
				}
			}
		}
		if err != nil {
			e.Decision, e.Reason = "error", "policy apply: "+err.Error()
			record()
			return nil, nil, errors.New("internal error applying policy")
		}
		d.guard.saw(c, name, cleaned)
		fit := policy.Fit(cleaned, c.Profile.MaxBytes(name))
		noteWithheld(cleaned, rep)
		b, _ := json.Marshal(cleaned)
		e.ResultB = len(b)
		e.ResultN = countItems(cleaned)
		if !rep.Empty() {
			e.Redactions = audit.JSON(rep)
		}
		if fit.Shortened > 0 || fit.Omitted > 0 {
			e.Reason = fmt.Sprintf("budget: %d fields shortened, %d items omitted", fit.Shortened, fit.Omitted)
		}
		e.Decision = "allow"
		if released != "" {
			e.Reason = strings.TrimPrefix(e.Reason+"; released by owner approval "+released, "; ")
		}
		if rep.RootDropped != "" {
			e.Decision, e.Reason = "withheld", rep.RootDropped
		}
		record()
		return nil, cleaned, nil
	})
}

// maxMacError is plenty for a sentence or two about what went wrong.
const maxMacError = 1000

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "…"
}

// noteWithheld tells the assistant how many results policy left out and why,
// so it can say so instead of guessing the search missed them. Only counts and
// rule names are shared, never anything from the withheld items.
func noteWithheld(m map[string]any, rep *policy.Report) {
	if len(rep.Dropped) == 0 {
		return
	}
	n := 0
	rules := make([]string, 0, len(rep.Dropped))
	for rule, k := range rep.Dropped {
		n += k
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	g, _ := m["_gateway"].(map[string]any)
	if g == nil {
		g = map[string]any{}
		m["_gateway"] = g
	}
	g["withheld"] = rep.Dropped
	note := fmt.Sprintf("%d result(s) withheld by gateway policy (%s). Their contents aren't available; tell the user rather than searching around it.", n, strings.Join(rules, ", "))
	if prev, ok := g["note"].(string); ok && prev != "" {
		note = prev + " " + note
	}
	g["note"] = note
}

func countItems(m map[string]any) int {
	if items, ok := m["items"].([]any); ok {
		return len(items)
	}
	return 1
}

// Connector is one upstream source. It registers its own tools and reports
// its status, as this caller is allowed to see it, for whoami.
type Connector interface {
	Name() string
	Status(ctx context.Context, d *Deps, c caller) map[string]any
	register(s *mcp.Server, d *Deps)
}

// Connectors lists every connector the gateway knows about, configured or not.
func Connectors() []Connector {
	return []Connector{googleConnector{}, githubConnector{}, macConnector{}}
}

func Register(s *mcp.Server, d *Deps) {
	add(s, d, "whoami", "Show which client identity and gateway policy profile this connection is using, and which upstream accounts it can reach.",
		func(ctx context.Context, c caller, _ struct{}) (any, error) {
			allowed := []string{}
			for t, r := range c.Profile.Tools {
				if r.Allow {
					allowed = append(allowed, t)
				}
			}
			sort.Strings(allowed)
			status := map[string]any{}
			for _, k := range Connectors() {
				status[k.Name()] = k.Status(ctx, d, c)
			}
			return map[string]any{
				"user": c.UserEmail, "client_id": c.ClientID, "client_name": c.ClientName, "profile": c.Profile.Name,
				"allowed_tools": allowed, "connectors": status,
				"protocol_version": c.Protocol, "elicitation": c.Elicitation,
			}, nil
		})
	for _, k := range Connectors() {
		k.register(s, d)
	}
}

// page wraps one page of results with the cursor for the next, if any.
func page[T any](items []T, next string) map[string]any {
	out := map[string]any{"items": items}
	if next != "" {
		out["next_cursor"] = next
	}
	return out
}

func pageNum(cursor string) int {
	n, err := strconv.Atoi(cursor)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func parseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("unrecognized date %q (use YYYY-MM-DD or RFC3339)", s)
}
