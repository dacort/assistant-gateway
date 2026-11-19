package login

import (
	"net/http"
	"net/url"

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

// FrontPage is sign-in at /, returning to / afterwards.
func (s *Server) FrontPage(w http.ResponseWriter, r *http.Request) {
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("next", "/")
	r2.URL.RawQuery = q.Encode()
	s.loginPage(w, r2)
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
