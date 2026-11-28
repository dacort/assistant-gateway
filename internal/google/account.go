package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/connections"
	"golang.org/x/oauth2"
)

const Provider = "google"

var ErrNotConnected = errors.New("no Google account connected; connect one at /account")

// ErrNeedsReconnect matches a ReconnectError with errors.Is.
var ErrNeedsReconnect = errors.New("google account needs reconnecting")

// ReconnectError means Google refused the account's refresh token
// (invalid_grant): it expired, was revoked, or the password changed. Only the
// user can fix it, by connecting the account again, so the message is
// written for an assistant to pass on.
type ReconnectError struct {
	Email string
	URL   string // where the user reconnects it
}

func (e *ReconnectError) Error() string {
	where := "the gateway's account page"
	if e.URL != "" {
		where = e.URL
	}
	return fmt.Sprintf("Google account %s needs to be reconnected: Google says the gateway's access to it has expired or been revoked. "+
		"This won't fix itself on retry. Ask the user to open %s and choose Reconnect next to %s.", e.Email, where, e.Email)
}

func (e *ReconnectError) Is(target error) bool { return target == ErrNeedsReconnect }

// isInvalidGrant reports whether Google's token endpoint refused a refresh
// token for good, as opposed to a network or server error worth retrying.
func isInvalidGrant(err error) bool {
	var re *oauth2.RetrieveError
	return errors.As(err, &re) && re.ErrorCode == "invalid_grant"
}

// Accounts holds the gateway's Google OAuth client and hands out one Account
// per connected Google account.
type Accounts struct {
	cfg   *oauth2.Config
	store *connections.Store
	// AccountURL is the page where users reconnect an account, named in
	// ReconnectError messages.
	AccountURL string

	mu    sync.Mutex
	cache map[string]*Account // by connection ID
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
			Endpoint: endpoint,
		},
		store: store,
		cache: map[string]*Account{},
	}
}

// AuthURL asks Google for the identity scopes plus read access to svcs and
// nothing else, so the consent screen only lists what the user chose.
// include_granted_scopes keeps what the account already granted, so adding a
// service shows only that service's checkbox. Consent is forced so Google
// always returns a refresh token, and the user picks which Google account to
// connect; a hint (an address being reconnected) preselects it.
func (g *Accounts) AuthURL(state, hint string, svcs []Service) string {
	cfg := *g.cfg
	cfg.Scopes = ScopesFor(svcs)
	opts := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent select_account"),
		oauth2.SetAuthURLParam("include_granted_scopes", "true")}
	if hint != "" {
		opts = append(opts, oauth2.SetAuthURLParam("login_hint", hint))
	}
	return cfg.AuthCodeURL(state, opts...)
}

// Exchange finishes the OAuth flow and connects (or reconnects) the account
// Google signed in, identified by its Gmail address, for userID. requested
// is what this flow asked for; it is added to what the account asked for
// before, so a partial grant can be shown and offered again.
func (g *Accounts) Exchange(ctx context.Context, userID, code string, requested []Service) (*connections.Connection, error) {
	tok, err := g.cfg.Exchange(ctx, code)
	if err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" {
		return nil, errors.New("google returned no refresh token; remove the app at myaccount.google.com/permissions and retry")
	}
	c, err := g.save(ctx, userID, tok)
	if err != nil {
		return nil, err
	}
	all := requested
	if !c.New {
		all = append(Requested(c.Requested), requested...)
	}
	all, _ = ParseServices(JoinServices(all))
	if err := g.store.SetRequested(c.ID, JoinServices(all)); err != nil {
		return nil, err
	}
	c.Requested = JoinServices(all)
	return c, nil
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

	if pick.NeedsReconnect {
		// Don't ask Google again: it already said no, and only the user can
		// fix it.
		return &Account{Email: pick.Account, Name: pick.Name, granted: Granted(pick.Scopes), reconnect: g.reconnectErr(pick.Account)}, nil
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
	a := &Account{Email: pick.Account, Name: pick.Name, granted: Granted(pick.Scopes), scopeURL: g.AccountURL}
	id := pick.ID
	a.ts = oauth2.ReuseTokenSource(&tok, &persistingSource{
		base: g.cfg.TokenSource(context.Background(), &tok), refresh: tok.RefreshToken,
		save: func(t *oauth2.Token) error {
			b, _ := json.Marshal(t)
			return g.store.UpdateSecret(id, b)
		},
		refused: func() { g.markNeedsReconnect(id, a.Email) },
	})
	a.reconnectErr = func() error { return g.reconnectErr(a.Email) }
	g.cache[pick.ID] = a
	return a, nil
}

func (g *Accounts) reconnectErr(email string) error {
	return &ReconnectError{Email: email, URL: g.AccountURL}
}

// markNeedsReconnect records that Google refused the account's refresh
// token, so the account page offers Reconnect and later calls fail fast.
func (g *Accounts) markNeedsReconnect(id, email string) {
	slog.Warn("google refused the refresh token; the account needs reconnecting", "account", email)
	if err := g.store.MarkNeedsReconnect(id); err != nil && !errors.Is(err, connections.ErrNotFound) {
		slog.Error("marking google account for reconnect", "account", email, "err", err)
	}
	g.mu.Lock()
	delete(g.cache, id)
	g.mu.Unlock()
}

// persistingSource stores the token again if Google ever rotates the refresh
// token, so a restart doesn't fall back to a revoked one, and reports when
// Google refuses the refresh token outright.
type persistingSource struct {
	base    oauth2.TokenSource
	save    func(*oauth2.Token) error
	refused func()
	mu      sync.Mutex
	refresh string
}

func (p *persistingSource) Token() (*oauth2.Token, error) {
	t, err := p.base.Token()
	if err != nil {
		if isInvalidGrant(err) && p.refused != nil {
			p.refused()
		}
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
	// granted lists the services the account's grant covers.
	granted  []Service
	scopeURL string
	ts       oauth2.TokenSource
	// reconnect is set when Google already refused the account's token;
	// calls then fail with it without asking Google.
	reconnect    error
	reconnectErr func() error
}

// Can reports whether the account granted the gateway access to svc.
func (a *Account) Can(svc Service) bool { return slices.Contains(a.granted, svc) }

// Granted lists the services the account granted, in display order.
func (a *Account) Granted() []Service { return slices.Clone(a.granted) }

// Need fails with a ScopeError when the account didn't grant svc, so a call
// doesn't reach Google only to be refused.
func (a *Account) Need(svc Service) error {
	if a.Can(svc) {
		return nil
	}
	return &ScopeError{Email: a.Email, Service: svc, URL: a.scopeURL}
}

// NeedsReconnect reports whether the user has to connect the account again
// before it can be used.
func (a *Account) NeedsReconnect() bool { return a.reconnect != nil }

func (a *Account) getJSON(ctx context.Context, u string, out any) error {
	if a.reconnect != nil {
		return a.reconnect
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := oauth2.NewClient(ctx, a.ts).Do(req)
	if err != nil {
		if isInvalidGrant(err) && a.reconnectErr != nil {
			return a.reconnectErr()
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	return json.NewDecoder(resp.Body).Decode(out)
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
