package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/dacort/assistant-gateway/internal/web"
)

const (
	activityPage = 50
	exportLimit  = 100000
)

var ranges = []web.Option{{Value: "24h", Label: "Last 24 hours"}, {Value: "7d", Label: "Last 7 days"}, {Value: "30d", Label: "Last 30 days"}, {Value: "all", Label: "All time"}}

var results = []web.Option{{Value: "", Label: "All results"}, {Value: audit.ResultAllowed, Label: "Allowed"}, {Value: audit.ResultChanged, Label: "Masked or removed"},
	{Value: audit.ResultHeld, Label: "Withheld or waiting"}, {Value: audit.ResultDenied, Label: "Denied or failed"}}

// activityFilter reads the Activity page's filters from the query string.
func activityFilter(r *http.Request, users []string, now time.Time) (audit.Filter, string) {
	q := r.URL.Query()
	f := audit.Filter{Users: users, ClientID: q.Get("client"), Search: strings.TrimSpace(q.Get("q"))}
	for _, o := range results {
		if o.Value != "" && o.Value == q.Get("result") {
			f.Result = o.Value
		}
	}
	rng := q.Get("range")
	switch rng {
	case "24h":
		f.Since = now.Add(-24 * time.Hour)
	case "30d":
		f.Since = now.Add(-30 * 24 * time.Hour)
	case "all":
	default:
		rng = "7d"
		f.Since = now.Add(-7 * 24 * time.Hour)
	}
	return f, rng
}

func (a *Admin) myAudit(w http.ResponseWriter, r *http.Request) {
	me := login.UserFrom(r.Context())
	v, err := a.activityView(r, auditUsers(me), time.Now())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a.render(w, r, http.StatusOK, "audit", "Activity", "", v)
}

// ActivityView builds the Activity page for every user's calls in log. It is
// for previews and tests; the real page is scoped to the signed-in user.
func ActivityView(log *audit.Log, pol *policy.File, r *http.Request, now time.Time) (web.AuditView, error) {
	return (&Admin{Audit: log, Policy: pol}).activityView(r, nil, now)
}

func (a *Admin) activityView(r *http.Request, users []string, now time.Time) (web.AuditView, error) {
	f, rng := activityFilter(r, users, now)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	total, err := a.Audit.Count(f)
	if err != nil {
		return web.AuditView{}, err
	}
	entries, err := a.Audit.Page(f, activityPage, (page-1)*activityPage)
	if err != nil {
		return web.AuditView{}, err
	}
	const path = "/account/audit"
	v := web.AuditView{Heading: "Activity", AuditPath: path, Client: f.ClientID, Query: f.Search, Result: f.Result, Range: rng,
		Results: results, Ranges: ranges, Total: total, Entries: make([]web.AuditEntry, 0, len(entries))}
	link := func(base string, page int) string {
		q := url.Values{}
		for k, val := range map[string]string{"q": f.Search, "result": f.Result, "client": f.ClientID, "range": rng} {
			if val != "" {
				q.Set(k, val)
			}
		}
		if page > 1 {
			q.Set("page", strconv.Itoa(page))
		}
		if len(q) == 0 {
			return base
		}
		return base + "?" + q.Encode()
	}
	v.ExportURL = link(path+"/export", 1)
	if page > 1 {
		v.PrevURL = link(path, page-1)
	}
	if page*activityPage < total {
		v.NextURL = link(path, page+1)
	}
	if len(entries) > 0 {
		v.From, v.To = (page-1)*activityPage+1, (page-1)*activityPage+len(entries)
	}

	// The assistant menu lists everyone this user's calls came from, whatever
	// the other filters say.
	sums, _ := a.Audit.Clients(audit.Filter{Users: users})
	v.Assistants = append(v.Assistants, web.Option{Value: "", Label: "All assistants"})
	for _, c := range sums {
		v.Assistants = append(v.Assistants, web.Option{Value: c.ClientID, Label: c.ClientName})
	}
	sort.SliceStable(v.Assistants[1:], func(i, j int) bool {
		return strings.ToLower(v.Assistants[1+i].Label) < strings.ToLower(v.Assistants[1+j].Label)
	})

	if rng != "all" {
		if v.Chart, err = a.chart(f, now); err != nil {
			return web.AuditView{}, err
		}
	}
	for _, e := range entries {
		v.Entries = append(v.Entries, a.activityEntry(e))
	}
	return v, nil
}

// chart buckets the filtered calls: hourly for a day, every 4 hours for a
// week, daily for a month.
func (a *Admin) chart(f audit.Filter, now time.Time) (*web.Chart, error) {
	step, kind, per, every := time.Hour, "hour", "hour", 6
	switch span := now.Sub(f.Since); {
	case span > 8*24*time.Hour:
		step, kind, per, every = 24*time.Hour, "day", "day", 7
	case span > 2*24*time.Hour:
		step, kind, per, every = 4*time.Hour, "day", "4 hours", 6
	}
	buckets, err := a.Audit.Histogram(f, f.Since.Add(step), now, step)
	if err != nil {
		return nil, err
	}
	c := &web.Chart{Step: kind, Per: per}
	for _, b := range buckets {
		if n := b.Allowed + b.Changed + b.Held + b.Denied; n > c.Max {
			c.Max = n
		}
	}
	for i, b := range buckets {
		n := b.Allowed + b.Changed + b.Held + b.Denied
		bar := web.Bar{Start: b.Start, Total: n}
		if c.Max > 0 {
			pct := func(k int) float64 { return float64(k) * 100 / float64(c.Max) }
			bar.Body, bar.Held, bar.Denied = pct(b.Allowed+b.Changed), pct(b.Held), pct(b.Denied)
		}
		bar.Label = fmt.Sprintf("%d calls", n)
		if b.Held > 0 {
			bar.Label += fmt.Sprintf(", %d withheld", b.Held)
		}
		if b.Denied > 0 {
			bar.Label += fmt.Sprintf(", %d denied", b.Denied)
		}
		c.Bars = append(c.Bars, bar)
		if i%every == 0 {
			c.Ticks = append(c.Ticks, bar)
		}
	}
	return c, nil
}

// nouns names what a tool returns, for "12 threads".
var nouns = map[string][2]string{
	"search_mail": {"thread", "threads"}, "read_thread": {"thread", "threads"},
	"list_events": {"event", "events"}, "get_event": {"event", "events"},
	"search_repos": {"repo", "repos"}, "list_issues": {"issue", "issues"}, "read_issue": {"issue", "issues"},
	"list_prs": {"PR", "PRs"}, "read_pr": {"PR", "PRs"}, "read_pr_file": {"file", "files"},
	"read_repo_file": {"file", "files"}, "search_code": {"result", "results"},
	"search_notes": {"note", "notes"}, "read_note": {"note", "notes"},
	"list_chats": {"conversation", "conversations"}, "read_chat": {"message", "messages"}, "search_messages": {"message", "messages"},
	"browser_open": {"page", "pages"}, "browser_snapshot": {"page", "pages"}, "browser_tabs": {"tab", "tabs"},
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (a *Admin) activityEntry(e audit.Entry) web.AuditEntry {
	v := web.AuditEntry{ID: e.ID, Time: e.Time, ClientID: e.ClientID, ClientName: e.ClientName, Profile: e.Profile,
		Tool: e.Tool, Args: e.Args, Decision: e.Decision, Reason: e.Reason, Items: e.ResultN, Bytes: e.ResultB,
		Redactions: e.Redactions, DurationMS: e.DurationMS}
	v.ArgList, v.Summary = readArgs(e.Args)

	var rep policy.Report
	if e.Redactions != "" {
		_ = json.Unmarshal([]byte(e.Redactions), &rep)
	}
	changes := func(label string, m map[string]int) int {
		n := 0
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			n += m[k]
			v.Changes = append(v.Changes, web.KV{Key: label, Value: fmt.Sprintf("%s ×%d", k, m[k])})
		}
		return n
	}
	masked := changes("Masked", rep.Redactions)
	removed := changes("Removed", rep.Dropped)
	stubbed := changes("Withheld", rep.Withheld)

	switch audit.ResultOf(e.Decision, e.Redactions) {
	case audit.ResultAllowed, audit.ResultChanged:
		v.Status = "ok"
		if n, ok := nouns[e.Tool]; ok {
			v.Result = plural(e.ResultN, n[0], n[1])
		} else if e.Decision == "approved" {
			v.Result = "Approved"
		} else {
			v.Result = "Allowed"
		}
		var extra []string
		if masked > 0 {
			extra = append(extra, fmt.Sprintf("%d masked", masked))
		}
		if removed > 0 {
			extra = append(extra, fmt.Sprintf("%d removed", removed))
		}
		if stubbed > 0 {
			extra = append(extra, fmt.Sprintf("%d withheld", stubbed))
		}
		if len(extra) > 0 {
			v.Status = "warn"
			v.Result += " · " + strings.Join(extra, ", ")
		}
	case audit.ResultHeld:
		v.Status = "warn"
		v.Result = "Withheld"
		if e.Decision != "withheld" {
			v.Result = "Waiting for you"
		}
	default:
		v.Status = "bad"
		switch e.Decision {
		case "error":
			v.Result = "Failed"
		case "denied":
			v.Result = "Declined"
		default:
			v.Result = "Denied"
		}
	}

	if a.Policy != nil {
		if p := a.Policy.Profiles[e.Profile]; p != nil {
			v.MaxBytes = p.MaxBytes(e.Tool)
			if v.MaxBytes > 0 {
				v.BytesPct = min(100, e.ResultB*100/v.MaxBytes)
			}
			rule := p.Rule(e.Tool)
			var lim []string
			if rule.MaxResults > 0 {
				lim = append(lim, plural(rule.MaxResults, "result", "results"))
			}
			if rule.MaxLookbackDays > 0 {
				lim = append(lim, plural(rule.MaxLookbackDays, "day", "days"))
			}
			v.Limits = strings.Join(lim, ", ")
		}
	}
	return v
}

// readArgs splits a call's JSON arguments into labelled values and a short
// summary for the table: string values as they are, other values as
// "key: value", leaving out paging and account noise.
func readArgs(raw string) ([]web.KV, string) {
	if raw == "" || raw == "null" || raw == "{}" {
		return nil, ""
	}
	// Decode token by token to keep the order the arguments were given in.
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var kv []web.KV
	var parts []string
	bad := func() ([]web.KV, string) { return []web.KV{{Key: "arguments", Value: raw}}, raw }
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return bad()
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return bad()
		}
		k, _ := t.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return bad()
		}
		var str string
		isStr := json.Unmarshal(val, &str) == nil
		s := str
		if !isStr {
			s = string(bytes.TrimSpace(val))
		}
		kv = append(kv, web.KV{Key: k, Value: s})
		switch k {
		case "account", "cursor", "limit", "offset", "page", "start_line":
			continue
		}
		switch {
		case k == "number":
			parts = append(parts, "#"+s)
		case isStr:
			parts = append(parts, s)
		default:
			parts = append(parts, k+": "+s)
		}
	}
	return kv, strings.Join(parts, " ")
}

// myAuditExport streams the filtered log as JSON Lines.
func (a *Admin) myAuditExport(w http.ResponseWriter, r *http.Request) {
	me := login.UserFrom(r.Context())
	f, _ := activityFilter(r, auditUsers(me), time.Now())
	entries, err := a.Audit.Page(f, exportLimit, 0)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="activity-`+time.Now().UTC().Format("2006-01-02")+`.jsonl"`)
	enc := json.NewEncoder(w)
	for _, e := range entries {
		row := map[string]any{
			"time": e.Time.UTC().Format(time.RFC3339Nano), "assistant": e.ClientName, "client_id": e.ClientID,
			"profile": e.Profile, "tool": e.Tool, "decision": e.Decision, "items": e.ResultN, "bytes": e.ResultB,
			"duration_ms": e.DurationMS,
		}
		if e.Reason != "" {
			row["reason"] = e.Reason
		}
		if json.Valid([]byte(e.Args)) {
			row["args"] = json.RawMessage(e.Args)
		}
		if json.Valid([]byte(e.Redactions)) {
			row["policy"] = json.RawMessage(e.Redactions)
		}
		if err := enc.Encode(row); err != nil {
			return
		}
	}
}
