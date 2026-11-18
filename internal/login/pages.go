package login

import (
	"html/template"
	"net/http"
	"net/url"
)

var pages = template.Must(template.New("").Parse(`
{{define "head"}}<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title><style>
:root{--bg:#fff;--fg:#222;--muted:#666;--line:#ddd;--err:#b00020;--btn:#222;--btnfg:#fff}
@media (prefers-color-scheme: dark){:root{--bg:#111;--fg:#eee;--muted:#999;--line:#333;--err:#ff6b81;--btn:#eee;--btnfg:#111}}
body{font:16px/1.5 system-ui,sans-serif;background:var(--bg);color:var(--fg);max-width:28rem;margin:4rem auto;padding:0 1rem}
.card{border:1px solid var(--line);border-radius:10px;padding:1.5rem}
input[type=email],input[type=text]{width:100%;padding:.6rem;font-size:1rem;box-sizing:border-box;margin:.5rem 0 1rem;background:var(--bg);color:var(--fg);border:1px solid var(--line);border-radius:6px}
button{padding:.6rem 1.2rem;font-size:1rem;border-radius:6px;border:1px solid var(--btn);background:var(--btn);color:var(--btnfg);cursor:pointer}
button.secondary{background:transparent;color:var(--fg)}
.err{color:var(--err)}.muted{color:var(--muted);font-size:.9rem}a{color:inherit}
hr{border:0;border-top:1px solid var(--line);margin:1.5rem 0}
table{width:100%;border-collapse:collapse;font-size:.95rem}td{padding:.4rem 0;border-bottom:1px solid var(--line);vertical-align:top}
</style></head><body><div class="card">{{end}}
{{define "foot"}}</div>
<script>
const dec = s => Uint8Array.from(atob(s.replace(/-/g,'+').replace(/_/g,'/') + '==='.slice((s.length+3)%4)), c => c.charCodeAt(0));
const enc = b => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'');
async function post(url, body) {
  const r = await fetch(url, {method:'POST', headers:{'Content-Type':'application/json'}, body: body ? JSON.stringify(body) : null});
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error || ('HTTP ' + r.status));
  return j;
}
function show(msg) { const e = document.getElementById('err'); if (e) e.textContent = msg; }
</script></body></html>{{end}}

{{define "login"}}{{template "head" .}}
<h2>Sign in</h2>
<p class="muted">to your assistant gateway</p>
<p id="err" class="err">{{.Error}}</p>
<button id="pk" type="button">Sign in with a passkey</button>
{{if .Email}}<hr>
<form method="post" action="/login/email">
<input type="hidden" name="next" value="{{.Next}}">
<label>Or email me a sign-in link<input type="email" name="email" autocomplete="email" required></label>
<button class="secondary">Send link</button>
</form>{{end}}
{{if .Password}}<hr><p class="muted">Owner? <a href="/login/password?next={{.Next}}">Use the admin password</a></p>{{end}}
<script>
document.getElementById('pk').onclick = async () => {
  show('');
  try {
    const opts = (await post('/login/passkey/begin')).publicKey;
    opts.challenge = dec(opts.challenge);
    (opts.allowCredentials || []).forEach(c => c.id = dec(c.id));
    const c = await navigator.credentials.get({publicKey: opts});
    await post('/login/passkey/finish', {id: c.id, rawId: enc(c.rawId), type: c.type, response: {
      clientDataJSON: enc(c.response.clientDataJSON), authenticatorData: enc(c.response.authenticatorData),
      signature: enc(c.response.signature), userHandle: c.response.userHandle ? enc(c.response.userHandle) : null}});
    location.href = {{.Next}};
  } catch (e) { show(e.name === 'NotAllowedError' ? 'Passkey sign-in was cancelled.' : e.message); }
};
</script>
{{template "foot" .}}{{end}}

{{define "message"}}{{template "head" .}}
<h2>{{.Title}}</h2><p>{{.Message}}</p>{{if .Retry}}<p><a href="/login">Back to sign in</a></p>{{end}}
{{template "foot" .}}{{end}}

{{define "setup"}}{{template "head" .}}
<h2>Set up your gateway</h2>
<p>The first account is the owner. The owner manages the gateway and invites everyone else.</p>
<p class="err">{{.Error}}</p>
<form method="post" action="/setup">
{{if .Next}}<input type="hidden" name="next" value="{{.Next}}">{{end}}
<label>Your email<input type="email" name="email" value="{{.Email}}" autocomplete="email" required></label>
{{if .Password}}<label>Admin password<input type="password" name="password" autocomplete="current-password" required style="width:100%;padding:.6rem;font-size:1rem;box-sizing:border-box;margin:.5rem 0 1rem"></label>
<button>Create owner account</button>
{{else if .Code}}<label>Setup code<input type="text" name="setup_code" autocomplete="off" required></label>
<p class="muted">The code is in the gateway's server log (for example <code>fly logs</code> or <code>docker compose logs</code>). Set ADMIN_PASSWORD to use that instead.</p>
<button>{{if .Mail}}Email me a link to finish{{else}}Create owner account{{end}}</button>
{{else if .Mail}}<button>Email me a link to finish</button>
{{else}}<button>Create owner account</button>{{end}}
</form>
{{template "foot" .}}{{end}}

{{define "invite"}}{{template "head" .}}
<h2>Join this gateway</h2>
<p>You've been invited as <b>{{.Email}}</b>. Next you'll add a passkey to sign in with.</p>
<form method="post" action="/invite"><input type="hidden" name="token" value="{{.Token}}"><button>Create my account</button></form>
{{template "foot" .}}{{end}}

{{define "users"}}{{template "head" .}}
<p class="muted"><a href="/account">← Your account</a></p>
<h2>Household</h2>
<p class="err">{{.Error}}</p>
{{if .Link}}<p>Invite link (works once, expires in 7 days){{if .Mail}}, also emailed{{end}}:</p>
<input type="text" readonly value="{{.Link}}" onclick="this.select()">{{end}}
<table>{{range .Users}}<tr><td>{{.Email}}<div class="muted">{{.Role}} · joined {{.Created.UTC.Format "2006-01-02"}}</div></td>
<td style="text-align:right">{{if ne .Role "owner"}}<form method="post" action="/account/household/remove" onsubmit="return confirm('Remove {{.Email}}? Their connected accounts and assistant connections are deleted too.')"><input type="hidden" name="id" value="{{.ID}}"><button class="secondary">Remove</button></form>{{end}}</td></tr>{{end}}
{{range .Invites}}<tr><td>{{.Email}}<div class="muted">invited · expires {{.Expires.UTC.Format "2006-01-02"}}</div></td>
<td style="text-align:right"><form method="post" action="/account/household/invite/revoke"><input type="hidden" name="hash" value="{{.Hash}}"><button class="secondary">Cancel</button></form></td></tr>{{end}}</table>
<hr>
<form method="post" action="/account/household/invite">
<label>Invite someone by email<input type="email" name="email" required></label>
<button>Create invite</button>
</form>
{{template "foot" .}}{{end}}

{{define "confirm"}}{{template "head" .}}
<h2>Sign in</h2><p>Continue to your assistant gateway.</p>
<form method="post" action="/login/email/confirm"><input type="hidden" name="token" value="{{.Token}}"><button>Sign in</button></form>
{{template "foot" .}}{{end}}

{{define "passkeys"}}{{template "head" .}}
<p class="muted"><a href="/account">← Your account</a></p>
<h2>Passkeys</h2>
<p class="muted">Signed in as {{.Email}}</p>
<p class="muted">Each passkey can sign in to this gateway. Add one per device or password manager.</p>
<table>{{range .Passkeys}}<tr><td>{{.Name}}<div class="muted">added {{.Created.UTC.Format "2006-01-02"}}{{if not .LastUsed.IsZero}}, last used {{.LastUsed.UTC.Format "2006-01-02"}}{{end}}</div></td>
<td style="text-align:right"><form method="post" action="/account/passkeys/delete" onsubmit="return confirm('Remove {{.Name}}?')"><input type="hidden" name="id" value="{{.ID}}"><button class="secondary">Remove</button></form></td></tr>
{{else}}<tr><td class="muted">No passkeys yet.</td></tr>{{end}}</table>
<hr>
<p id="err" class="err"></p>
<label>Name<input type="text" id="name" placeholder="e.g. MacBook, iPhone, 1Password" maxlength="80"></label>
<button id="add" type="button">Add a passkey</button>
<hr>
<form method="post" action="/logout"><button class="secondary">Sign out</button></form>
<script>
document.getElementById('add').onclick = async () => {
  show('');
  try {
    const opts = (await post('/account/passkeys/begin')).publicKey;
    opts.challenge = dec(opts.challenge);
    opts.user.id = dec(opts.user.id);
    (opts.excludeCredentials || []).forEach(c => c.id = dec(c.id));
    const c = await navigator.credentials.create({publicKey: opts});
    const name = encodeURIComponent(document.getElementById('name').value);
    await post('/account/passkeys/finish?name=' + name, {id: c.id, rawId: enc(c.rawId), type: c.type, response: {
      clientDataJSON: enc(c.response.clientDataJSON), attestationObject: enc(c.response.attestationObject),
      transports: c.response.getTransports ? c.response.getTransports() : []}});
    location.reload();
  } catch (e) { show(e.name === 'InvalidStateError' ? 'That device already has a passkey here.' : e.name === 'NotAllowedError' ? 'Cancelled.' : e.message); }
};
</script>
{{template "foot" .}}{{end}}
`))

func (s *Server) render(w http.ResponseWriter, status int, name string, data map[string]any) {
	noStore(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pages.ExecuteTemplate(w, name, data)
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-Fetch-Dest") == "iframe" {
		http.Error(w, "refusing to render in a frame", http.StatusForbidden)
		return
	}
	if o, err := s.Owner(); err == nil && o == nil {
		to := "/setup"
		if next := r.URL.Query().Get("next"); next != "" {
			to += "?next=" + url.QueryEscape(safeNext(next))
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, "login", map[string]any{
		"Title": "Sign in", "Next": safeNext(r.URL.Query().Get("next")),
		"Email": s.EmailEnabled(), "Password": s.cfg.CheckPassword != nil, "Usable": s.Usable(),
	})
}

func (s *Server) passkeysPage(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	pks, err := s.Passkeys(u.ID)
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	s.render(w, http.StatusOK, "passkeys", map[string]any{"Title": "Passkeys", "Passkeys": pks, "Email": u.Email})
}
