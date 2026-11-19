// Command themepreview serves every gateway page with sample data under a
// theme, so a theme can be built and checked without accounts, assistants
// or a database. Pages live at their real paths, so nav links work.
//
//	go run ./cmd/themepreview -dir examples/themes -theme console
//
// Templates reload on every request.
package main

import (
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/dacort/assistant-gateway/internal/admin"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/dacort/assistant-gateway/internal/web"
)

func main() {
	theme := flag.String("theme", "base", "theme name")
	dir := flag.String("dir", "", "folder of user themes (GATEWAY_THEME_DIR)")
	addr := flag.String("addr", "localhost:8090", "listen address")
	polPath := flag.String("policy", "policy.yaml", "policy file, for limits on the Activity page")
	flag.Parse()
	calls, err := sampleLog(time.Now())
	if err != nil {
		log.Fatal(err)
	}
	pol, _ := policy.Load(*polPath)
	r, err := web.New(web.Options{Theme: *theme, Dir: *dir, Dev: true})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	r.Routes(mux)
	me := &web.Viewer{Email: "damon@example.net", IsOwner: true}
	for _, s := range samples() {
		mux.HandleFunc("GET "+s.path, func(w http.ResponseWriter, req *http.Request) {
			p := s.page
			if s.name == "audit" {
				v, err := admin.ActivityView(calls, pol, req, time.Now())
				if err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
				p.Data = v
			}
			if s.signedIn {
				p.Me = me
			}
			r.Render(w, req, http.StatusOK, s.name, p)
		})
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><title>Theme preview</title><h1>%s</h1><ul>", *theme)
		for _, s := range samples() {
			fmt.Fprintf(w, `<li><a href="%s">%s</a></li>`, s.path, s.name)
		}
	})
	log.Printf("previewing theme %q at http://%s/", *theme, *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

type sample struct {
	path, name string
	signedIn   bool
	page       web.Page
}

func samples() []sample {
	now := time.Date(2026, 11, 18, 3, 24, 11, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	landing := web.LandingView{MCPURL: "https://gateway.example.net/mcp", SetUp: true, HomeURL: "/account",
		Login: web.LoginView{Next: "/account", Email: true, Password: true}}
	consent := web.ConsentView{ClientName: "Claude", ClientID: "c_7f3a9d21e4b0", Redirect: "https://claude.ai/api/mcp/auth_callback",
		SignedIn: true, Hidden: map[string]string{"client_id": "c_7f3a9d21e4b0"}}
	return []sample{
		{"/account", "account", true, web.Page{Title: "Your account", Data: web.AccountView{
			GoogleConfigured: true,
			GoogleAccounts: []web.GoogleAccount{
				{ID: "g1", Account: "damon@example.net", Name: "Damon", Default: true, Connected: time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)},
				{ID: "g2", Account: "damon@work.example", Connected: time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)},
			},
			GitHub:    web.GitHubStatus{Configured: true, Login: "dacort", Source: "token", CanStore: true},
			Approvals: []web.PendingApproval{{ID: "ap_9f2", ClientName: "Claude", Rule: "sign_in_code", Subject: "Your Fastmail sign-in code"}},
			Assistants: []web.Assistant{
				{ID: "c_7f3a9d21e4b0", Name: "Claude", Registered: "2026-10-04 18:22", Calls: 1102, LastCall: time.Date(2026, 11, 18, 3, 24, 0, 0, time.UTC)},
				{ID: "c_19be04aa7c55", Name: "ChatGPT", Registered: "2026-11-02 09:10", Calls: 164, LastCall: time.Date(2026, 11, 17, 22, 51, 0, 0, time.UTC)},
				{ID: "c_e2d5f0c3318a", Name: "Muse", Registered: "2026-11-15 14:03", Calls: 18, LastCall: time.Date(2026, 11, 16, 8, 40, 0, 0, time.UTC)},
			},
			AuditPath: "/account/audit", RevokePath: "/account/clients/revoke",
		}}},
		{"/account/audit", "audit", true, web.Page{Title: "Activity"}},
		{"/account/passkeys", "passkeys", true, web.Page{Title: "Passkeys", Data: web.PasskeysView{Email: "damon@example.net", Passkeys: []web.Passkey{
			{ID: "p1", Name: "MacBook", Created: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), LastUsed: ago(26 * time.Hour)},
			{ID: "p2", Name: "iPhone", Created: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)},
		}}}},
		{"/account/household", "household", true, web.Page{Title: "Users", Data: web.HouseholdView{
			Members: []web.Member{{ID: "u1", Email: "damon@example.net", Role: "owner", Joined: time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)},
				{ID: "u2", Email: "alex@example.net", Role: "member", Joined: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)}},
			Invites: []web.Invite{{Email: "sam@example.net", Expires: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC), Hash: "h"}},
		}}},
		{"/account/approvals/ap_9f2", "approval", true, web.Page{Title: "Approve access", Data: web.ApprovalView{
			ID: "ap_9f2", ClientName: "Claude", ClientID: "c_7f3a9d21e4b0", Tool: "read_thread", Rule: "sign_in_code",
			Summary: map[string]string{"from": "Fastmail <noreply@fastmail.com>", "subject": "Your Fastmail sign-in code"}, Status: "pending", Grant: "10m0s"}}},
		{"/authorize", "consent", true, web.Page{Title: "Authorize Claude", Data: consent}},
		{"/landing", "landing", false, web.Page{Title: "Private assistant gateway", Data: landing}},
		{"/landing/signed-in", "landing", true, web.Page{Title: "Private assistant gateway", Data: web.LandingView{
			MCPURL: landing.MCPURL, SetUp: true, HomeURL: "/account"}}},
		{"/login", "login", false, web.Page{Title: "Sign in", Data: web.LoginView{Next: "/account", Email: true, Password: true}}},
		{"/setup", "setup", false, web.Page{Title: "Set up your gateway", Data: web.SetupView{Email: "damon@example.net", Password: true}}},
		{"/invite", "invite", false, web.Page{Title: "Join", Data: web.InviteView{Email: "alex@example.net", Token: "t"}}},
		{"/login/email", "confirm", false, web.Page{Title: "Sign in", Data: web.ConfirmView{Token: "t"}}},
		{"/message", "message", false, web.Page{Title: "Check your email", Data: web.MessageView{
			Message: "If that address has an account here, a sign-in link is on its way. It works once and expires in 15 minutes."}}},
	}
}

// sampleLog is a throwaway audit log: the calls shown in the design mocks,
// plus a week of background calls so the chart and paging have something
// to show.
func sampleLog(now time.Time) (*audit.Log, error) {
	dir, err := os.MkdirTemp("", "themepreview")
	if err != nil {
		return nil, err
	}
	l, err := audit.Open(filepath.Join(dir, "audit.db"))
	if err != nil {
		return nil, err
	}
	const claude, chatgpt, muse = "c_7f3a9d21e4b0", "c_19be04aa7c55", "c_e2d5f0c3318a"
	names := map[string]string{claude: "Claude", chatgpt: "ChatGPT", muse: "Muse"}
	rng := rand.New(rand.NewSource(1))
	type call struct {
		tool, args, decision, reason, red string
		n, b                              int
	}
	routine := []call{
		{"search_mail", `{"query":"from:school newsletter"}`, "allow", "", "", 6, 4100},
		{"list_events", `{"days":1}`, "allow", "", "", 5, 2300},
		{"read_thread", `{"thread_id":"18c2f0a9"}`, "allow", "", "", 1, 5200},
		{"list_prs", `{"repo":"dacort/assistant-gateway","state":"open"}`, "allow", "", "", 3, 1900},
		{"read_thread", `{"thread_id":"18c2f7b1"}`, "allow", "", `{"redactions":{"card_number":1}}`, 1, 4400},
		{"search_mail", `{"query":"password reset"}`, "allow", "", `{"dropped":{"password_reset":2}}`, 0, 300},
		{"read_repo_file", `{"repo":"someone/else","path":"go.mod"}`, "deny", "owner someone not in github_owners", "", 0, 0},
		{"read_thread", `{"thread_id":"18c30d44"}`, "withheld", "sign_in_code", `{"root_dropped":"sign_in_code"}`, 0, 180},
	}
	// Fewer calls overnight, so the chart has a shape.
	for t := now.Add(-7 * 24 * time.Hour); t.Before(now.Add(-time.Hour)); t = t.Add(time.Duration(10+rng.Intn(50)) * time.Minute) {
		if h := t.UTC().Hour(); h >= 7 && h < 13 && rng.Intn(3) > 0 {
			continue
		}
		c := routine[rng.Intn(len(routine)-3)]
		if rng.Intn(10) == 0 {
			c = routine[len(routine)-3+rng.Intn(3)]
		}
		id := []string{claude, claude, claude, chatgpt, muse}[rng.Intn(5)]
		if err := l.Record(audit.Entry{Time: t, ClientID: id, ClientName: names[id], Profile: "default", Tool: c.tool, Args: c.args,
			Decision: c.decision, Reason: c.reason, ResultN: c.n, ResultB: c.b, Redactions: c.red, DurationMS: int64(80 + rng.Intn(400))}); err != nil {
			return nil, err
		}
	}
	recent := []struct {
		ago time.Duration
		id  string
		c   call
		ms  int64
	}{
		{41 * time.Minute, chatgpt, call{"list_prs", `{"repo":"dacort/assistant-gateway","state":"open"}`, "allow", "", "", 4, 2210}, 288},
		{25*time.Minute + 27*time.Second, muse, call{"whoami", `{}`, "allow", "", "", 1, 388}, 1},
		{18 * time.Minute, claude, call{"approval", `{"id":"ap_2c1","rule":"sign_in_code","tool":"read_thread"}`, "approved", "", "", 0, 0}, 0},
		{11*time.Minute + 44*time.Second, claude, call{"read_pr", `{"repo":"dacort/assistant-gateway","number":3}`, "allow", "", "", 1, 11872}, 402},
		{5*time.Minute + 9*time.Second, claude, call{"search_mail", `{"query":"verification code"}`, "allow", "", `{"dropped":{"sign_in_code":4}}`, 0, 212}, 188},
		{2*time.Minute + 31*time.Second, chatgpt, call{"read_repo_file", `{"repo":"torvalds/linux","path":"README"}`, "deny", "owner torvalds not in github_owners", "", 0, 0}, 2},
		{13 * time.Second, claude, call{"list_events", `{"days":7}`, "allow", "", "", 23, 6420}, 311},
		{0, claude, call{"search_mail", `{"account":"damon@work.example","query":"from:stripe invoice"}`, "allow", "", `{"redactions":{"card_number":2}}`, 12, 8113}, 142},
	}
	for _, r := range recent {
		if err := l.Record(audit.Entry{Time: now.Add(-r.ago), ClientID: r.id, ClientName: names[r.id], Profile: "default", Tool: r.c.tool,
			Args: r.c.args, Decision: r.c.decision, Reason: r.c.reason, ResultN: r.c.n, ResultB: r.c.b, Redactions: r.c.red, DurationMS: r.ms}); err != nil {
			return nil, err
		}
	}
	return l, nil
}
