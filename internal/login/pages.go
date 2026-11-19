package login

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/dacort/assistant-gateway/internal/web"
)

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name, title, errMsg string, data any) {
	noStore(w)
	page := web.Page{Title: title, Error: errMsg, Data: data}
	if u := UserFrom(r.Context()); u != nil {
		page.Me = &web.Viewer{Email: u.Email, IsOwner: u.IsOwner()}
	}
	v := s.cfg.Web
	if v == nil {
		v = web.Default()
	}
	v.Render(w, r, status, name, page)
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
	s.render(w, r, http.StatusOK, "login", "Sign in", "", web.LoginView{Next: safeNext(r.URL.Query().Get("next")),
		Email: s.EmailEnabled(), Password: s.cfg.CheckPassword != nil})
}

func (s *Server) passkeysPage(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	pks, err := s.Passkeys(u.ID)
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	v := web.PasskeysView{Email: u.Email}
	for _, p := range pks {
		v.Passkeys = append(v.Passkeys, web.Passkey{ID: p.ID, Name: p.Name, Created: p.Created, LastUsed: p.LastUsed})
	}
	s.render(w, r, http.StatusOK, "passkeys", "Passkeys", "", v)
}

// Landing is the front page at /: what the gateway is, the MCP URL to give
// assistants, and sign-in. Clients that don't ask for HTML (curl, health
// checks) get the old one-line answer.
func (s *Server) Landing(mcpURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "text/html") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write([]byte("assistant-gateway: MCP endpoint at " + mcpURL + "\n"))
			return
		}
		owner, err := s.Owner()
		if err != nil {
			http.Error(w, "server error", http.StatusInternalServerError)
			return
		}
		v := web.LandingView{MCPURL: mcpURL, SetUp: owner != nil, HomeURL: "/account",
			Login: web.LoginView{Next: "/account", Email: s.EmailEnabled(), Password: s.cfg.CheckPassword != nil}}
		noStore(w)
		page := web.Page{Title: "Private assistant gateway", Path: "/", Data: v}
		if u := s.SessionUser(r); u != nil {
			page.Me = &web.Viewer{Email: u.Email, IsOwner: u.IsOwner()}
		}
		rd := s.cfg.Web
		if rd == nil {
			rd = web.Default()
		}
		rd.Render(w, r, http.StatusOK, "landing", page)
	}
}
