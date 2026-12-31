// Package admin serves the signed-in pages under /account: each user's
// connected Google accounts, GitHub token, assistants, approvals and audit
// log. Nobody, the owner included, sees another user's assistants or calls;
// the owner's extra page, members and invites, is in internal/login. Pages
// need a sign-in session, or the admin password over HTTP Basic, which acts
// as the owner.
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/connections"
	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/mac"
	"github.com/dacort/assistant-gateway/internal/oauthserver"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/dacort/assistant-gateway/internal/web"
)

type Admin struct {
	OAuth     *oauthserver.Server
	Audit     *audit.Log
	Google    *google.Accounts // nil when Google isn't configured
	GitHub    *github.Accounts
	Macs      *mac.Hub
	Approvals *approval.Store
	Login     *login.Server
	Policy    *policy.File  // for today's limits on the Activity page; nil hides them
	Secure    bool          // set cookies Secure (true when served over HTTPS)
	Web       *web.Renderer // nil means the base theme
	MCPURL    string        // shown on Home for connecting assistants
}

// GoogleCallbackPath is the redirect URI registered with Google.
const GoogleCallbackPath = "/admin/google/callback"

// GitHubCallbackPath is the callback URL registered on the GitHub App.
const GitHubCallbackPath = "/account/github/callback"

func (a *Admin) Routes(mux *http.ServeMux) {
	m := a.Member
	mux.Handle("GET /account", m(http.HandlerFunc(a.account)))
	mux.Handle("GET /account/audit", m(http.HandlerFunc(a.myAudit)))
	mux.Handle("GET /account/audit/export", m(http.HandlerFunc(a.myAuditExport)))
	mux.Handle("POST /account/clients/revoke", m(http.HandlerFunc(a.revokeMine)))
	mux.Handle("POST /account/google/default", m(http.HandlerFunc(a.googleDefault)))
	mux.Handle("POST /account/google/disconnect", m(http.HandlerFunc(a.googleDisconnect)))
	mux.Handle("POST /account/github", m(http.HandlerFunc(a.githubConnect)))
	mux.Handle("POST /account/github/disconnect", m(http.HandlerFunc(a.githubDisconnect)))
	mux.Handle("GET /account/github", m(http.HandlerFunc(a.githubStart)))
	// Registered as the GitHub App's callback URL.
	mux.Handle("GET "+GitHubCallbackPath, m(http.HandlerFunc(a.githubCallback)))
	mux.Handle("GET "+MacPath, m(http.HandlerFunc(a.macPage)))
	mux.Handle("POST "+MacPath, m(http.HandlerFunc(a.macCode)))
	mux.Handle("POST /account/mac/remove", m(http.HandlerFunc(a.macRemove)))
	mux.Handle("POST /account/sites/remove", m(http.HandlerFunc(a.siteRemove)))
	mux.Handle("GET /account/approvals/{id}", m(http.HandlerFunc(a.approvalPage)))
	mux.Handle("POST /account/approvals/{id}", m(http.HandlerFunc(a.approvalDecide)))
	mux.Handle("GET /account/google", m(http.HandlerFunc(a.googleStart)))
	// The callback keeps its /admin path because it's registered in Google
	// Cloud Console.
	mux.Handle("GET "+GoogleCallbackPath, m(http.HandlerFunc(a.googleCallback)))
}

// Member lets any signed-in user through, with the user in the request context.
func (a *Admin) Member(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := a.Login.SessionUser(r)
		if u == nil {
			_, pw, ok := r.BasicAuth()
			switch {
			case ok && a.OAuth.CheckPassword(pw):
				// Basic auth still works for the owner, for scripts and as a fallback.
				owner, err := a.Login.Owner()
				if err != nil {
					http.Error(w, "server error", http.StatusInternalServerError)
					return
				}
				if owner == nil {
					http.Redirect(w, r, "/setup", http.StatusSeeOther)
					return
				}
				u = owner
			case !ok && (a.Login.Usable() || !a.OAuth.HasPassword()):
				next := r.URL.RequestURI()
				if r.Method != http.MethodGet {
					next = "/account"
				}
				http.Redirect(w, r, a.Login.LoginURL(next), http.StatusSeeOther)
				return
			default:
				w.Header().Set("WWW-Authenticate", `Basic realm="assistant-gateway admin"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		// Browsers replay Basic credentials and cookies on cross-site form
		// posts, so state-changing requests must come from our own pages.
		if r.Method == http.MethodPost {
			if o := r.Header.Get("Origin"); o != "" && o != "https://"+r.Host && o != "http://"+r.Host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r.WithContext(login.WithUser(r.Context(), u)))
	})
}

// Owner is Member, limited to the owner.
func (a *Admin) Owner(next http.Handler) http.Handler {
	return a.Member(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !login.UserFrom(r.Context()).IsOwner() {
			http.Error(w, "only the gateway's owner can open this page", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// auditUsers is the audit filter for one user. The owner also sees calls
// from before users existed, which were all theirs.
func auditUsers(u *login.User) []string {
	if u.IsOwner() {
		return []string{u.ID, ""}
	}
	return []string{u.ID}
}

func (a *Admin) render(w http.ResponseWriter, r *http.Request, status int, name, title, errMsg string, data any) {
	page := web.Page{Title: title, Error: errMsg, Data: data}
	if u := login.UserFrom(r.Context()); u != nil {
		page.Me = &web.Viewer{Email: u.Email, IsOwner: u.IsOwner()}
	}
	v := a.Web
	if v == nil {
		v = web.Default()
	}
	v.Render(w, r, status, name, page)
}

// assistants lists a user's assistants with their call counts.
func (a *Admin) assistants(userID string, users []string) ([]web.Assistant, error) {
	clients, err := a.OAuth.Clients(userID)
	if err != nil {
		return nil, err
	}
	sums, _ := a.Audit.Clients(audit.Filter{Users: users})
	calls, last := map[string]int{}, map[string]time.Time{}
	for _, s := range sums {
		calls[s.ClientID] = s.Calls
		if t, err := time.Parse(time.RFC3339Nano, s.Last); err == nil {
			last[s.ClientID] = t
		}
	}
	out := make([]web.Assistant, 0, len(clients))
	for _, c := range clients {
		out = append(out, web.Assistant{ID: c.ID, Name: c.Name, Registered: c.CreatedAt, Calls: calls[c.ID], LastCall: last[c.ID]})
	}
	return out, nil
}

func (a *Admin) account(w http.ResponseWriter, r *http.Request) {
	a.renderAccount(w, r, http.StatusOK, "")
}

func (a *Admin) renderAccount(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	me := login.UserFrom(r.Context())
	asst, err := a.assistants(me.ID, auditUsers(me))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	v := web.AccountView{Assistants: asst, MCPURL: a.MCPURL, AuditPath: "/account/audit", RevokePath: "/account/clients/revoke",
		GoogleConfigured: a.Google != nil}
	// The page still works if the approvals store doesn't.
	pending, err := a.pending(me)
	if err != nil && errMsg == "" {
		errMsg = "approvals: " + err.Error()
	}
	for _, p := range pending {
		v.Approvals = append(v.Approvals, web.PendingApproval{ID: p.ID, ClientName: p.ClientName, Rule: p.Rule, Subject: p.Summary["subject"], Site: p.Site})
	}
	if a.Google != nil {
		accts, err := a.Google.List(r.Context(), me.ID)
		if err != nil && errMsg == "" {
			errMsg = err.Error()
		}
		for _, c := range accts {
			v.GoogleAccounts = append(v.GoogleAccounts, googleAccountView(c))
		}
	}
	if a.GitHub != nil {
		v.GitHub = a.githubView(r, me.ID)
	}
	if a.Macs != nil {
		sites, err := a.Macs.Store.Sites(me.ID)
		if err != nil && errMsg == "" {
			errMsg = err.Error()
		}
		v.Sites = sites
		macs, err := a.Macs.List(me.ID)
		if err != nil && errMsg == "" {
			errMsg = err.Error()
		}
		for _, m := range macs {
			v.Macs = append(v.Macs, macView(m))
		}
	}
	a.render(w, r, status, "account", "Your account", errMsg, v)
}

func (a *Admin) revokeMine(w http.ResponseWriter, r *http.Request) {
	me := login.UserFrom(r.Context())
	id := r.FormValue("client_id")
	if a.OAuth.ClientOwner(id) != me.ID {
		http.Error(w, "that assistant isn't yours", http.StatusForbidden)
		return
	}
	if err := a.OAuth.RevokeClient(id); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *Admin) githubConnect(w http.ResponseWriter, r *http.Request) {
	if a.GitHub == nil {
		http.Error(w, "GitHub is not configured", http.StatusNotFound)
		return
	}
	if _, err := a.GitHub.Connect(r.Context(), login.UserFrom(r.Context()).ID, r.FormValue("token")); err != nil {
		a.renderAccount(w, r, http.StatusBadRequest, err.Error())
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *Admin) githubDisconnect(w http.ResponseWriter, r *http.Request) {
	if a.GitHub != nil {
		if err := a.GitHub.Disconnect(login.UserFrom(r.Context()).ID); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

// googleAccountView describes a connected account for the account page:
// which services it granted, which the user asked for but unticked at
// Google, and links to add the rest one at a time.
func googleAccountView(c connections.Connection) web.GoogleAccount {
	granted := google.Granted(c.Scopes)
	v := web.GoogleAccount{ID: c.ID, Account: c.Account, Name: c.Name, Default: c.Default, Connected: c.CreatedAt,
		NeedsReconnect: c.NeedsReconnect, Granted: labels(granted),
		NotGranted: labels(google.Missing(google.Requested(c.Requested), granted))}
	for _, s := range google.Missing(google.Services, granted) {
		v.Add = append(v.Add, web.GoogleAdd{Label: s.Label(),
			URL: "/account/google?account=" + url.QueryEscape(c.Account) + "&services=" + string(s)})
	}
	return v
}

func labels(svcs []google.Service) []string {
	var out []string
	for _, s := range svcs {
		out = append(out, s.Label())
	}
	return out
}

const stateCookie = "gw_google_state"

// googleStart sends the user to Google asking for the services they chose,
// and only those. With services=… (or one <service>=read field per service
// from the chooser) it redirects; reconnecting an account that Google
// stopped accepting asks again for what it asked before; otherwise it shows
// the chooser.
func (a *Admin) googleStart(w http.ResponseWriter, r *http.Request) {
	if a.Google == nil {
		http.Error(w, "Google is not configured on this gateway", http.StatusNotFound)
		return
	}
	me := login.UserFrom(r.Context())
	q := r.URL.Query()
	hint := strings.TrimSpace(q.Get("account"))
	var existing *connections.Connection
	if hint != "" {
		accts, err := a.Google.List(r.Context(), me.ID)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		for i := range accts {
			if strings.EqualFold(accts[i].Account, hint) {
				existing = &accts[i]
			}
		}
	}

	var svcs []google.Service
	chose := q.Has("services")
	if chose {
		var err error
		if svcs, err = google.ParseServices(q.Get("services")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	for _, s := range google.Services {
		if q.Has(string(s)) {
			chose = true
			if q.Get(string(s)) == "read" {
				svcs = append(svcs, s)
			}
		}
	}
	if !chose && existing != nil && existing.NeedsReconnect {
		svcs, chose = google.Requested(existing.Requested), true
	}
	if !chose || len(svcs) == 0 {
		msg := ""
		if chose {
			msg = "Pick at least one service to continue."
		}
		a.render(w, r, http.StatusOK, "google", "Connect Google", msg, googleChooser(existing))
		return
	}

	b := make([]byte, 24)
	_, _ = rand.Read(b)
	state := base64.RawURLEncoding.EncodeToString(b)
	// What was asked for rides along with the state, so the callback can
	// record it and show a partial grant later.
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state + "." + google.JoinServices(svcs), Path: GoogleCallbackPath, MaxAge: 600,
		HttpOnly: true, Secure: a.Secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, a.Google.AuthURL(state, hint, svcs), http.StatusFound)
}

var serviceDescriptions = map[google.Service]string{
	google.Gmail:    "Search and read mail",
	google.Calendar: "See events on your main calendar",
}

func googleChooser(existing *connections.Connection) web.GoogleConnectView {
	var v web.GoogleConnectView
	var granted []google.Service
	if existing != nil {
		v.Account = existing.Account
		granted = google.Granted(existing.Scopes)
	}
	for _, s := range google.Services {
		has := false
		for _, g := range granted {
			has = has || g == s
		}
		v.Services = append(v.Services, web.GoogleServiceChoice{Name: string(s), Label: s.Label(),
			Description: serviceDescriptions[s], Read: true, Granted: has})
	}
	return v
}

func (a *Admin) googleCallback(w http.ResponseWriter, r *http.Request) {
	if a.Google == nil {
		http.Error(w, "Google is not configured", http.StatusNotFound)
		return
	}
	c, err := r.Cookie(stateCookie)
	var state, asked string
	if err == nil {
		state, asked, _ = strings.Cut(c.Value, ".")
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(state), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "state mismatch; start again from your account page", http.StatusBadRequest)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		http.Error(w, "Google returned error: "+e, http.StatusBadRequest)
		return
	}
	requested, err := google.ParseServices(asked)
	if err != nil {
		http.Error(w, "start again from your account page", http.StatusBadRequest)
		return
	}
	// The account is connected for whoever is signed in; the state cookie
	// ties the callback to the browser that started the flow.
	if _, err := a.Google.Exchange(r.Context(), login.UserFrom(r.Context()).ID, r.URL.Query().Get("code"), requested); err != nil {
		http.Error(w, "connecting Google failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *Admin) googleDefault(w http.ResponseWriter, r *http.Request) {
	a.googleChange(w, r, a.Google.SetDefault)
}

func (a *Admin) googleDisconnect(w http.ResponseWriter, r *http.Request) {
	a.googleChange(w, r, a.Google.Disconnect)
}

func (a *Admin) googleChange(w http.ResponseWriter, r *http.Request, change func(userID, id string) error) {
	if a.Google == nil {
		http.Error(w, "Google is not configured", http.StatusNotFound)
		return
	}
	if err := change(login.UserFrom(r.Context()).ID, r.FormValue("id")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *Admin) pending(me *login.User) ([]approval.Request, error) {
	if a.Approvals == nil {
		return nil, nil
	}
	return a.Approvals.Pending(auditUsers(me)...)
}

// myApproval returns the request if it is the signed-in user's to decide:
// it came from one of their assistants, or, for the owner, from before
// setup. Anyone else gets not-found, so request IDs can't be probed.
func (a *Admin) myApproval(r *http.Request) (approval.Request, bool) {
	if a.Approvals == nil {
		return approval.Request{}, false
	}
	req, err := a.Approvals.Get(r.PathValue("id"))
	if err != nil {
		return approval.Request{}, false
	}
	me := login.UserFrom(r.Context())
	if req.UserID != me.ID && !(req.UserID == "" && me.IsOwner()) {
		return approval.Request{}, false
	}
	return req, true
}

func (a *Admin) approvalPage(w http.ResponseWriter, r *http.Request) {
	req, ok := a.myApproval(r)
	if !ok {
		http.Error(w, approval.ErrNotFound.Error(), http.StatusNotFound)
		return
	}
	a.render(w, r, http.StatusOK, "approval", "Approve access", "", web.ApprovalView{ID: req.ID, ClientName: req.ClientName,
		ClientID: req.ClientID, Tool: req.Tool, Rule: req.Rule, Summary: req.Summary, Status: string(req.Status),
		Grant: approval.GrantTTL.String(), Site: req.Site, Remember: req.Remember})
}

func (a *Admin) approvalDecide(w http.ResponseWriter, r *http.Request) {
	req, ok := a.myApproval(r)
	if !ok {
		http.Error(w, approval.ErrNotFound.Error(), http.StatusNotFound)
		return
	}
	decision, args := r.FormValue("decision"), map[string]string{"id": req.ID, "item": req.Item, "rule": req.Rule, "tool": req.Tool}
	always := decision == "always" && req.Site != "" && req.Remember
	req, err := a.Approvals.Decide(req.ID, decision == "approve" || always)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if req.Site != "" {
		args["site"] = req.Site
	}
	if always {
		args["remember"] = "yes"
		if err := a.Macs.Store.AllowSite(req.UserID, req.Site); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := a.Audit.Record(audit.Entry{
		UserID: req.UserID, ClientID: req.ClientID, ClientName: req.ClientName, Profile: "-", Tool: "approval",
		Args:     audit.JSON(args),
		Decision: string(req.Status),
	}); err != nil {
		http.Error(w, "audit write failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account/approvals/"+req.ID, http.StatusSeeOther)
}
