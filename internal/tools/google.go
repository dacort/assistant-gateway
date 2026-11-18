package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- Gmail ----

type searchMailIn struct {
	Query   string `json:"query,omitempty" jsonschema:"Gmail search query, same syntax as the Gmail search box (e.g. from:alice subject:invoice)"`
	After   string `json:"after,omitempty" jsonschema:"Only threads after this date (YYYY-MM-DD)"`
	Before  string `json:"before,omitempty" jsonschema:"Only threads before this date (YYYY-MM-DD)"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Max threads to return (default 10)"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
	Account string `json:"account,omitempty" jsonschema:"Connected Google account (email address) to use; omit for the default. whoami lists them."`
}

type threadIn struct {
	ThreadID  string `json:"thread_id" jsonschema:"Gmail thread ID from search_mail"`
	MessageID string `json:"message_id,omitempty" jsonschema:"Read just this message in full instead of previews of every message"`
	Offset    int    `json:"offset,omitempty" jsonschema:"With message_id: character offset to continue from (use next_offset)"`
	Account   string `json:"account,omitempty" jsonschema:"The account search_mail returned this thread from; omit for the default"`
}

const (
	previewChars = 1500
	pageChars    = 12000
)

type googleConnector struct{}

func (googleConnector) Name() string { return "google" }

func (googleConnector) Status(ctx context.Context, d *Deps, c caller) map[string]any {
	if d.Google == nil {
		return map[string]any{"configured": false}
	}
	conns, err := d.Google.List(ctx)
	if err != nil {
		return map[string]any{"configured": true, "error": err.Error()}
	}
	accounts := []string{}
	def := ""
	for _, conn := range conns {
		if !c.Profile.GoogleAccountAllowed(conn.Account) {
			continue
		}
		accounts = append(accounts, conn.Account)
		if def == "" {
			def = conn.Account // List puts the default first; else the first allowed one
		}
	}
	out := map[string]any{"configured": true, "accounts": accounts}
	if def != "" {
		out["default_account"] = def
	}
	return out
}

func (googleConnector) register(s *mcp.Server, d *Deps) {
	registerMail(s, d)
	registerCalendar(s, d)
}

// googleAccount picks the account a call runs against. With no account
// named, it's the default account, or the first connected account this
// profile may use if the default is off-limits to it.
func googleAccount(ctx context.Context, d *Deps, c caller, name string) (*google.Account, error) {
	if d.Google == nil {
		return nil, errors.New("google is not configured on this gateway")
	}
	name = strings.TrimSpace(name)
	if name == "" && len(c.Profile.GoogleAccounts) > 0 {
		conns, err := d.Google.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, conn := range conns {
			if c.Profile.GoogleAccountAllowed(conn.Account) {
				name = conn.Account
				break
			}
		}
		if name == "" && len(conns) > 0 {
			return nil, fmt.Errorf("%w: none of the connected Google accounts are allowed for this client", errDenied)
		}
	}
	if name != "" && !c.Profile.GoogleAccountAllowed(name) {
		return nil, fmt.Errorf("%w: Google account %s is not allowed for this client", errDenied, name)
	}
	return d.Google.Account(ctx, name)
}

// accountPage is page() plus the account the results came from.
func accountPage[T any](a *google.Account, items []T, next string) map[string]any {
	out := page(items, next)
	out["account"] = a.Email
	return out
}

func registerMail(s *mcp.Server, d *Deps) {
	add(s, d, "search_mail", "Search one connected Gmail account (the default unless account is given) and return thread summaries (from, subject, date, snippet). Sensitive mail such as password resets and sign-in codes is filtered by the gateway.",
		func(ctx context.Context, c caller, in searchMailIn) (any, error) {
			acct, err := googleAccount(ctx, d, c, in.Account)
			if err != nil {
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
			threads, next, err := acct.SearchMail(ctx, strings.TrimSpace(q), c.Profile.Limit("search_mail", in.Limit, 10), in.Cursor)
			if err != nil {
				return nil, err
			}
			return accountPage(acct, threads, next), nil
		})

	add(s, d, "read_thread", "Read a Gmail thread as plain text. By default returns every message with a short body preview (body_chars is the full length). Pass message_id to read one message in full, and offset=next_offset to continue a long body. Attachments are listed by name but never fetched.",
		func(ctx context.Context, c caller, in threadIn) (any, error) {
			if in.ThreadID == "" {
				return nil, errors.New("thread_id is required")
			}
			acct, err := googleAccount(ctx, d, c, in.Account)
			if err != nil {
				return nil, err
			}
			return acct.ReadThread(ctx, in.ThreadID, google.ThreadView{
				PreviewChars: previewChars, MessageID: in.MessageID, Offset: in.Offset, MaxChars: pageChars,
			})
		})
}

// ---- Calendar ----

type listEventsIn struct {
	Start   string `json:"start" jsonschema:"Range start, RFC3339 or YYYY-MM-DD"`
	End     string `json:"end" jsonschema:"Range end, RFC3339 or YYYY-MM-DD"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Max events (default 25)"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
	Account string `json:"account,omitempty" jsonschema:"Connected Google account (email address) to use; omit for the default. whoami lists them."`
}

type eventIn struct {
	ID      string `json:"id" jsonschema:"Event ID from list_events"`
	Account string `json:"account,omitempty" jsonschema:"The account list_events returned this event from; omit for the default"`
}

func registerCalendar(s *mcp.Server, d *Deps) {
	add(s, d, "list_events", "List events on the primary calendar of one connected Google account (the default unless account is given) between start and end.",
		func(ctx context.Context, c caller, in listEventsIn) (any, error) {
			acct, err := googleAccount(ctx, d, c, in.Account)
			if err != nil {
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
			evs, next, err := acct.ListEvents(ctx, start, end, c.Profile.Limit("list_events", in.Limit, 25), in.Cursor)
			if err != nil {
				return nil, err
			}
			return accountPage(acct, evs, next), nil
		})

	add(s, d, "get_event", "Get one calendar event with description and attendees.",
		func(ctx context.Context, c caller, in eventIn) (any, error) {
			if in.ID == "" {
				return nil, errors.New("id is required")
			}
			acct, err := googleAccount(ctx, d, c, in.Account)
			if err != nil {
				return nil, err
			}
			return acct.GetEvent(ctx, in.ID)
		})
}
