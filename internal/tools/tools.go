// Package tools registers the gateway's MCP tools. Every tool goes through
// the same wrapper: resolve the caller, check policy, run, scrub, audit.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Deps struct {
	Policy *policy.File
	Audit  *audit.Log
	Google *google.Client // nil when Google isn't configured
	GitHub *github.Client
	Logger *slog.Logger
}

type caller struct {
	ClientID   string
	ClientName string
	Profile    *policy.Profile
}

// List-shaped results use {"items": [...]} so policy truncation and the
// audit item count can find them.
type handler[In any] func(ctx context.Context, c caller, in In) (any, error)

var errDenied = errors.New("denied by gateway policy")

func add[In any](s *mcp.Server, d *Deps, name, desc string, h handler[In]) {
	tool := &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		c := caller{ClientID: "anonymous", ClientName: "anonymous"}
		if req.Extra != nil && req.Extra.TokenInfo != nil {
			c.ClientID = req.Extra.TokenInfo.UserID
			if n, ok := req.Extra.TokenInfo.Extra["client_name"].(string); ok {
				c.ClientName = n
			}
		}
		c.Profile = d.Policy.ProfileFor(c.ClientID, c.ClientName)
		e := audit.Entry{ClientID: c.ClientID, ClientName: c.ClientName, Profile: c.Profile.Name, Tool: name, Args: audit.JSON(in)}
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
		if err != nil {
			e.Decision, e.Reason = "error", err.Error()
			if errors.Is(err, errDenied) {
				e.Decision = "deny"
			}
			record()
			return nil, nil, err
		}

		cleaned, rep, err := c.Profile.Apply(raw, c.Profile.Rule(name).MaxResults)
		if err != nil {
			e.Decision, e.Reason = "error", "policy apply: "+err.Error()
			record()
			return nil, nil, errors.New("internal error applying policy")
		}
		fit := policy.Fit(cleaned, c.Profile.MaxBytes(name))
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
		if rep.RootDropped != "" {
			e.Decision, e.Reason = "withheld", rep.RootDropped
		}
		record()
		return nil, cleaned, nil
	})
}

func countItems(m map[string]any) int {
	if items, ok := m["items"].([]any); ok {
		return len(items)
	}
	return 1
}

func Register(s *mcp.Server, d *Deps) {
	add(s, d, "whoami", "Show which client identity and gateway policy profile this connection is using. Handy for testing.",
		func(ctx context.Context, c caller, _ struct{}) (any, error) {
			allowed := []string{}
			for t, r := range c.Profile.Tools {
				if r.Allow {
					allowed = append(allowed, t)
				}
			}
			return map[string]any{
				"client_id": c.ClientID, "client_name": c.ClientName, "profile": c.Profile.Name,
				"allowed_tools": allowed, "google_connected": d.Google != nil && d.Google.Connected(),
				"github_configured": d.GitHub.Configured(),
			}, nil
		})

	registerMail(s, d)
	registerCalendar(s, d)
	registerGitHub(s, d)
}

// ---- Gmail ----

type searchMailIn struct {
	Query  string `json:"query,omitempty" jsonschema:"Gmail search query, same syntax as the Gmail search box (e.g. from:alice subject:invoice)"`
	After  string `json:"after,omitempty" jsonschema:"Only threads after this date (YYYY-MM-DD)"`
	Before string `json:"before,omitempty" jsonschema:"Only threads before this date (YYYY-MM-DD)"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max threads to return (default 10)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type threadIn struct {
	ThreadID  string `json:"thread_id" jsonschema:"Gmail thread ID from search_mail"`
	MessageID string `json:"message_id,omitempty" jsonschema:"Read just this message in full instead of previews of every message"`
	Offset    int    `json:"offset,omitempty" jsonschema:"With message_id: character offset to continue from (use next_offset)"`
}

const (
	previewChars = 1500
	pageChars    = 12000
)

func needGoogle(d *Deps) error {
	if d.Google == nil {
		return errors.New("google is not configured on this gateway")
	}
	return nil
}

func registerMail(s *mcp.Server, d *Deps) {
	add(s, d, "search_mail", "Search Gmail and return thread summaries (from, subject, date, snippet). Sensitive mail such as password resets and sign-in codes is filtered by the gateway.",
		func(ctx context.Context, c caller, in searchMailIn) (any, error) {
			if err := needGoogle(d); err != nil {
				return nil, err
			}
			q := strings.TrimSpace(in.Query)
			for _, part := range []struct{ op, val string }{{"after", in.After}, {"before", in.Before}} {
				if part.val == "" {
					continue
				}
				t, err := parseDate(part.val)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", part.op, err)
				}
				q += fmt.Sprintf(" %s:%s", part.op, t.Format("2006/01/02"))
			}
			if days := c.Profile.Rule("search_mail").MaxLookbackDays; days > 0 {
				q += fmt.Sprintf(" newer_than:%dd", days)
			}
			threads, next, err := d.Google.SearchMail(ctx, strings.TrimSpace(q), c.Profile.Limit("search_mail", in.Limit, 10), in.Cursor)
			if err != nil {
				return nil, err
			}
			return page(threads, next), nil
		})

	add(s, d, "read_thread", "Read a Gmail thread as plain text. By default returns every message with a short body preview (body_chars is the full length). Pass message_id to read one message in full, and offset=next_offset to continue a long body. Attachments are listed by name but never fetched.",
		func(ctx context.Context, c caller, in threadIn) (any, error) {
			if err := needGoogle(d); err != nil {
				return nil, err
			}
			if in.ThreadID == "" {
				return nil, errors.New("thread_id is required")
			}
			return d.Google.ReadThread(ctx, in.ThreadID, google.ThreadView{
				PreviewChars: previewChars, MessageID: in.MessageID, Offset: in.Offset, MaxChars: pageChars,
			})
		})
}

// ---- Calendar ----

type listEventsIn struct {
	Start  string `json:"start" jsonschema:"Range start, RFC3339 or YYYY-MM-DD"`
	End    string `json:"end" jsonschema:"Range end, RFC3339 or YYYY-MM-DD"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max events (default 25)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type eventIn struct {
	ID string `json:"id" jsonschema:"Event ID from list_events"`
}

func registerCalendar(s *mcp.Server, d *Deps) {
	add(s, d, "list_events", "List events on the primary Google Calendar between start and end.",
		func(ctx context.Context, c caller, in listEventsIn) (any, error) {
			if err := needGoogle(d); err != nil {
				return nil, err
			}
			start, err := parseDate(in.Start)
			if err != nil {
				return nil, fmt.Errorf("start: %w", err)
			}
			end, err := parseDate(in.End)
			if err != nil {
				return nil, fmt.Errorf("end: %w", err)
			}
			if days := c.Profile.Rule("list_events").MaxLookbackDays; days > 0 {
				if floor := time.Now().AddDate(0, 0, -days); start.Before(floor) {
					start = floor
				}
			}
			if !end.After(start) {
				return nil, errors.New("end must be after start")
			}
			evs, next, err := d.Google.ListEvents(ctx, start, end, c.Profile.Limit("list_events", in.Limit, 25), in.Cursor)
			if err != nil {
				return nil, err
			}
			return page(evs, next), nil
		})

	add(s, d, "get_event", "Get one calendar event with description and attendees.",
		func(ctx context.Context, c caller, in eventIn) (any, error) {
			if err := needGoogle(d); err != nil {
				return nil, err
			}
			if in.ID == "" {
				return nil, errors.New("id is required")
			}
			return d.Google.GetEvent(ctx, in.ID)
		})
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

// ---- GitHub ----

type searchIn struct {
	Query  string `json:"query" jsonschema:"GitHub search query"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max results per page"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type repoListIn struct {
	Repo   string `json:"repo" jsonschema:"owner/name"`
	State  string `json:"state,omitempty" jsonschema:"open (default), closed, or all"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max results per page"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type prFileIn struct {
	Repo   string `json:"repo" jsonschema:"owner/name"`
	Number int    `json:"number" jsonschema:"PR number"`
	Path   string `json:"path" jsonschema:"Changed file path, as listed by read_pr"`
}

type repoNumIn struct {
	Repo   string `json:"repo" jsonschema:"owner/name"`
	Number int    `json:"number" jsonschema:"Issue or PR number"`
}

type repoFileIn struct {
	Repo      string `json:"repo" jsonschema:"owner/name"`
	Path      string `json:"path" jsonschema:"File or directory path in the repo"`
	Ref       string `json:"ref,omitempty" jsonschema:"Branch, tag or commit (default branch if empty)"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"First line to return, 1-based (use next_start_line to continue)"`
	MaxLines  int    `json:"max_lines,omitempty" jsonschema:"Lines to return (default 300)"`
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

func checkRepo(c caller, repo string) error {
	if !github.ValidRepo(repo) {
		return fmt.Errorf("repo must look like owner/name, got %q", repo)
	}
	if !c.Profile.GitHubOwnerAllowed(repo) {
		return fmt.Errorf("%w: repos owned by %s are outside this profile", errDenied, strings.Split(repo, "/")[0])
	}
	return nil
}

// scopeQuery pins GitHub searches to the allowed owners, and the results are
// filtered again afterwards in case the query tried to widen itself.
func scopeQuery(c caller, q string) string {
	for _, o := range c.Profile.GitHubOwners {
		q += " user:" + o
	}
	return strings.TrimSpace(q)
}

func registerGitHub(s *mcp.Server, d *Deps) {
	add(s, d, "search_repos", "Search GitHub repositories visible to the gateway's token.",
		func(ctx context.Context, c caller, in searchIn) (any, error) {
			limit, pg := c.Profile.Limit("search_repos", in.Limit, 10), pageNum(in.Cursor)
			repos, err := d.GitHub.SearchRepos(ctx, scopeQuery(c, in.Query), limit, pg)
			if err != nil {
				return nil, err
			}
			next := github.NextPage(pg, len(repos), limit)
			out := repos[:0]
			for _, r := range repos {
				if c.Profile.GitHubOwnerAllowed(r.FullName) {
					out = append(out, r)
				}
			}
			return page(out, next), nil
		})

	add(s, d, "list_issues", "List issues (not PRs) in a repository.",
		func(ctx context.Context, c caller, in repoListIn) (any, error) {
			if err := checkRepo(c, in.Repo); err != nil {
				return nil, err
			}
			limit, pg := c.Profile.Limit("list_issues", in.Limit, 20), pageNum(in.Cursor)
			is, raw, err := d.GitHub.ListIssues(ctx, in.Repo, in.State, limit, pg)
			if err != nil {
				return nil, err
			}
			return page(is, github.NextPage(pg, raw, limit)), nil
		})

	add(s, d, "read_issue", "Read an issue with its comment thread.",
		func(ctx context.Context, c caller, in repoNumIn) (any, error) {
			if err := checkRepo(c, in.Repo); err != nil {
				return nil, err
			}
			return d.GitHub.ReadIssue(ctx, in.Repo, in.Number)
		})

	add(s, d, "list_prs", "List pull requests in a repository, most recently updated first.",
		func(ctx context.Context, c caller, in repoListIn) (any, error) {
			if err := checkRepo(c, in.Repo); err != nil {
				return nil, err
			}
			limit, pg := c.Profile.Limit("list_prs", in.Limit, 20), pageNum(in.Cursor)
			prs, err := d.GitHub.ListPRs(ctx, in.Repo, in.State, limit, pg)
			if err != nil {
				return nil, err
			}
			return page(prs, github.NextPage(pg, len(prs), limit)), nil
		})

	add(s, d, "read_pr", "Read a pull request: description, changed files with line counts, and comments. Diffs are not included; use read_pr_file for the files you care about.",
		func(ctx context.Context, c caller, in repoNumIn) (any, error) {
			if err := checkRepo(c, in.Repo); err != nil {
				return nil, err
			}
			return d.GitHub.ReadPR(ctx, in.Repo, in.Number)
		})

	add(s, d, "read_pr_file", "Read the diff for one changed file in a pull request.",
		func(ctx context.Context, c caller, in prFileIn) (any, error) {
			if err := checkRepo(c, in.Repo); err != nil {
				return nil, err
			}
			return d.GitHub.ReadPRPatch(ctx, in.Repo, in.Number, in.Path)
		})

	add(s, d, "read_repo_file", "Read a file (or list a directory) from a GitHub repository. Files come back in line windows (default 300 lines); pass start_line=next_start_line to continue.",
		func(ctx context.Context, c caller, in repoFileIn) (any, error) {
			if err := checkRepo(c, in.Repo); err != nil {
				return nil, err
			}
			maxLines := in.MaxLines
			if maxLines <= 0 || maxLines > 1000 {
				maxLines = 300
			}
			return d.GitHub.ReadFile(ctx, in.Repo, in.Path, in.Ref, in.StartLine, maxLines)
		})

	add(s, d, "search_code", "Search code across GitHub repositories visible to the gateway's token.",
		func(ctx context.Context, c caller, in searchIn) (any, error) {
			limit, pg := c.Profile.Limit("search_code", in.Limit, 10), pageNum(in.Cursor)
			hits, err := d.GitHub.SearchCode(ctx, scopeQuery(c, in.Query), limit, pg)
			if err != nil {
				return nil, err
			}
			next := github.NextPage(pg, len(hits), limit)
			out := hits[:0]
			for _, h := range hits {
				if c.Profile.GitHubOwnerAllowed(h.Repo) {
					out = append(out, h)
				}
			}
			return page(out, next), nil
		})
}
