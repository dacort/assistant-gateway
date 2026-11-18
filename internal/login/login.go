// Package login holds the gateway's users and signs them in with a passkey or
// a one-time link emailed to their address, keeping a session cookie.
//
// The first account created (at /setup) is the owner, who administers the
// gateway and invites everyone else. ADMIN_PASSWORD, when set, is the owner's
// fallback credential and guards /setup.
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
	PublicURL string // e.g. https://gateway.example.com
	// OwnerEmail, if set, is the only address that may claim ownership at /setup.
	OwnerEmail string
	Mailer     Mailer // nil disables email sign-in and emailed invites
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

	// OnRemoveUser runs after a user is removed, so other stores can drop
	// that user's tokens and connections.
	OnRemoveUser func(userID string)
	// OnOwnerCreated runs once, when setup creates the owner, so stores can
	// hand the owner the data from before users existed.
	OnOwnerCreated func(userID string)

	mu         sync.Mutex
	ceremonies map[string]ceremony // WebAuthn challenges in flight, by cookie value
	sends      []time.Time         // recent sign-in emails, for rate limiting
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL UNIQUE COLLATE NOCASE,
  role TEXT NOT NULL,
  handle BLOB NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS invites (
  token_hash TEXT PRIMARY KEY,
  email TEXT NOT NULL COLLATE NOCASE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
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

// Columns added after the first release of these tables. An empty user_id
// belongs to the owner (single-owner data from before users existed).
var addedColumns = []struct{ table, column, def string }{
	{"sessions", "user_id", "TEXT NOT NULL DEFAULT ''"},
	{"email_links", "user_id", "TEXT NOT NULL DEFAULT ''"},
	{"email_links", "email", "TEXT NOT NULL DEFAULT ''"},
	{"passkeys", "user_id", "TEXT NOT NULL DEFAULT ''"},
}

func migrate(db *sql.DB) error {
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	for _, c := range addedColumns {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.column + ` ` + c.def); err != nil {
				return err
			}
		}
	}
	// Sessions from before users existed can't say whose they are.
	_, err := db.Exec(`DELETE FROM sessions WHERE user_id = ''`)
	return err
}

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
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Server{cfg: cfg, db: db, wa: wa, origin: origin, secure: u.Scheme == "https",
		ceremonies: map[string]ceremony{}}, nil
}

func (s *Server) Close() error { return s.db.Close() }

// EmailEnabled reports whether sign-in links and invites can be emailed.
func (s *Server) EmailEnabled() bool { return s.cfg.Mailer != nil }

// Usable reports whether the browser sign-in flow should be offered instead
// of a bare password prompt: there's an owner to sign in as, or none yet
// (so /setup is the way in).
func (s *Server) Usable() bool {
	if o, err := s.Owner(); err != nil || o == nil || s.EmailEnabled() {
		return true
	}
	n, _ := s.passkeyCount()
	return n > 0
}

// Routes mounts the sign-in, account and user-admin pages. member wraps pages
// for any signed-in user; owner wraps pages only the owner may use.
func (s *Server) Routes(mux *http.ServeMux, member, owner func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /setup", s.setupPage)
	mux.HandleFunc("POST /setup", s.setup)
	mux.HandleFunc("GET /invite", s.invitePage)
	mux.HandleFunc("POST /invite", s.acceptInvite)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login/email", s.sendLink)
	mux.HandleFunc("GET /login/email", s.confirmLink)
	mux.HandleFunc("POST /login/email/confirm", s.useLink)
	mux.HandleFunc("POST /login/passkey/begin", s.passkeyLoginBegin)
	mux.HandleFunc("POST /login/passkey/finish", s.passkeyLoginFinish)
	mux.HandleFunc("GET /login/password", s.passwordLogin)
	mux.HandleFunc("POST /logout", s.logout)
	mux.Handle("GET /account/passkeys", member(http.HandlerFunc(s.passkeysPage)))
	mux.Handle("POST /account/passkeys/begin", member(http.HandlerFunc(s.registerBegin)))
	mux.Handle("POST /account/passkeys/finish", member(http.HandlerFunc(s.registerFinish)))
	mux.Handle("POST /account/passkeys/delete", member(http.HandlerFunc(s.deletePasskey)))
	mux.Handle("GET /account/household", owner(http.HandlerFunc(s.usersPage)))
	mux.Handle("POST /account/household/invite", owner(http.HandlerFunc(s.invite)))
	mux.Handle("POST /account/household/invite/revoke", owner(http.HandlerFunc(s.revokeInvite)))
	mux.Handle("POST /account/household/remove", owner(http.HandlerFunc(s.removeUser)))
}

// SessionUser returns the user signed in on this request, if any.
func (s *Server) SessionUser(r *http.Request) *User {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	var id string
	var exp int64
	err = s.db.QueryRow(`SELECT user_id, expires_at FROM sessions WHERE token_hash = ?`, hash(c.Value)).Scan(&id, &exp)
	if err != nil || time.Now().Unix() >= exp {
		return nil
	}
	u, err := s.User(id)
	if err != nil {
		return nil
	}
	return u
}

// SessionUserID is SessionUser's ID, for packages that only need that.
func (s *Server) SessionUserID(r *http.Request) (string, bool) {
	if u := s.SessionUser(r); u != nil {
		return u.ID, true
	}
	return "", false
}

// Authenticated reports whether the request carries a live session.
func (s *Server) Authenticated(r *http.Request) bool { return s.SessionUser(r) != nil }

// LoginURL is the sign-in page that returns to next afterwards.
func (s *Server) LoginURL(next string) string {
	return "/login?next=" + url.QueryEscape(safeNext(next))
}

func (s *Server) startSession(w http.ResponseWriter, userID, method string) error {
	tok := randToken()
	now := time.Now()
	if _, err := s.db.Exec(`INSERT INTO sessions (token_hash, method, created_at, expires_at, user_id) VALUES (?, ?, ?, ?, ?)`,
		hash(tok), method, now.Unix(), now.Add(sessionTTL).Unix(), userID); err != nil {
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
// prompt asks for it) for an owner session. It's the owner's way in before
// any passkey exists when email isn't set up.
func (s *Server) passwordLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.CheckPassword == nil {
		http.Error(w, "password sign-in is not enabled", http.StatusNotFound)
		return
	}
	o, err := s.Owner()
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	if o == nil {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	_, pw, ok := r.BasicAuth()
	if !ok || !s.cfg.CheckPassword(pw) {
		w.Header().Set("WWW-Authenticate", `Basic realm="assistant-gateway admin"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := s.startSession(w, o.ID, "password"); err != nil {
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
		return "/account"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/account"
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
