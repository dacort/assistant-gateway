// Package oauthserver is a minimal OAuth 2.1 authorization server for MCP
// clients: dynamic client registration, authorization code + PKCE (S256),
// refresh-token rotation. Consent needs the owner to be signed in (passkey or
// email link, see internal/login), or the admin password as a fallback.
package oauthserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/sqlitedb"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/dacort/assistant-gateway/internal/web"
)

const (
	Scope           = "mcp"
	codeTTL         = 10 * time.Minute
	accessTokenTTL  = time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour

	unapprovedClientTTL     = 24 * time.Hour
	maxRegistrationsPerHour = 100
)

type Server struct {
	db            *sql.DB
	issuer        string // public base URL, no trailing slash
	adminPassword string

	login Authenticator // nil: password-only consent
	web   *web.Renderer // nil: the base theme

	mu       sync.Mutex
	failures []time.Time
}

// Authenticator is user sign-in (internal/login).
type Authenticator interface {
	// SessionUserID is the signed-in user on this request, if any.
	SessionUserID(r *http.Request) (string, bool)
	LoginURL(next string) string
	// Usable reports whether browser sign-in should be offered instead of
	// asking for the admin password.
	Usable() bool
	// OwnerID is the owner's user ID ("" before setup). The admin password
	// acts as the owner, and data from before users existed is the owner's.
	OwnerID() string
	// UserEmail is false once a user has been removed.
	UserEmail(id string) (string, bool)
}

// SetLogin turns on per-user consent: a signed-in user approves clients for
// themselves, without typing the password.
func (s *Server) SetLogin(a Authenticator) { s.login = a }

// SetWeb sets the theme renderer for the consent page.
func (s *Server) SetWeb(v *web.Renderer) { s.web = v }

func (s *Server) sessionUser(r *http.Request) (string, bool) {
	if s.login == nil {
		return "", false
	}
	return s.login.SessionUserID(r)
}

// userOf maps a stored user_id to a user, treating rows from before users
// existed ("") as the owner's.
func (s *Server) userOf(id string) string {
	if id == "" && s.login != nil {
		return s.login.OwnerID()
	}
	return id
}

const schema = `
CREATE TABLE IF NOT EXISTS clients (
  client_id TEXT PRIMARY KEY,
  secret_hash TEXT NOT NULL,
  name TEXT NOT NULL,
  redirect_uris TEXT NOT NULL,
  auth_method TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS codes (
  code_hash TEXT PRIMARY KEY,
  client_id TEXT NOT NULL,
  redirect_uri TEXT NOT NULL,
  challenge TEXT NOT NULL,
  scope TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tokens (
  token_hash TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  client_id TEXT NOT NULL,
  scope TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
`

func New(dbPath, issuer, adminPassword string) (*Server, error) {
	// user_id was added once there were users. "" means the owner.
	const userID = "TEXT NOT NULL DEFAULT ''"
	db, err := sqlitedb.Open(dbPath, schema,
		sqlitedb.Col("clients", "user_id", userID), sqlitedb.Col("codes", "user_id", userID), sqlitedb.Col("tokens", "user_id", userID))
	if err != nil {
		return nil, err
	}
	return &Server{db: db, issuer: strings.TrimRight(issuer, "/"), adminPassword: adminPassword}, nil
}

func (s *Server) Close() error { return s.db.Close() }

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.metadata)
	// Some clients (ChatGPT among them) probe OIDC discovery first.
	mux.HandleFunc("GET /.well-known/openid-configuration", s.metadata)
	mux.HandleFunc("POST /register", s.register)
	mux.HandleFunc("GET /authorize", s.authorizeForm)
	mux.HandleFunc("POST /authorize", s.authorizeSubmit)
	mux.HandleFunc("POST /token", s.token)
}

func (s *Server) metadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.issuer + "/authorize",
		"token_endpoint":                                 s.issuer + "/token",
		"registration_endpoint":                          s.issuer + "/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"scopes_supported":                               []string{Scope},
		"authorization_response_iss_parameter_supported": true,
	})
}

type Client struct {
	UserID       string // who approved it; "" until first approval
	ID           string
	SecretHash   string
	Name         string
	RedirectURIs []string
	AuthMethod   string
	CreatedAt    string
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs            []string `json:"redirect_uris"`
		ClientName              string   `json:"client_name"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "bad JSON")
		return
	}
	if len(req.RedirectURIs) == 0 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris required")
		return
	}
	for _, u := range req.RedirectURIs {
		if !validRedirect(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect URIs must be https or loopback http: "+u)
			return
		}
	}
	method := req.TokenEndpointAuthMethod
	switch method {
	case "":
		method = "none"
	case "none", "client_secret_post", "client_secret_basic":
	default:
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "unnamed client"
	}
	if len(name) > 100 {
		name = name[:100]
	}
	// Registration is open to anyone, so keep unapproved clients from piling
	// up: drop those that never got a code or token within a day, and cap new
	// registrations per hour.
	now := time.Now().UTC()
	_, _ = s.db.Exec(`DELETE FROM clients WHERE user_id = '' AND created_at < ?
	  AND client_id NOT IN (SELECT client_id FROM tokens UNION SELECT client_id FROM codes)`,
		now.Add(-unapprovedClientTTL).Format(time.RFC3339))
	var recent int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM clients WHERE created_at >= ?`, now.Add(-time.Hour).Format(time.RFC3339)).Scan(&recent); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if recent >= maxRegistrationsPerHour {
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many client registrations; try again later")
		return
	}
	id := randToken(16)
	var secret, secretHash string
	if method != "none" {
		secret = randToken(32)
		secretHash = hash(secret)
	}
	uris, _ := json.Marshal(req.RedirectURIs)
	if _, err := s.db.Exec(`INSERT INTO clients (client_id, secret_hash, name, redirect_uris, auth_method, created_at) VALUES (?,?,?,?,?,?)`, id, secretHash, name, string(uris), method, now.Format(time.RFC3339)); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	resp := map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        now.Unix(),
		"client_name":                name,
		"redirect_uris":              req.RedirectURIs,
		"token_endpoint_auth_method": method,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	}
	if secret != "" {
		resp["client_secret"] = secret
		resp["client_secret_expires_at"] = 0
	}
	writeJSON(w, http.StatusCreated, resp)
}

func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return u.Host != ""
	}
	if u.Scheme == "http" {
		return isLoopback(u.Hostname())
	}
	return false
}

// assistantHosts are where Claude and ChatGPT receive authorization codes.
// Others still work, with a warning on the consent page. Match hosts exactly:
// a subdomain may serve other people's content.
var assistantHosts = []string{"claude.ai", "claude.com", "chatgpt.com"}

type hostTrust int

const (
	hostUnknown hostTrust = iota
	hostAssistant
	hostLoopback
)

// redirectHost is the host that would receive the authorization code. Unlike
// the client's name, the client can't make it up.
func redirectHost(raw string) (string, hostTrust) {
	u, err := url.Parse(raw)
	if err != nil {
		return raw, hostUnknown
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case isLoopback(h):
		return u.Host, hostLoopback
	case slices.Contains(assistantHosts, h):
		return u.Host, hostAssistant
	}
	return u.Host, hostUnknown
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

func (s *Server) GetClient(id string) (*Client, error) {
	var c Client
	var uris string
	err := s.db.QueryRow(`SELECT client_id, secret_hash, name, redirect_uris, auth_method, created_at, user_id FROM clients WHERE client_id=?`, id).
		Scan(&c.ID, &c.SecretHash, &c.Name, &uris, &c.AuthMethod, &c.CreatedAt, &c.UserID)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(uris), &c.RedirectURIs)
	return &c, nil
}

// Clients lists approved clients, for one user or ("" ) everyone.
// Registered-but-never-approved clients are left out.
func (s *Server) Clients(userID string) ([]Client, error) {
	rows, err := s.db.Query(`SELECT client_id, name, auth_method, created_at, user_id FROM clients
	  WHERE client_id IN (SELECT client_id FROM tokens UNION SELECT client_id FROM codes) OR user_id != ''
	  ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Client
	for rows.Next() {
		var c Client
		if err := rows.Scan(&c.ID, &c.Name, &c.AuthMethod, &c.CreatedAt, &c.UserID); err != nil {
			return nil, err
		}
		c.UserID = s.userOf(c.UserID)
		if userID == "" || c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// ClientOwner is the user a client belongs to ("" if not approved yet).
func (s *Server) ClientOwner(clientID string) string {
	c, err := s.GetClient(clientID)
	if err != nil {
		return ""
	}
	return s.userOf(c.UserID)
}

// RevokeUser deletes every client a removed user approved, and their tokens.
func (s *Server) RevokeUser(userID string) error {
	cs, err := s.Clients(userID)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if err := s.RevokeClient(c.ID); err != nil {
			return err
		}
	}
	return nil
}

// RevokeClient deletes the client and every token it holds.
func (s *Server) RevokeClient(id string) error {
	if _, err := s.db.Exec(`DELETE FROM tokens WHERE client_id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM clients WHERE client_id=?`, id)
	return err
}

type authzParams struct {
	ClientID, RedirectURI, State, Challenge, Scope string
}

// validateAuthz checks everything that must hold before we either show the
// consent page or redirect back. Errors before the redirect URI is trusted
// are shown on-page rather than redirected, per OAuth 2.1 §4.1.2.1.
func (s *Server) validateAuthz(v url.Values) (*authzParams, *Client, string) {
	p := &authzParams{
		ClientID:    v.Get("client_id"),
		RedirectURI: v.Get("redirect_uri"),
		State:       v.Get("state"),
		Challenge:   v.Get("code_challenge"),
		Scope:       v.Get("scope"),
	}
	c, err := s.GetClient(p.ClientID)
	if err != nil {
		return nil, nil, "unknown client"
	}
	if p.RedirectURI == "" && len(c.RedirectURIs) == 1 {
		p.RedirectURI = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, p.RedirectURI) {
		return nil, nil, "redirect_uri does not match registration"
	}
	return p, c, ""
}

func (s *Server) authorizeForm(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, c, msg := s.validateAuthz(q)
	if msg != "" {
		http.Error(w, "authorization request rejected: "+msg, http.StatusBadRequest)
		return
	}
	if q.Get("response_type") != "code" {
		s.requestError(w, r, c, p, "unsupported_response_type")
		return
	}
	if p.Challenge == "" || q.Get("code_challenge_method") != "S256" {
		s.requestError(w, r, c, p, "invalid_request")
		return
	}
	_, signedIn := s.sessionUser(r)
	if !signedIn && s.login != nil && (s.login.Usable() || s.adminPassword == "") {
		http.Redirect(w, r, s.login.LoginURL(r.URL.RequestURI()), http.StatusFound)
		return
	}
	s.renderConsent(w, r, http.StatusOK, c, p, "")
}

func (s *Server) renderConsent(w http.ResponseWriter, r *http.Request, status int, c *Client, p *authzParams, errMsg string) {
	_, signedIn := s.sessionUser(r)
	loginURL := ""
	if s.login != nil {
		q := url.Values{"response_type": {"code"}, "code_challenge_method": {"S256"}, "client_id": {p.ClientID},
			"redirect_uri": {p.RedirectURI}, "state": {p.State}, "code_challenge": {p.Challenge}, "scope": {p.Scope}}
		loginURL = s.login.LoginURL("/authorize?" + q.Encode())
	}
	// Consent must never be framed, or a page could clickjack the Allow button.
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	v := s.web
	if v == nil {
		v = web.Default()
	}
	host, trust := redirectHost(p.RedirectURI)
	v.Render(w, r, status, "consent", web.Page{Title: "Authorize " + c.Name, Error: errMsg, Data: web.ConsentView{
		ClientName: c.Name, ClientID: c.ID, Redirect: p.RedirectURI,
		Host: host, Loopback: trust == hostLoopback, UnknownHost: trust == hostUnknown, SignedIn: signedIn, LoginURL: loginURL,
		Hidden: map[string]string{
			"client_id": p.ClientID, "redirect_uri": p.RedirectURI, "state": p.State,
			"code_challenge": p.Challenge, "scope": p.Scope,
		},
	}})
}

func (s *Server) authorizeSubmit(w http.ResponseWriter, r *http.Request) {
	// Before anything that redirects, Deny included, or another site could post
	// here to bounce a visitor to any registered URL.
	if o := r.Header.Get("Origin"); o != "" && o != s.issuerOrigin() {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	p, c, msg := s.validateAuthz(r.PostForm)
	if msg != "" {
		http.Error(w, "authorization request rejected: "+msg, http.StatusBadRequest)
		return
	}
	if r.PostForm.Get("decision") != "allow" {
		s.redirectError(w, r, p, "access_denied")
		return
	}
	if p.Challenge == "" {
		s.requestError(w, r, c, p, "invalid_request")
		return
	}
	userID, signedIn := s.sessionUser(r)
	if !signedIn {
		if !s.CheckPassword(r.PostForm.Get("password")) {
			s.renderConsent(w, r, http.StatusUnauthorized, c, p, "Wrong password, or too many attempts. Try again in a few minutes if this keeps failing.")
			return
		}
		userID = s.userOf("") // the password is the owner's
	}
	// A client belongs to the first user who approves it, so one person
	// can't pick up a connection someone else made.
	if owner := s.userOf(c.UserID); c.UserID != "" && owner != userID {
		s.renderConsent(w, r, http.StatusForbidden, c, p, "This connection was set up by another user. Add the connector again from your own assistant.")
		return
	}
	if _, err := s.db.Exec(`UPDATE clients SET user_id = ? WHERE client_id = ? AND user_id = ''`, userID, c.ID); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	code := randToken(32)
	if _, err := s.db.Exec(`INSERT INTO codes (code_hash, client_id, redirect_uri, challenge, scope, expires_at, user_id) VALUES (?,?,?,?,?,?,?)`,
		hash(code), p.ClientID, p.RedirectURI, p.Challenge, Scope, time.Now().Add(codeTTL).Unix(), userID); err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	u, _ := url.Parse(p.RedirectURI)
	qv := u.Query()
	qv.Set("code", code)
	if p.State != "" {
		qv.Set("state", p.State)
	}
	qv.Set("iss", s.issuer)
	u.RawQuery = qv.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// CheckPassword compares in constant time and locks out after repeated
// failures, since this one password guards every upstream account.
func (s *Server) CheckPassword(pw string) bool {
	if s.adminPassword == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-15 * time.Minute)
	s.failures = slices.DeleteFunc(s.failures, func(t time.Time) bool { return t.Before(cutoff) })
	if len(s.failures) >= 10 {
		return false
	}
	ok := subtle.ConstantTimeCompare([]byte(pw), []byte(s.adminPassword)) == 1
	if !ok {
		s.failures = append(s.failures, time.Now())
	}
	return ok
}

func (s *Server) issuerOrigin() string {
	u, err := url.Parse(s.issuer)
	if err != nil {
		return s.issuer
	}
	return u.Scheme + "://" + u.Host
}

// HasPassword reports whether ADMIN_PASSWORD is set.
func (s *Server) HasPassword() bool { return s.adminPassword != "" }

// requestError reports a malformed authorization request. Registration is open,
// so the redirect URI of a client nobody has approved is just a stranger's
// link: redirecting there would make the gateway an open redirector.
func (s *Server) requestError(w http.ResponseWriter, r *http.Request, c *Client, p *authzParams, code string) {
	if c.UserID == "" {
		http.Error(w, "authorization request rejected: "+code, http.StatusBadRequest)
		return
	}
	s.redirectError(w, r, p, code)
}

func (s *Server) redirectError(w http.ResponseWriter, r *http.Request, p *authzParams, code string) {
	u, _ := url.Parse(p.RedirectURI)
	qv := u.Query()
	qv.Set("error", code)
	if p.State != "" {
		qv.Set("state", p.State)
	}
	qv.Set("iss", s.issuer)
	u.RawQuery = qv.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	c, ok := s.authenticateClient(r)
	if !ok {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.exchangeCode(w, r, c)
	case "refresh_token":
		s.refresh(w, r, c)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "")
	}
}

func (s *Server) authenticateClient(r *http.Request) (*Client, bool) {
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id = r.PostForm.Get("client_id")
		secret = r.PostForm.Get("client_secret")
	}
	c, err := s.GetClient(id)
	if err != nil {
		return nil, false
	}
	if c.AuthMethod == "none" {
		return c, true
	}
	return c, subtle.ConstantTimeCompare([]byte(hash(secret)), []byte(c.SecretHash)) == 1
}

func (s *Server) exchangeCode(w http.ResponseWriter, r *http.Request, c *Client) {
	code := r.PostForm.Get("code")
	var clientID, redirectURI, challenge, scope, userID string
	var exp int64
	h := hash(code)
	err := s.db.QueryRow(`SELECT client_id, redirect_uri, challenge, scope, expires_at, user_id FROM codes WHERE code_hash=?`, h).
		Scan(&clientID, &redirectURI, &challenge, &scope, &exp, &userID)
	// Codes are single use: delete before validating so a replay always fails.
	_, _ = s.db.Exec(`DELETE FROM codes WHERE code_hash=?`, h)
	if err != nil || time.Now().Unix() > exp || clientID != c.ID {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "")
		return
	}
	if ru := r.PostForm.Get("redirect_uri"); ru != "" && ru != redirectURI {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}
	if !verifyPKCE(r.PostForm.Get("code_verifier"), challenge) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}
	s.issueTokens(w, c.ID, userID, scope)
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request, c *Client) {
	h := hash(r.PostForm.Get("refresh_token"))
	var clientID, scope, userID string
	var exp int64
	err := s.db.QueryRow(`SELECT client_id, scope, expires_at, user_id FROM tokens WHERE token_hash=? AND kind='refresh'`, h).Scan(&clientID, &scope, &exp, &userID)
	_, _ = s.db.Exec(`DELETE FROM tokens WHERE token_hash=?`, h)
	if err != nil || time.Now().Unix() > exp || clientID != c.ID {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "")
		return
	}
	s.issueTokens(w, c.ID, userID, scope)
}

func (s *Server) issueTokens(w http.ResponseWriter, clientID, userID, scope string) {
	access, refresh := randToken(32), randToken(32)
	now := time.Now()
	_, _ = s.db.Exec(`DELETE FROM tokens WHERE expires_at < ?`, now.Unix())
	if _, err := s.db.Exec(`INSERT INTO tokens (token_hash, kind, client_id, scope, expires_at, user_id) VALUES (?,?,?,?,?,?),(?,?,?,?,?,?)`,
		hash(access), "access", clientID, scope, now.Add(accessTokenTTL).Unix(), userID,
		hash(refresh), "refresh", clientID, scope, now.Add(refreshTokenTTL).Unix(), userID); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(accessTokenTTL.Seconds()),
		"refresh_token": refresh,
		"scope":         scope,
	})
}

// VerifyToken is an auth.TokenVerifier for the MCP endpoint. TokenInfo.UserID
// is the gateway user; the client is in Extra["client_id"] and
// Extra["client_name"], and the user's address in Extra["user_email"].
func (s *Server) VerifyToken(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	var clientID, scope, userID string
	var exp int64
	err := s.db.QueryRowContext(ctx, `SELECT client_id, scope, expires_at, user_id FROM tokens WHERE token_hash=? AND kind='access'`, hash(token)).
		Scan(&clientID, &scope, &exp, &userID)
	if err != nil || time.Now().Unix() > exp {
		return nil, fmt.Errorf("%w: unknown or expired token", auth.ErrInvalidToken)
	}
	c, err := s.GetClient(clientID)
	if err != nil {
		return nil, fmt.Errorf("%w: client revoked", auth.ErrInvalidToken)
	}
	extra := map[string]any{"client_id": clientID, "client_name": c.Name}
	userID = s.userOf(userID)
	// userID is still "" only before setup has created an owner: then the
	// gateway runs single-owner, as before users existed, so existing
	// assistant connections keep working across the upgrade.
	if s.login != nil && userID != "" {
		email, ok := s.login.UserEmail(userID)
		if !ok {
			return nil, fmt.Errorf("%w: user removed", auth.ErrInvalidToken)
		}
		extra["user_email"] = email
	}
	return &auth.TokenInfo{
		Scopes:     strings.Fields(scope),
		Expiration: time.Unix(exp, 0),
		UserID:     userID,
		Extra:      extra,
	}, nil
}

func verifyPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func randToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	body := map[string]string{"error": code}
	if desc != "" {
		body["error_description"] = desc
	}
	writeJSON(w, status, body)
}
