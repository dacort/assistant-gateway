// Package login signs the gateway's owner in with a passkey, or with a
// one-time link emailed to the owner's address, and keeps a session cookie.
// The session gates the OAuth consent page and the admin pages, in place of
// typing ADMIN_PASSWORD each time. The password still works as a fallback.
package login

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	_ "modernc.org/sqlite"
)

const (
	sessionCookie = "gw_session"
	sessionTTL    = 30 * 24 * time.Hour
	linkTTL       = 15 * time.Minute
	ceremonyTTL   = 5 * time.Minute
)

type Config struct {
	PublicURL  string // e.g. https://gateway.example.com
	OwnerEmail string // where sign-in links go; empty disables email sign-in
	Mailer     Mailer // nil disables email sign-in
	// CheckPassword verifies ADMIN_PASSWORD (with its lockout). Nil means
	// there is no password fallback.
	CheckPassword func(string) bool
}

type Server struct {
	cfg    Config
	db     *sql.DB
	wa     *webauthn.WebAuthn
	origin string
	secure bool

	mu         sync.Mutex
	ceremonies map[string]ceremony // WebAuthn challenges in flight, by cookie value
	sends      []time.Time         // recent sign-in emails, for rate limiting
}

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
  token_hash TEXT PRIMARY KEY,
  method TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS email_links (
  token_hash TEXT PRIMARY KEY,
  next TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS passkeys (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  credential TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL DEFAULT 0
);
`

func New(dbPath string, cfg Config) (*Server, error) {
	u, err := url.Parse(strings.TrimRight(cfg.PublicURL, "/"))
	if err != nil || u.Host == "" {
		return nil, errors.New("login: PUBLIC_URL must be an absolute URL")
	}
	origin := u.Scheme + "://" + u.Host
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "Assistant gateway",
		RPOrigins:     []string{origin},
	})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Server{cfg: cfg, db: db, wa: wa, origin: origin, secure: u.Scheme == "https",
		ceremonies: map[string]ceremony{}}, nil
}

func (s *Server) Close() error { return s.db.Close() }

// EmailEnabled reports whether sign-in links can be sent.
func (s *Server) EmailEnabled() bool { return s.cfg.OwnerEmail != "" && s.cfg.Mailer != nil }

// Usable reports whether there is any way to sign in other than the admin
// password: a registered passkey, or email links.
func (s *Server) Usable() bool {
	if s.EmailEnabled() {
		return true
	}
	n, _ := s.passkeyCount()
	return n > 0
}

// Routes mounts the sign-in pages. protect wraps the pages that need an
// existing sign-in (managing passkeys).
func (s *Server) Routes(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login/email", s.sendLink)
	mux.HandleFunc("GET /login/email", s.confirmLink)
	mux.HandleFunc("POST /login/email/confirm", s.useLink)
	mux.HandleFunc("POST /login/passkey/begin", s.passkeyLoginBegin)
	mux.HandleFunc("POST /login/passkey/finish", s.passkeyLoginFinish)
	mux.HandleFunc("GET /login/password", s.passwordLogin)
	mux.HandleFunc("POST /logout", s.logout)
	mux.Handle("GET /admin/passkeys", protect(http.HandlerFunc(s.passkeysPage)))
	mux.Handle("POST /admin/passkeys/begin", protect(http.HandlerFunc(s.registerBegin)))
	mux.Handle("POST /admin/passkeys/finish", protect(http.HandlerFunc(s.registerFinish)))
	mux.Handle("POST /admin/passkeys/delete", protect(http.HandlerFunc(s.deletePasskey)))
}

// Authenticated reports whether the request carries a live session.
func (s *Server) Authenticated(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	var exp int64
	err = s.db.QueryRow(`SELECT expires_at FROM sessions WHERE token_hash = ?`, hash(c.Value)).Scan(&exp)
	return err == nil && time.Now().Unix() < exp
}

// LoginURL is the sign-in page that returns to next afterwards.
func (s *Server) LoginURL(next string) string {
	return "/login?next=" + url.QueryEscape(safeNext(next))
}

func (s *Server) startSession(w http.ResponseWriter, method string) error {
	tok := randToken()
	now := time.Now()
	if _, err := s.db.Exec(`INSERT INTO sessions VALUES (?, ?, ?, ?)`, hash(tok), method, now.Unix(), now.Add(sessionTTL).Unix()); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now.Unix())
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode})
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// passwordLogin trades the admin password (HTTP Basic, so the browser's own
// prompt asks for it) for a session. It's how you get in before any passkey
// exists when email isn't set up.
func (s *Server) passwordLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.CheckPassword == nil {
		http.Error(w, "password sign-in is not enabled", http.StatusNotFound)
		return
	}
	_, pw, ok := r.BasicAuth()
	if !ok || !s.cfg.CheckPassword(pw) {
		w.Header().Set("WWW-Authenticate", `Basic realm="assistant-gateway admin"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := s.startSession(w, "password"); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
}

// sameOrigin rejects state-changing requests sent from other sites. Browsers
// send Origin on POST; a missing Origin (non-browser client) is let through
// because those don't carry the session cookie by accident.
func (s *Server) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return o == "" || o == s.origin
}

// safeNext keeps redirects on this site: a path, never a scheme or host.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/admin"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/admin"
	}
	return next
}

func randToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
}
