package google

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/connections"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const Provider = "google"

// The identity scopes give the account's display name for whoami; the
// address alone comes from the Gmail profile, which older grants can reach.
var Scopes = []string{
	"openid", "email", "profile",
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/calendar.readonly",
}

var ErrNotConnected = errors.New("no Google account connected; connect one at /admin")

// Accounts holds the gateway's Google OAuth client and hands out one Account
// per connected Google account.
type Accounts struct {
	cfg   *oauth2.Config
	store *connections.Store

	// OwnerID names the user the pre-users token file is imported for.
	OwnerID func() string

	mu     sync.Mutex
	cache  map[string]*Account // by connection ID
	legacy *legacyToken        // single-account token file waiting to be imported
}

// New returns nil if no Google OAuth client is configured, so the gateway
// can still run with only GitHub tools.
func New(clientID, clientSecret, redirectURL string, store *connections.Store) *Accounts {
	if clientID == "" || clientSecret == "" {
		return nil
	}
	return &Accounts{
		cfg: &oauth2.Config{
			ClientID: clientID, ClientSecret: clientSecret, RedirectURL: redirectURL,
			Scopes: Scopes, Endpoint: google.Endpoint,
		},
		store: store,
		cache: map[string]*Account{},
	}
}

// AuthURL forces consent so Google always returns a refresh token, and lets
// the user pick which Google account to connect.
func (g *Accounts) AuthURL(state string) string {
	return g.cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent select_account"))
}

// Exchange finishes the OAuth flow and connects (or reconnects) the account
// Google signed in, identified by its Gmail address, for userID.
func (g *Accounts) Exchange(ctx context.Context, userID, code string) (*connections.Connection, error) {
	tok, err := g.cfg.Exchange(ctx, code)
	if err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" {
		return nil, errors.New("google returned no refresh token; remove the app at myaccount.google.com/permissions and retry")
	}
	return g.save(ctx, userID, tok)
}

func (g *Accounts) save(ctx context.Context, userID string, tok *oauth2.Token) (*connections.Connection, error) {
	hc := g.cfg.Client(ctx, tok)
	email, name := userinfo(ctx, hc)
	if email == "" {
		var err error
		if email, err = profileEmail(ctx, hc); err != nil {
			return nil, fmt.Errorf("looking up the connected account: %w", err)
		}
	}
	return g.saveAs(userID, email, name, tok)
}

// saveAs stores a token for a known account. An empty name keeps any name
// already stored.
func (g *Accounts) saveAs(userID, email, name string, tok *oauth2.Token) (*connections.Connection, error) {
	scopes, _ := tok.Extra("scope").(string)
	plain, _ := json.Marshal(tok)
	c, err := g.store.Save(userID, Provider, email, scopes, plain)
	if err != nil {
		return nil, err
	}
	if name != "" {
		if err := g.store.SetName(c.ID, name); err != nil {
			return nil, err
		}
		c.Name = name
	}
	g.mu.Lock()
	delete(g.cache, c.ID)
	g.mu.Unlock()
	return c, nil
}

// Variables so tests can point them at a fake server.
var (
	userinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
	revokeURL   = "https://oauth2.googleapis.com/revoke"
)

// userinfo returns the address and display name, or empty strings when the
// grant predates the identity scopes.
func userinfo(ctx context.Context, hc *http.Client) (email, name string) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, userinfoURL, nil)
	resp, err := hc.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	var u struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&u) != nil {
		return "", ""
	}
	return u.Email, u.Name
}

func profileEmail(ctx context.Context, hc *http.Client) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, gmailBase+"/profile", nil)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("gmail profile %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var p struct {
		EmailAddress string `json:"emailAddress"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", err
	}
	if p.EmailAddress == "" {
		return "", errors.New("gmail profile has no email address")
	}
	return p.EmailAddress, nil
}

// List returns a user's connected accounts, default first.
func (g *Accounts) List(ctx context.Context, userID string) ([]connections.Connection, error) {
	g.importLegacy(ctx)
	return g.store.List(userID, Provider)
}

// mine returns the connection if it is userID's Google account.
func (g *Accounts) mine(userID, id string) (*connections.Connection, error) {
	c, err := g.store.Get(id)
	if err != nil {
		return nil, err
	}
	if c.Provider != Provider || c.UserID != userID {
		return nil, connections.ErrNotFound
	}
	return c, nil
}

func (g *Accounts) SetDefault(userID, id string) error {
	if _, err := g.mine(userID, id); err != nil {
		return err
	}
	return g.store.SetDefault(id)
}

func (g *Accounts) Disconnect(userID, id string) error {
	if _, err := g.mine(userID, id); err != nil {
		return err
	}
	g.mu.Lock()
	delete(g.cache, id)
	g.mu.Unlock()
	// Revoke first, but delete regardless so the gateway stops using it; the
	// error then tells the owner to finish at myaccount.google.com.
	revokeErr := g.revoke(id)
	if err := g.store.Delete(id); err != nil {
		return err
	}
	if revokeErr != nil {
		return fmt.Errorf("disconnected here, but revoking at Google failed (%v); remove the app at myaccount.google.com/permissions", revokeErr)
	}
	return nil
}

func (g *Accounts) revoke(id string) error {
	plain, err := g.store.Secret(id)
	if err != nil {
		return err
	}
	var tok oauth2.Token
	if err := json.Unmarshal(plain, &tok); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, revokeURL,
		strings.NewReader(url.Values{"token": {tok.RefreshToken}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	// 400 means Google no longer knows the token, which is the goal anyway.
	if resp.StatusCode != 200 && resp.StatusCode != 400 {
		return fmt.Errorf("revoke returned %d", resp.StatusCode)
	}
	return nil
}

// Account resolves one of userID's accounts by email address
// (case-insensitive). An empty name means their default account.
func (g *Accounts) Account(ctx context.Context, userID, name string) (*Account, error) {
	conns, err := g.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(conns) == 0 {
		return nil, ErrNotConnected
	}
	var pick *connections.Connection
	name = strings.TrimSpace(name)
	for i := range conns {
		if name == "" && conns[i].Default || name != "" && strings.EqualFold(conns[i].Account, name) {
			pick = &conns[i]
			break
		}
	}
	if pick == nil {
		if name == "" {
			pick = &conns[0]
		} else {
			names := make([]string, len(conns))
			for i, c := range conns {
				names[i] = c.Account
			}
			return nil, fmt.Errorf("no connected Google account %q; connected: %s", name, strings.Join(names, ", "))
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if a, ok := g.cache[pick.ID]; ok {
		return a, nil
	}
	plain, err := g.store.Secret(pick.ID)
	if err != nil {
		return nil, err
	}
	var tok oauth2.Token
	if err := json.Unmarshal(plain, &tok); err != nil {
		return nil, err
	}
	a := &Account{Email: pick.Account, Name: pick.Name}
	a.ts = oauth2.ReuseTokenSource(&tok, &persistingSource{
		base: g.cfg.TokenSource(context.Background(), &tok), refresh: tok.RefreshToken,
		save: func(t *oauth2.Token) error {
			b, _ := json.Marshal(t)
			return g.store.UpdateSecret(pick.ID, b)
		},
	})
	g.cache[pick.ID] = a
	return a, nil
}

// persistingSource stores the token again if Google ever rotates the refresh
// token, so a restart doesn't fall back to a revoked one.
type persistingSource struct {
	base    oauth2.TokenSource
	save    func(*oauth2.Token) error
	mu      sync.Mutex
	refresh string
}

func (p *persistingSource) Token() (*oauth2.Token, error) {
	t, err := p.base.Token()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.RefreshToken != "" && t.RefreshToken != p.refresh {
		if err := p.save(t); err != nil {
			return nil, fmt.Errorf("storing rotated Google token: %w", err)
		}
		p.refresh = t.RefreshToken
	}
	return t, nil
}

// Account is one connected Google account.
type Account struct {
	Email string
	Name  string
	ts    oauth2.TokenSource
}

func (a *Account) getJSON(ctx context.Context, u string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := oauth2.NewClient(ctx, a.ts).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ---- Importing the single-account token file from earlier versions ----

type legacyToken struct {
	path string
	tok  *oauth2.Token
	next time.Time // don't retry a failed import on every call
	err  error     // why the last attempt failed
}

// ImportLegacy schedules the pre-connections token file (google-token.enc,
// sealed with SHA-256 of the old encryption key) to be imported as a
// connection. The import needs one Gmail call to learn the account's
// address, so it runs on first use and is retried if Google is unreachable.
// After import the file is renamed to *.imported.
func (g *Accounts) ImportLegacy(path, encryptionKey string) error {
	sealed, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(encryptionKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	ns := aead.NonceSize()
	if len(sealed) < ns {
		return errors.New("google: legacy token file corrupt")
	}
	plain, err := aead.Open(nil, sealed[:ns], sealed[ns:], nil)
	if err != nil {
		return errors.New("google: cannot decrypt legacy token file (encryption key changed?)")
	}
	var tok oauth2.Token
	if err := json.Unmarshal(plain, &tok); err != nil {
		return err
	}
	g.mu.Lock()
	g.legacy = &legacyToken{path: path, tok: &tok}
	g.mu.Unlock()
	return nil
}

func (g *Accounts) importLegacy(ctx context.Context) {
	g.mu.Lock()
	l := g.legacy
	if l == nil || time.Now().Before(l.next) {
		g.mu.Unlock()
		return
	}
	l.next = time.Now().Add(time.Minute)
	g.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	owner := ""
	if g.OwnerID != nil {
		owner = g.OwnerID()
	}
	if _, err := g.save(ctx, owner, l.tok); err != nil {
		g.mu.Lock()
		l.err = err // retried after l.next
		g.mu.Unlock()
		return
	}
	_ = os.Rename(l.path, l.path+".imported")
	g.mu.Lock()
	g.legacy = nil
	g.mu.Unlock()
}

// LegacyImportPending reports whether an old token file is still waiting to
// be imported, and why the last attempt failed, if it did.
func (g *Accounts) LegacyImportPending() (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.legacy == nil {
		return false, nil
	}
	return true, g.legacy.err
}

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("google API %d: %s", e.Status, e.Body) }

// IsNotFound reports whether an ID doesn't exist in the account asked. Gmail
// answers 400 rather than 404 for some IDs from another mailbox.
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && (e.Status == 404 || e.Status == 400)
}

// ImportDir imports per-account token files written by the interim
// multi-account build (<data>/google/*.enc: email, name and token, sealed
// with SHA-256 of the encryption key). Each file names its account, so no
// Google call is needed. An account already in the store keeps its newer
// token. Imported files are renamed *.imported.
// Like the legacy import, they belong to the owner, or to nobody until setup
// (the owner adopts unowned rows then).
func (g *Accounts) ImportDir(dir, encryptionKey string) (int, error) {
	owner := ""
	if g.OwnerID != nil {
		owner = g.OwnerID()
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.enc"))
	if err != nil || len(paths) == 0 {
		return 0, err
	}
	aead, err := legacyAEAD(encryptionKey)
	if err != nil {
		return 0, err
	}
	have := map[string]bool{}
	conns, err := g.store.List(owner, Provider)
	if err != nil {
		return 0, err
	}
	for _, c := range conns {
		have[strings.ToLower(c.Account)] = true
	}
	n := 0
	var errs []error
	for _, p := range paths {
		var f struct {
			Email string        `json:"email"`
			Name  string        `json:"name"`
			Token *oauth2.Token `json:"token"`
		}
		plain, err := legacyOpen(aead, p)
		if err == nil {
			err = json.Unmarshal(plain, &f)
		}
		if err == nil && (f.Email == "" || f.Token == nil) {
			err = errors.New("no account or token in file")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(p), err))
			continue
		}
		if !have[strings.ToLower(f.Email)] {
			if _, err := g.saveAs(owner, f.Email, f.Name, f.Token); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(p), err))
				continue
			}
			n++
		}
		_ = os.Rename(p, p+".imported")
	}
	return n, errors.Join(errs...)
}

func legacyAEAD(encryptionKey string) (cipher.AEAD, error) {
	key := sha256.Sum256([]byte(encryptionKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func legacyOpen(aead cipher.AEAD, path string) ([]byte, error) {
	sealed, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ns := aead.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("token file corrupt")
	}
	plain, err := aead.Open(nil, sealed[:ns], sealed[ns:], nil)
	if err != nil {
		return nil, errors.New("cannot decrypt token file (encryption key changed?)")
	}
	return plain, nil
}
