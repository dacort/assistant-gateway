// Package admin serves the password-protected pages: audit view, client
// list, and the one-time Google connection flow.
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"html/template"
	"net/http"

	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/oauthserver"
)

type Admin struct {
	OAuth  *oauthserver.Server
	Audit  *audit.Log
	Google *google.Client
	Secure bool // set cookies Secure (true when served over HTTPS)
}

func (a *Admin) Routes(mux *http.ServeMux) {
	mux.Handle("GET /admin", a.auth(http.HandlerFunc(a.home)))
	mux.Handle("GET /admin/audit", a.auth(http.HandlerFunc(a.audit)))
	mux.Handle("POST /admin/clients/revoke", a.auth(http.HandlerFunc(a.revoke)))
	mux.Handle("GET /admin/google", a.auth(http.HandlerFunc(a.googleStart)))
	mux.Handle("GET /admin/google/callback", a.auth(http.HandlerFunc(a.googleCallback)))
}

func (a *Admin) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pw, ok := r.BasicAuth()
		if !ok || !a.OAuth.CheckPassword(pw) {
			w.Header().Set("WWW-Authenticate", `Basic realm="assistant-gateway admin"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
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
.deny,.error{color:var(--deny)}.withheld{color:var(--warn)}.allow{color:var(--ok)}.muted{color:var(--muted)}
.wrap{overflow-x:auto}
</style></head><body><nav><a href="/admin">Overview</a><a href="/admin/audit">Audit log</a></nav>{{end}}

{{define "home"}}{{template "head" .}}
<h1>Assistant gateway</h1>
<h2>Google</h2>
{{if not .GoogleConfigured}}<p class="muted">Not configured (set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET).</p>
{{else if .GoogleConnected}}<p class="allow">Connected.</p><p><a href="/admin/google">Reconnect</a></p>
{{else}}<p class="deny">Not connected.</p><p><a href="/admin/google">Connect Google account</a></p>{{end}}
<h2>Registered clients</h2>
<div class="wrap"><table><tr><th>Name</th><th>Client ID</th><th>Registered</th><th>Calls</th><th>Last call</th><th></th></tr>
{{range .Clients}}<tr><td>{{.Name}}</td><td><a href="/admin/audit?client={{.ID}}">{{.ID}}</a></td><td>{{.CreatedAt}}</td>
<td>{{index $.Calls .ID}}</td><td>{{index $.Last .ID}}</td>
<td><form method="post" action="/admin/clients/revoke" onsubmit="return confirm('Revoke {{.Name}}? It will need to reconnect.')"><input type="hidden" name="client_id" value="{{.ID}}"><button>Revoke</button></form></td></tr>
{{else}}<tr><td colspan="6" class="muted">No clients yet.</td></tr>{{end}}
</table></div>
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
	_ = tmpl.ExecuteTemplate(w, "home", map[string]any{
		"Title": "Assistant gateway", "Clients": clients, "Calls": calls, "Last": last,
		"GoogleConfigured": a.Google != nil, "GoogleConnected": a.Google != nil && a.Google.Connected(),
	})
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
	if err := a.Google.Exchange(r.Context(), r.URL.Query().Get("code")); err != nil {
		http.Error(w, "token exchange failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}
