package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- Gmail ----

type searchMailIn struct {
	Query   string `json:"query,omitempty" jsonschema:"Gmail search query, same syntax as the Gmail search box (e.g. from:alice subject:invoice)"`
	After   string `json:"after,omitempty" jsonschema:"Only threads after this date (YYYY-MM-DD)"`
	Before  string `json:"before,omitempty" jsonschema:"Only threads before this date (YYYY-MM-DD)"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Max threads to return across all accounts (default 10)"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
	Account string `json:"account,omitempty" jsonschema:"Connected Google account (email address) to search; omit to search every connected account. whoami lists them."`
}

type threadIn struct {
	ThreadID  string `json:"thread_id" jsonschema:"Gmail thread ID from search_mail"`
	MessageID string `json:"message_id,omitempty" jsonschema:"Read just this message in full instead of previews of every message"`
	Offset    int    `json:"offset,omitempty" jsonschema:"With message_id: character offset to continue from (use next_offset)"`
	Account   string `json:"account,omitempty" jsonschema:"The account field from search_mail; saves a lookup across accounts"`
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
	accts, err := allowedAccounts(ctx, d, c)
	if err != nil && !errors.Is(err, google.ErrNotConnected) && !errors.Is(err, errDenied) {
		return map[string]any{"configured": true, "error": err.Error()}
	}
	list := []map[string]any{}
	for _, a := range accts {
		e := map[string]any{"email": a.Email}
		if a.Name != "" {
			e["name"] = a.Name
		}
		if a.NeedsReconnect() {
			e["needs_reconnect"] = true
		}
		access := []string{}
		for _, svc := range a.Granted() {
			access = append(access, string(svc))
		}
		e["access"] = access
		var missing []string
		for _, svc := range google.Services {
			if !a.Can(svc) {
				missing = append(missing, string(svc))
			}
		}
		if len(missing) > 0 {
			e["not_allowed"] = missing
		}
		list = append(list, e)
	}
	out := map[string]any{"configured": true, "accounts": list}
	if len(accts) > 0 {
		out["default_account"] = accts[0].Email
	}
	return out
}

func (googleConnector) register(s *mcp.Server, d *Deps) {
	registerMail(s, d)
	registerCalendar(s, d)
}

// allowedAccounts returns the connected accounts this profile may use,
// default first.
func allowedAccounts(ctx context.Context, d *Deps, c caller) ([]*google.Account, error) {
	if d.Google == nil {
		return nil, errors.New("google is not configured on this gateway")
	}
	conns, err := d.Google.List(ctx, c.UserID)
	if err != nil {
		return nil, err
	}
	if len(conns) == 0 {
		return nil, google.ErrNotConnected
	}
	var out []*google.Account
	for _, conn := range conns {
		if !c.Profile.GoogleAccountAllowed(conn.Account) {
			continue
		}
		a, err := d.Google.Account(ctx, c.UserID, conn.Account)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: none of the connected Google accounts are allowed for this client", errDenied)
	}
	return out, nil
}

// pickAccounts resolves the optional account argument: one named account,
// or every allowed one.
func pickAccounts(ctx context.Context, d *Deps, c caller, name string) ([]*google.Account, error) {
	accts, err := allowedAccounts(ctx, d, c)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return accts, nil
	}
	for _, a := range accts {
		if strings.EqualFold(a.Email, name) {
			return []*google.Account{a}, nil
		}
	}
	// The same message whether the account is unknown or off-limits, so a
	// client can't probe for addresses its profile doesn't cover.
	return nil, fmt.Errorf("%w: Google account %s is not available to this client; use one of: %s", errDenied, name, emails(accts))
}

// forService keeps the accounts that granted svc. The others are returned
// in skipped (address → note) so a fan-out can say why an account is
// missing from the results. If no account granted it, the error says so:
// for a single account it is that account's ScopeError, which tells the
// user how to add the service.
func forService(accts []*google.Account, svc google.Service) (can []*google.Account, skipped map[string]string, err error) {
	skipped = map[string]string{}
	var first error
	for _, a := range accts {
		if a.Can(svc) {
			can = append(can, a)
			continue
		}
		if first == nil {
			first = a.Need(svc)
		}
		skipped[a.Email] = fmt.Sprintf("scope_not_granted: this account hasn't allowed %s access; the user can add it on the gateway's account page", svc.Label())
	}
	if len(can) == 0 {
		if len(accts) == 1 {
			return nil, nil, first
		}
		return nil, nil, fmt.Errorf("%w: none of the connected Google accounts (%s) has allowed %s access; the user can add it on the gateway's account page",
			google.ErrNotGranted, emails(accts), svc.Label())
	}
	return can, skipped, nil
}

func emails(accts []*google.Account) string {
	var s []string
	for _, a := range accts {
		s = append(s, a.Email)
	}
	return strings.Join(s, ", ")
}

// The cursor holds each account's own page token, so paging continues every
// account where it left off. Accounts with no more pages drop out of it.
func encodeCursor(tokens map[string]string) string {
	if len(tokens) == 0 {
		return ""
	}
	b, _ := json.Marshal(tokens)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(cursor string) (map[string]string, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	tokens := map[string]string{}
	if err == nil {
		err = json.Unmarshal(b, &tokens)
	}
	if err != nil {
		return nil, errors.New("invalid cursor; repeat the call without one")
	}
	return tokens, nil
}

type fetchPage[T any] func(ctx context.Context, a *google.Account, limit int, token string) ([]T, string, error)

// fanOut fetches one page from each account in parallel, splitting limit
// between them so the total stays within the profile's max_results (Apply
// would otherwise cut items the cursor has already moved past). An account
// that fails is reported in failed instead of failing the call.
func fanOut[T any](ctx context.Context, accts []*google.Account, limit int, cursor string, fetch fetchPage[T]) (items []T, next string, failed map[string]string, err error) {
	tokens := map[string]string{}
	if cursor != "" {
		if tokens, err = decodeCursor(cursor); err != nil {
			return nil, "", nil, err
		}
		var kept []*google.Account
		for _, a := range accts {
			if _, ok := tokens[a.Email]; ok {
				kept = append(kept, a)
			}
		}
		if accts = kept; len(accts) == 0 {
			return []T{}, "", nil, nil
		}
	}
	per := max(1, limit/len(accts))
	type result struct {
		items []T
		next  string
		err   error
	}
	results := make([]result, len(accts))
	var wg sync.WaitGroup
	for i, a := range accts {
		wg.Go(func() {
			items, next, err := fetch(ctx, a, per, tokens[a.Email])
			results[i] = result{items, next, err}
		})
	}
	wg.Wait()

	items, nextTokens, failed := []T{}, map[string]string{}, map[string]string{}
	for i, r := range results {
		email := accts[i].Email
		if r.err != nil {
			failed[email] = r.err.Error()
			continue
		}
		items = append(items, r.items...)
		if r.next != "" {
			nextTokens[email] = r.next
		}
	}
	if len(failed) == len(accts) {
		if len(accts) == 1 {
			return nil, "", nil, results[0].err
		}
		errs := make([]error, len(results))
		for i, r := range results {
			errs[i] = accountErr(accts[i].Email, r.err)
		}
		return nil, "", nil, errors.Join(errs...)
	}
	return items, encodeCursor(nextTokens), failed, nil
}

// accountErr names the account an error came from, unless the error
// already does.
func accountErr(email string, err error) error {
	if errors.Is(err, google.ErrNeedsReconnect) {
		return err
	}
	return fmt.Errorf("%s: %w", email, err)
}

// withSkipped adds accounts left out for lacking the service to the
// per-account errors, on the first page only so later pages don't repeat it.
func withSkipped(failed, skipped map[string]string, cursor string) map[string]string {
	if cursor != "" || len(skipped) == 0 {
		return failed
	}
	if failed == nil {
		failed = map[string]string{}
	}
	for k, v := range skipped {
		failed[k] = v
	}
	return failed
}

func multiPage[T any](items []T, next string, failed map[string]string) map[string]any {
	out := page(items, next)
	if len(failed) > 0 {
		out["account_errors"] = failed
	}
	return out
}

// sortByTime interleaves results from several accounts. Unparseable times
// sort last.
func sortByTime[T any](items []T, when func(T) string, newestFirst bool) {
	key := func(i int) time.Time {
		s := when(items[i])
		if t, err := mail.ParseDate(s); err == nil {
			return t
		}
		t, _ := parseDate(s)
		return t
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := key(i), key(j)
		switch {
		case a.IsZero() || b.IsZero():
			return !a.IsZero() && b.IsZero()
		case newestFirst:
			return a.After(b)
		default:
			return a.Before(b)
		}
	})
}

// findByID looks an ID up in each candidate account, default first, until
// one has it. Assistants often drop the optional account argument, and Gmail
// and Calendar IDs belong to a single mailbox, so the first hit is the owner.
func findByID[T any](ctx context.Context, accts []*google.Account, get func(context.Context, *google.Account) (T, error)) (T, error) {
	var zero T
	var errs []error
	for _, a := range accts {
		v, err := get(ctx, a)
		if err == nil {
			return v, nil
		}
		if !google.IsNotFound(err) {
			errs = append(errs, accountErr(a.Email, err))
		}
	}
	if len(accts) == 1 && len(errs) == 1 {
		if errors.Is(errs[0], google.ErrNeedsReconnect) {
			return zero, errs[0]
		}
		return zero, errors.Unwrap(errs[0])
	}
	if len(errs) > 0 {
		return zero, fmt.Errorf("not found, and some accounts failed: %w", errors.Join(errs...))
	}
	return zero, fmt.Errorf("not found in %s", emails(accts))
}

// limitLookback ANDs the profile's lookback onto a Gmail query. The query is
// wrapped in parentheses so an OR in it can't escape the limit, and queries
// whose parentheses, braces or quotes don't balance are refused, since those
// could close the group early or swallow the limit into a phrase.
func limitLookback(q string, days int) (string, error) {
	if days <= 0 {
		return q, nil
	}
	if q == "" {
		return fmt.Sprintf("newer_than:%dd", days), nil
	}
	var stack []rune
	quoted := false
	for _, r := range q {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '(' || r == '{':
			stack = append(stack, r)
		case r == ')' || r == '}':
			open := '('
			if r == '}' {
				open = '{'
			}
			if len(stack) == 0 || stack[len(stack)-1] != open {
				return "", errors.New("query has unbalanced parentheses or braces")
			}
			stack = stack[:len(stack)-1]
		}
	}
	if quoted || len(stack) > 0 {
		return "", errors.New("query has an unclosed quote, parenthesis or brace")
	}
	return fmt.Sprintf("(%s) newer_than:%dd", q, days), nil
}

func registerMail(s *mcp.Server, d *Deps) {
	add(s, d, "search_mail", "Search Gmail across the connected Google accounts (or one, with account) and return thread summaries (account, from, subject, date, snippet, link to open it in Gmail), newest first. Snippets are short; read_thread has the text. Sensitive mail is filtered by the gateway: sign-in codes and security alerts appear as withheld stubs, and _gateway.withheld counts what was left out entirely.",
		func(ctx context.Context, c caller, in searchMailIn) (any, error) {
			accts, err := pickAccounts(ctx, d, c, in.Account)
			if err != nil {
				return nil, err
			}
			accts, skipped, err := forService(accts, google.Gmail)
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
			q, err = limitLookback(strings.TrimSpace(q), c.Profile.Rule("search_mail").MaxLookbackDays)
			if err != nil {
				return nil, err
			}
			threads, next, failed, err := fanOut(ctx, accts, c.Profile.Limit("search_mail", in.Limit, 10), in.Cursor,
				func(ctx context.Context, a *google.Account, limit int, token string) ([]google.ThreadSummary, string, error) {
					return a.SearchMail(ctx, q, limit, token)
				})
			if err != nil {
				return nil, err
			}
			if len(accts) > 1 {
				sortByTime(threads, func(t google.ThreadSummary) string { return t.Date }, true)
			}
			return multiPage(threads, next, withSkipped(failed, skipped, in.Cursor)), nil
		})

	add(s, d, "read_thread", "Read a Gmail thread as plain text. Without message_id, returns every message with a body preview of at most 1,500 characters; body_chars is each body's full length. To read a whole message, call again with its message_id, then keep calling with offset=next_offset until next_offset is absent. Attachments are listed by name but never fetched.",
		func(ctx context.Context, c caller, in threadIn) (any, error) {
			if in.ThreadID == "" {
				return nil, errors.New("thread_id is required")
			}
			accts, err := pickAccounts(ctx, d, c, in.Account)
			if err != nil {
				return nil, err
			}
			accts, _, err = forService(accts, google.Gmail)
			if err != nil {
				return nil, err
			}
			return findByID(ctx, accts, func(ctx context.Context, a *google.Account) (*google.Thread, error) {
				return a.ReadThread(ctx, in.ThreadID, google.ThreadView{
					PreviewChars: previewChars, MessageID: in.MessageID, Offset: in.Offset, MaxChars: pageChars,
				})
			})
		})
}

// ---- Calendar ----

type listEventsIn struct {
	Start   string `json:"start" jsonschema:"Range start, RFC3339 or YYYY-MM-DD"`
	End     string `json:"end" jsonschema:"Range end, RFC3339 or YYYY-MM-DD"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Max events across all accounts (default 25)"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
	Account string `json:"account,omitempty" jsonschema:"Connected Google account (email address) to list; omit for every connected account. whoami lists them."`
}

type eventIn struct {
	ID      string `json:"id" jsonschema:"Event ID from list_events"`
	Account string `json:"account,omitempty" jsonschema:"The account field from list_events; saves a lookup across accounts"`
}

func registerCalendar(s *mcp.Server, d *Deps) {
	add(s, d, "list_events", "List events between start and end on the primary calendar of each connected Google account (or one, with account), in start order. Each event names its account.",
		func(ctx context.Context, c caller, in listEventsIn) (any, error) {
			accts, err := pickAccounts(ctx, d, c, in.Account)
			if err != nil {
				return nil, err
			}
			accts, skipped, err := forService(accts, google.Calendar)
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
			evs, next, failed, err := fanOut(ctx, accts, c.Profile.Limit("list_events", in.Limit, 25), in.Cursor,
				func(ctx context.Context, a *google.Account, limit int, token string) ([]google.Event, string, error) {
					return a.ListEvents(ctx, start, end, limit, token)
				})
			if err != nil {
				return nil, err
			}
			if len(accts) > 1 {
				sortByTime(evs, func(e google.Event) string { return e.Start }, false)
			}
			return multiPage(evs, next, withSkipped(failed, skipped, in.Cursor)), nil
		})

	add(s, d, "get_event", "Get one calendar event with description and attendees.",
		func(ctx context.Context, c caller, in eventIn) (any, error) {
			if in.ID == "" {
				return nil, errors.New("id is required")
			}
			accts, err := pickAccounts(ctx, d, c, in.Account)
			if err != nil {
				return nil, err
			}
			accts, _, err = forService(accts, google.Calendar)
			if err != nil {
				return nil, err
			}
			return findByID(ctx, accts, func(ctx context.Context, a *google.Account) (*google.Event, error) {
				return a.GetEvent(ctx, in.ID)
			})
		})
}
