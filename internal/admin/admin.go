// Package admin serves the owner's pages: audit view, client list, and
// connected Google accounts. They need a sign-in session (internal/login) or
// the admin password over HTTP Basic.
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"html/template"
	"net/http"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/oauthserver"
)

type Admin struct {
	OAuth     *oauthserver.Server
	Audit     *audit.Log
	Google    *google.Accounts // nil when Google isn't configured
	Approvals *approval.Store
	Login     *login.Server
	Secure    bool // set cookies Secure (true when served over HTTPS)
}

func (a *Admin) Routes(mux *http.ServeMux) {
	mux.Handle("GET /admin", a.auth(http.HandlerFunc(a.home)))
	mux.Handle("GET /admin/audit", a.auth(http.HandlerFunc(a.audit)))
	mux.Handle("POST /admin/clients/revoke", a.auth(http.HandlerFunc(a.revoke)))
	mux.Handle("GET /admin/google", a.auth(http.HandlerFunc(a.googleStart)))
	mux.Handle("GET /admin/google/callback", a.auth(http.HandlerFunc(a.googleCallback)))
	mux.Handle("POST /admin/google/default", a.auth(http.HandlerFunc(a.googleDefault)))
	mux.Handle("POST /admin/google/disconnect", a.auth(http.HandlerFunc(a.googleDisconnect)))
	mux.Handle("GET /admin/approvals/{id}", a.auth(http.HandlerFunc(a.approvalPage)))
	mux.Handle("POST /admin/approvals/{id}", a.auth(http.HandlerFunc(a.approvalDecide)))
}

// Protect wraps a handler so only the signed-in owner reaches it.
func (a *Admin) Protect(next http.Handler) http.Handler { return a.auth(next) }

func (a *Admin) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signedIn := a.Login != nil && a.Login.Authenticated(r)
		if !signedIn {
			_, pw, ok := r.BasicAuth()
			switch {
			case ok && a.OAuth.CheckPassword(pw):
				// Basic auth still works, for scripts and as a fallback.
			case !ok && a.Login != nil && (a.Login.Usable() || !a.OAuth.HasPassword()):
				next := r.URL.RequestURI()
				if r.Method != http.MethodGet {
					next = "/admin"
				}
				http.Redirect(w, r, a.Login.LoginURL(next), http.StatusSeeOther)
				return
			default:
				w.Header().Set("WWW-Authenticate", `Basic realm="assistant-gateway admin"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		// Browsers replay Basic credentials on cross-site form posts, so
		// state-changing requests must come from our own pages.
		if r.Method == http.MethodPost {
			if o := r.Header.Get("Origin"); o != "" && o != "https://"+r.Host && o != "http://"+r.Host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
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
.wrap{overflow-x:auto}
nav form{display:inline}nav button{font:inherit;background:none;border:0;padding:0;color:inherit;text-decoration:underline;cursor:pointer}
</style></head><body><nav><a href="/admin">Overview</a><a href="/admin/audit">Audit log</a><a href="/admin/passkeys">Passkeys</a><form method="post" action="/logout"><button>Sign out</button></form></nav>{{end}}

{{define "home"}}{{template "head" .}}
<h1>Assistant gateway</h1>
<h2>Google</h2>
{{if not .GoogleConfigured}}<p class="muted">Not configured (set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET).</p>
{{else}}
{{if .GoogleImportPending}}<p class="withheld">Importing the Google account connected by an earlier version{{if .GoogleImportErr}}: {{.GoogleImportErr}}{{end}}. It finishes on the first mail or calendar call.</p>{{end}}
{{if .GoogleErr}}<p class="deny">{{.GoogleErr}}</p>{{end}}
<div class="wrap"><table><tr><th>Account</th><th>Connected</th><th></th><th></th></tr>
{{range .GoogleAccounts}}<tr><td>{{.Account}}{{with .Name}} <span class="muted">({{.}})</span>{{end}}{{if .Default}} <span class="muted">(default)</span>{{end}}</td><td>{{.CreatedAt.UTC.Format "2006-01-02"}}</td>
<td>{{if not .Default}}<form method="post" action="/admin/google/default"><input type="hidden" name="id" value="{{.ID}}"><button>Make default</button></form>{{end}}</td>
<td><form method="post" action="/admin/google/disconnect" onsubmit="return confirm('Disconnect {{.Account}}? Its token is deleted here and its access revoked at Google.')"><input type="hidden" name="id" value="{{.ID}}"><button>Disconnect</button></form></td></tr>
{{else}}<tr><td colspan="4" class="muted">No accounts connected.</td></tr>{{end}}
</table></div>
<p><a href="/admin/google">Connect a Google account</a> <span class="muted">(reconnecting an existing account refreshes its token)</span></p>{{end}}
{{if .Approvals}}<h2>Waiting for your approval</h2><ul>{{range .Approvals}}<li><a href="/admin/approvals/{{.ID}}">{{.ClientName}}: {{.Rule}}{{with index .Summary "subject"}}, {{.}}{{end}}</a></li>{{end}}</ul>{{end}}
<h2>Registered clients</h2>
<div class="wrap"><table><tr><th>Name</th><th>Client ID</th><th>Registered</th><th>Calls</th><th>Last call</th><th></th></tr>
{{range .Clients}}<tr><td>{{.Name}}</td><td><a href="/admin/audit?client={{.ID}}">{{.ID}}</a></td><td>{{.CreatedAt}}</td>
<td>{{index $.Calls .ID}}</td><td>{{index $.Last .ID}}</td>
<td><form method="post" action="/admin/clients/revoke" onsubmit="return confirm('Revoke {{.Name}}? It will need to reconnect.')"><input type="hidden" name="client_id" value="{{.ID}}"><button>Revoke</button></form></td></tr>
{{else}}<tr><td colspan="6" class="muted">No clients yet.</td></tr>{{end}}
</table></div>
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
<h1>Audit log {{if .Client}}<span class="muted">for {{.Client}}</span> <a href="/admin/audit">(all)</a>{{end}}</h1>
<p class="muted">Latest {{len .Entries}} calls, newest first.</p>
<div class="wrap"><table><tr><th>Time (UTC)</th><th>Client</th><th>Tool</th><th>Args</th><th>Decision</th><th>Items</th><th>Bytes</th><th>Redactions</th><th>ms</th></tr>
{{range .Entries}}<tr><td>{{.Time.UTC.Format "2006-01-02 15:04:05"}}</td>
<td><a href="/admin/audit?client={{.ClientID}}">{{.ClientName}}</a><div class="muted">{{.Profile}}</div></td>
<td>{{.Tool}}</td><td class="args">{{.Args}}</td>
<td class="{{.Decision}}">{{.Decision}}{{if .Reason}}<div class="muted">{{.Reason}}</div>{{end}}</td>
<td>{{.ResultN}}</td><td>{{.ResultB}}</td><td class="args">{{.Redactions}}</td><td>{{.DurationMS}}</td></tr>
{{else}}<tr><td colspan="9" class="muted">No calls yet.</td></tr>{{end}}
</table></div></body></html>{{end}}
`))

func (a *Admin) home(w http.ResponseWriter, r *http.Request) {
	clients, err := a.OAuth.Clients()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	sums, _ := a.Audit.Clients()
	calls, last := map[string]int{}, map[string]string{}
	for _, s := range sums {
		calls[s.ClientID], last[s.ClientID] = s.Calls, s.Last
	}
	data := map[string]any{
		"Title": "Assistant gateway", "Clients": clients, "Calls": calls, "Last": last,
		"GoogleConfigured": a.Google != nil, "Approvals": a.pending(),
	}
	if a.Google != nil {
		accts, err := a.Google.List(r.Context())
		if err != nil {
			data["GoogleErr"] = err.Error()
		}
		data["GoogleAccounts"] = accts
		data["GoogleImportPending"], data["GoogleImportErr"] = a.Google.LegacyImportPending()
	}
	_ = tmpl.ExecuteTemplate(w, "home", data)
}

func (a *Admin) audit(w http.ResponseWriter, r *http.Request) {
	client := r.URL.Query().Get("client")
	entries, err := a.Audit.Recent(client, 200)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_ = tmpl.ExecuteTemplate(w, "audit", map[string]any{"Title": "Audit log", "Entries": entries, "Client": client})
}

func (a *Admin) revoke(w http.ResponseWriter, r *http.Request) {
	if err := a.OAuth.RevokeClient(r.FormValue("client_id")); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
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
		http.Error(w, "state mismatch; start again at /admin/google", http.StatusBadRequest)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		http.Error(w, "Google returned error: "+e, http.StatusBadRequest)
		return
	}
	if _, err := a.Google.Exchange(r.Context(), r.URL.Query().Get("code")); err != nil {
		http.Error(w, "connecting Google failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *Admin) googleDefault(w http.ResponseWriter, r *http.Request) {
	a.googleChange(w, r, a.Google.SetDefault)
}

func (a *Admin) googleDisconnect(w http.ResponseWriter, r *http.Request) {
	a.googleChange(w, r, a.Google.Disconnect)
}

func (a *Admin) googleChange(w http.ResponseWriter, r *http.Request, change func(id string) error) {
	if a.Google == nil {
		http.Error(w, "Google is not configured", http.StatusNotFound)
		return
	}
	if err := change(r.FormValue("id")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *Admin) pending() []approval.Request {
	if a.Approvals == nil {
		return nil
	}
	return a.Approvals.Pending()
}

func (a *Admin) approvalPage(w http.ResponseWriter, r *http.Request) {
	if a.Approvals == nil {
		http.NotFound(w, r)
		return
	}
	req, err := a.Approvals.Get(r.PathValue("id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	_ = tmpl.ExecuteTemplate(w, "approval", map[string]any{"Title": "Approve access", "Req": req, "Grant": approval.GrantTTL.String()})
}

func (a *Admin) approvalDecide(w http.ResponseWriter, r *http.Request) {
	if a.Approvals == nil {
		http.NotFound(w, r)
		return
	}
	approve := r.FormValue("decision") == "approve"
	req, err := a.Approvals.Decide(r.PathValue("id"), approve)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := a.Audit.Record(audit.Entry{
		ClientID: req.ClientID, ClientName: req.ClientName, Profile: "-", Tool: "approval",
		Args:     audit.JSON(map[string]string{"id": req.ID, "item": req.Item, "rule": req.Rule, "tool": req.Tool}),
		Decision: string(req.Status),
	}); err != nil {
		http.Error(w, "audit write failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/approvals/"+req.ID, http.StatusSeeOther)
}
