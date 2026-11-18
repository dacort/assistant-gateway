// Package admin serves the signed-in pages. /account is for every user: their
// connected Google accounts, GitHub token, assistants and audit log. /admin is
// the owner's: every user's assistants and the whole audit log (users and
// invites are in internal/login). Pages need a sign-in session, or the admin
// password over HTTP Basic, which acts as the owner.
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"html/template"
	"net/http"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/oauthserver"
)

type Admin struct {
	OAuth     *oauthserver.Server
	Audit     *audit.Log
	Google    *google.Accounts // nil when Google isn't configured
	GitHub    *github.Accounts
	Approvals *approval.Store
	Login     *login.Server
	Secure    bool // set cookies Secure (true when served over HTTPS)
}

func (a *Admin) Routes(mux *http.ServeMux) {
	m, o := a.Member, a.Owner
	mux.Handle("GET /account", m(http.HandlerFunc(a.account)))
	mux.Handle("GET /account/audit", m(http.HandlerFunc(a.myAudit)))
	mux.Handle("POST /account/clients/revoke", m(http.HandlerFunc(a.revokeMine)))
	mux.Handle("POST /account/google/default", m(http.HandlerFunc(a.googleDefault)))
	mux.Handle("POST /account/google/disconnect", m(http.HandlerFunc(a.googleDisconnect)))
	mux.Handle("POST /account/github", m(http.HandlerFunc(a.githubConnect)))
	mux.Handle("POST /account/github/disconnect", m(http.HandlerFunc(a.githubDisconnect)))
	mux.Handle("GET /account/approvals/{id}", m(http.HandlerFunc(a.approvalPage)))
	mux.Handle("POST /account/approvals/{id}", m(http.HandlerFunc(a.approvalDecide)))
	// The Google flow keeps its /admin paths because the callback URL is
	// registered in Google Cloud Console; any user may connect their own.
	mux.Handle("GET /admin/google", m(http.HandlerFunc(a.googleStart)))
	mux.Handle("GET /admin/google/callback", m(http.HandlerFunc(a.googleCallback)))

	mux.Handle("GET /admin", o(http.HandlerFunc(a.home)))
	mux.Handle("GET /admin/audit", o(http.HandlerFunc(a.allAudit)))
	mux.Handle("POST /admin/clients/revoke", o(http.HandlerFunc(a.revokeAny)))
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

var tmpl = template.Must(template.New("").Parse(`
{{define "head"}}<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title><style>
:root{--bg:#fff;--fg:#1a1a1a;--muted:#666;--line:#e3e3e3;--deny:#b00020;--warn:#9a6700;--ok:#1a7f37}
@media (prefers-color-scheme: dark){:root{--bg:#121212;--fg:#eee;--muted:#999;--line:#2c2c2c;--deny:#ff6b81;--warn:#e3b341;--ok:#56d364}}
body{font:14px/1.45 system-ui,sans-serif;background:var(--bg);color:var(--fg);margin:0;padding:1.5rem 1rem;max-width:72rem;margin:auto}
a{color:inherit}h1{font-size:1.3rem}nav a{margin-right:1rem}
table{border-collapse:collapse;width:100%;font-size:13px}th,td{text-align:left;padding:.35rem .5rem;border-bottom:1px solid var(--line);vertical-align:top}
td.args{font-family:ui-monospace,monospace;max-width:28rem;overflow-wrap:anywhere}
.deny,.error,.denied{color:var(--deny)}.withheld,.approval_required,.pending{color:var(--warn)}.allow,.approved{color:var(--ok)}
button{font:inherit;padding:.4rem .9rem}dl{display:grid;grid-template-columns:max-content 1fr;gap:.3rem 1rem}dt{color:var(--muted)}dd{margin:0;overflow-wrap:anywhere}.muted{color:var(--muted)}
.wrap{overflow-x:auto}input[type=password]{padding:.3rem;width:22rem;max-width:100%}
nav form{display:inline}nav button{font:inherit;background:none;border:0;padding:0;color:inherit;text-decoration:underline;cursor:pointer}
</style></head><body><nav><a href="/account">Your account</a><a href="/account/audit">Your audit log</a><a href="/account/passkeys">Passkeys</a>
{{if .Me.IsOwner}}<a href="/admin">Admin</a><a href="/admin/users">Users</a>{{end}}
<form method="post" action="/logout"><button>Sign out</button></form> <span class="muted">{{.Me.Email}}</span></nav>{{end}}

{{define "clients"}}<div class="wrap"><table><tr>{{if .ShowUser}}<th>User</th>{{end}}<th>Assistant</th><th>Client ID</th><th>Registered</th><th>Calls</th><th>Last call</th><th></th></tr>
{{range .Clients}}<tr>{{if $.ShowUser}}<td>{{index $.UserEmails .UserID}}</td>{{end}}<td>{{.Name}}</td><td><a href="{{$.AuditPath}}?client={{.ID}}">{{.ID}}</a></td><td>{{.CreatedAt}}</td>
<td>{{index $.Calls .ID}}</td><td>{{index $.Last .ID}}</td>
<td><form method="post" action="{{$.RevokePath}}" onsubmit="return confirm('Disconnect {{.Name}}? It will need to be added again.')"><input type="hidden" name="client_id" value="{{.ID}}"><button>Disconnect</button></form></td></tr>
{{else}}<tr><td colspan="7" class="muted">No assistants connected yet. Add this gateway's /mcp URL as a custom connector in Claude or ChatGPT.</td></tr>{{end}}
</table></div>{{end}}

{{define "account"}}{{template "head" .}}
<h1>Your account</h1>
{{if .Error}}<p class="deny">{{.Error}}</p>{{end}}
<h2>Google</h2>
{{if not .GoogleConfigured}}<p class="muted">Not configured on this gateway (the owner sets GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET).</p>
{{else}}
{{if .GoogleImportPending}}<p class="withheld">Importing the Google account connected by an earlier version{{if .GoogleImportErr}}: {{.GoogleImportErr}}{{end}}. It finishes on the first mail or calendar call.</p>{{end}}
<div class="wrap"><table><tr><th>Account</th><th>Connected</th><th></th><th></th></tr>
{{range .GoogleAccounts}}<tr><td>{{.Account}}{{with .Name}} <span class="muted">({{.}})</span>{{end}}{{if .Default}} <span class="muted">(default)</span>{{end}}</td><td>{{.CreatedAt.UTC.Format "2006-01-02"}}</td>
<td>{{if not .Default}}<form method="post" action="/account/google/default"><input type="hidden" name="id" value="{{.ID}}"><button>Make default</button></form>{{end}}</td>
<td><form method="post" action="/account/google/disconnect" onsubmit="return confirm('Disconnect {{.Account}}? Its token is deleted here and its access revoked at Google.')"><input type="hidden" name="id" value="{{.ID}}"><button>Disconnect</button></form></td></tr>
{{else}}<tr><td colspan="4" class="muted">No accounts connected.</td></tr>{{end}}
</table></div>
<p><a href="/admin/google">Connect a Google account</a> <span class="muted">(reconnecting an existing account refreshes its token)</span></p>{{end}}

<h2>GitHub</h2>
{{if eq .GitHubSource "token"}}<p class="allow">Connected as {{.GitHubLogin}}.</p>
<form method="post" action="/account/github/disconnect"><button>Remove token</button></form>
{{else if eq .GitHubSource "GITHUB_TOKEN"}}<p>Using the gateway's GITHUB_TOKEN. Save your own token below to use that instead.</p>
{{else}}<p class="muted">Not connected.</p>{{end}}
{{if .GitHubCanStore}}<form method="post" action="/account/github">
<p><input type="password" name="token" placeholder="github_pat_..." autocomplete="off" required> <button>Save token</button></p>
<p class="muted">Create a <a href="https://github.com/settings/personal-access-tokens/new">fine-grained token</a> with read-only Contents, Issues, Pull requests and Metadata on the repos you want assistants to see. A GitHub App is planned to replace this.</p>
</form>{{end}}

{{if .Approvals}}<h2>Waiting for your approval</h2><ul>{{range .Approvals}}<li><a href="/account/approvals/{{.ID}}">{{.ClientName}}: {{.Rule}}{{with index .Summary "subject"}}, {{.}}{{end}}</a></li>{{end}}</ul>{{end}}
<h2>Your assistants</h2>
{{template "clients" .}}
</body></html>{{end}}

{{define "home"}}{{template "head" .}}
<h1>Admin</h1>
<p><a href="/admin/users">Users and invites</a> · <a href="/admin/audit">Everyone's audit log</a></p>
<h2>All assistants</h2>
{{template "clients" .}}
</body></html>{{end}}

{{define "approval"}}{{template "head" .}}
<h1>Release a withheld item?</h1>
{{with .Req}}<dl><dt>Client</dt><dd>{{.ClientName}} <span class="muted">({{.ClientID}})</span></dd>
<dt>Tool</dt><dd>{{.Tool}}</dd><dt>Withheld by</dt><dd>{{.Rule}}</dd>
{{range $k, $v := .Summary}}<dt>{{$k}}</dt><dd>{{$v}}</dd>{{end}}
<dt>Status</dt><dd class="{{.Status}}">{{.Status}}</dd></dl>
{{if eq .Status "pending"}}<p>Approving lets this client read this one item, unfiltered except for rules that are never released (magic links, card numbers), for {{$.Grant}}.</p>
<form method="post"><button name="decision" value="approve">Approve</button> <button name="decision" value="deny">Deny</button></form>
{{else}}<p>Decided. You can go back to your assistant.</p>{{end}}{{end}}
</body></html>{{end}}

{{define "audit"}}{{template "head" .}}
<h1>{{.Heading}} {{if .Client}}<span class="muted">for {{.Client}}</span> <a href="{{.AuditPath}}">(all)</a>{{end}}</h1>
<p class="muted">Latest {{len .Entries}} calls, newest first.</p>
<div class="wrap"><table><tr><th>Time (UTC)</th>{{if .ShowUser}}<th>User</th>{{end}}<th>Assistant</th><th>Tool</th><th>Args</th><th>Decision</th><th>Items</th><th>Bytes</th><th>Redactions</th><th>ms</th></tr>
{{range .Entries}}<tr><td>{{.Time.UTC.Format "2006-01-02 15:04:05"}}</td>
{{if $.ShowUser}}<td>{{index $.UserEmails .UserID}}</td>{{end}}
<td><a href="{{$.AuditPath}}?client={{.ClientID}}">{{.ClientName}}</a><div class="muted">{{.Profile}}</div></td>
<td>{{.Tool}}</td><td class="args">{{.Args}}</td>
<td class="{{.Decision}}">{{.Decision}}{{if .Reason}}<div class="muted">{{.Reason}}</div>{{end}}</td>
<td>{{.ResultN}}</td><td>{{.ResultB}}</td><td class="args">{{.Redactions}}</td><td>{{.DurationMS}}</td></tr>
{{else}}<tr><td colspan="10" class="muted">No calls yet.</td></tr>{{end}}
</table></div></body></html>{{end}}
`))

func (a *Admin) render(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	data["Me"] = login.UserFrom(r.Context())
	_ = tmpl.ExecuteTemplate(w, name, data)
}

// userEmails maps user IDs to addresses for the owner's views; "" is the owner.
func (a *Admin) userEmails() map[string]string {
	out := map[string]string{}
	users, _ := a.Login.Users()
	for _, u := range users {
		out[u.ID] = u.Email
		if u.IsOwner() {
			out[""] = u.Email
		}
	}
	return out
}

// clientData fills the "clients" template for one user, or everyone ("" ).
func (a *Admin) clientData(userID string, users []string) (map[string]any, error) {
	clients, err := a.OAuth.Clients(userID)
	if err != nil {
		return nil, err
	}
	sums, _ := a.Audit.Clients(audit.Filter{Users: users})
	calls, last := map[string]int{}, map[string]string{}
	for _, s := range sums {
		calls[s.ClientID], last[s.ClientID] = s.Calls, s.Last
	}
	return map[string]any{"Clients": clients, "Calls": calls, "Last": last}, nil
}

func (a *Admin) account(w http.ResponseWriter, r *http.Request) {
	a.renderAccount(w, r, "")
}

func (a *Admin) renderAccount(w http.ResponseWriter, r *http.Request, errMsg string) {
	me := login.UserFrom(r.Context())
	data, err := a.clientData(me.ID, auditUsers(me))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	data["Title"], data["Error"] = "Your account", errMsg
	data["Approvals"] = a.pending(me)
	data["AuditPath"], data["RevokePath"] = "/account/audit", "/account/clients/revoke"
	data["GoogleConfigured"] = a.Google != nil
	if a.Google != nil {
		accts, err := a.Google.List(r.Context(), me.ID)
		if err != nil && errMsg == "" {
			data["Error"] = err.Error()
		}
		data["GoogleAccounts"] = accts
		if me.IsOwner() {
			data["GoogleImportPending"], data["GoogleImportErr"] = a.Google.LegacyImportPending()
		}
	}
	if a.GitHub != nil {
		data["GitHubLogin"], data["GitHubSource"] = a.GitHub.Status(me.ID)
		data["GitHubCanStore"] = a.GitHub.CanStore()
	}
	a.render(w, r, "account", data)
}

func (a *Admin) home(w http.ResponseWriter, r *http.Request) {
	data, err := a.clientData("", nil)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	data["Title"], data["ShowUser"], data["UserEmails"] = "Admin", true, a.userEmails()
	data["AuditPath"], data["RevokePath"] = "/admin/audit", "/admin/clients/revoke"
	a.render(w, r, "home", data)
}

func (a *Admin) myAudit(w http.ResponseWriter, r *http.Request) {
	me := login.UserFrom(r.Context())
	a.renderAudit(w, r, "Your audit log", "/account/audit", audit.Filter{Users: auditUsers(me)}, false)
}

func (a *Admin) allAudit(w http.ResponseWriter, r *http.Request) {
	f := audit.Filter{}
	if u := r.URL.Query().Get("user"); u != "" {
		f.Users = []string{u}
	}
	a.renderAudit(w, r, "Audit log (everyone)", "/admin/audit", f, true)
}

func (a *Admin) renderAudit(w http.ResponseWriter, r *http.Request, heading, path string, f audit.Filter, showUser bool) {
	f.ClientID = r.URL.Query().Get("client")
	entries, err := a.Audit.Recent(f, 200)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	data := map[string]any{"Title": heading, "Heading": heading, "Entries": entries, "Client": f.ClientID,
		"AuditPath": path, "ShowUser": showUser}
	if showUser {
		data["UserEmails"] = a.userEmails()
	}
	a.render(w, r, "audit", data)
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

func (a *Admin) revokeAny(w http.ResponseWriter, r *http.Request) {
	if err := a.OAuth.RevokeClient(r.FormValue("client_id")); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *Admin) githubConnect(w http.ResponseWriter, r *http.Request) {
	if a.GitHub == nil {
		http.Error(w, "GitHub is not configured", http.StatusNotFound)
		return
	}
	if _, err := a.GitHub.Connect(r.Context(), login.UserFrom(r.Context()).ID, r.FormValue("token")); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		a.renderAccount(w, r, err.Error())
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

const stateCookie = "gw_google_state"

func (a *Admin) googleStart(w http.ResponseWriter, r *http.Request) {
	if a.Google == nil {
		http.Error(w, "Google is not configured on this gateway", http.StatusNotFound)
		return
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	state := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/admin/google", MaxAge: 600,
		HttpOnly: true, Secure: a.Secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, a.Google.AuthURL(state), http.StatusFound)
}

func (a *Admin) googleCallback(w http.ResponseWriter, r *http.Request) {
	if a.Google == nil {
		http.Error(w, "Google is not configured", http.StatusNotFound)
		return
	}
	c, err := r.Cookie(stateCookie)
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "state mismatch; start again from your account page", http.StatusBadRequest)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		http.Error(w, "Google returned error: "+e, http.StatusBadRequest)
		return
	}
	// The account is connected for whoever is signed in; the state cookie
	// ties the callback to the browser that started the flow.
	if _, err := a.Google.Exchange(r.Context(), login.UserFrom(r.Context()).ID, r.URL.Query().Get("code")); err != nil {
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

func (a *Admin) pending(me *login.User) []approval.Request {
	if a.Approvals == nil {
		return nil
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
	a.render(w, r, "approval", map[string]any{"Title": "Approve access", "Req": req, "Grant": approval.GrantTTL.String()})
}

func (a *Admin) approvalDecide(w http.ResponseWriter, r *http.Request) {
	req, ok := a.myApproval(r)
	if !ok {
		http.Error(w, approval.ErrNotFound.Error(), http.StatusNotFound)
		return
	}
	req, err := a.Approvals.Decide(req.ID, r.FormValue("decision") == "approve")
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := a.Audit.Record(audit.Entry{
		UserID: req.UserID, ClientID: req.ClientID, ClientName: req.ClientName, Profile: "-", Tool: "approval",
		Args:     audit.JSON(map[string]string{"id": req.ID, "item": req.Item, "rule": req.Rule, "tool": req.Tool}),
		Decision: string(req.Status),
	}); err != nil {
		http.Error(w, "audit write failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account/approvals/"+req.ID, http.StatusSeeOther)
}
