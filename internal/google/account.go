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
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/connections"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const Provider = "google"

var Scopes = []string{
	"https://www.googleapis.com/auth/gmail.readonly",
	"https://www.googleapis.com/auth/calendar.readonly",
}

var ErrNotConnected = errors.New("no Google account connected; connect one at /admin")

// Accounts holds the gateway's Google OAuth client and hands out one Account
// per connected Google account.
type Accounts struct {
	cfg   *oauth2.Config
	store *connections.Store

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
// Google signed in, identified by its Gmail address.
func (g *Accounts) Exchange(ctx context.Context, code string) (*connections.Connection, error) {
	tok, err := g.cfg.Exchange(ctx, code)
	if err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" {
		return nil, errors.New("google returned no refresh token; remove the app at myaccount.google.com/permissions and retry")
	}
	return g.save(ctx, tok)
}

func (g *Accounts) save(ctx context.Context, tok *oauth2.Token) (*connections.Connection, error) {
	email, err := profileEmail(ctx, g.cfg.Client(ctx, tok))
	if err != nil {
		return nil, fmt.Errorf("looking up the connected account: %w", err)
	}
	scopes, _ := tok.Extra("scope").(string)
	plain, _ := json.Marshal(tok)
	c, err := g.store.Save(Provider, email, scopes, plain)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	delete(g.cache, c.ID)
	g.mu.Unlock()
	return c, nil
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

// List returns connected accounts, default first.
func (g *Accounts) List(ctx context.Context) ([]connections.Connection, error) {
	g.importLegacy(ctx)
	return g.store.List(Provider)
}

func (g *Accounts) SetDefault(id string) error { return g.store.SetDefault(id) }

func (g *Accounts) Disconnect(id string) error {
	c, err := g.store.Get(id)
	if err != nil {
		return err
	}
	if c.Provider != Provider {
		return connections.ErrNotFound
	}
	g.mu.Lock()
	delete(g.cache, id)
	g.mu.Unlock()
	return g.store.Delete(id)
}

// Account resolves an account by email address (case-insensitive). An empty
// name means the default account.
func (g *Accounts) Account(ctx context.Context, name string) (*Account, error) {
	conns, err := g.List(ctx)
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
	a := &Account{Email: pick.Account}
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
		return fmt.Errorf("google API %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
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
	if _, err := g.save(ctx, l.tok); err != nil {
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
