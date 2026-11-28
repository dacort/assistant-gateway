package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dacort/assistant-gateway/internal/connections"
)

const Provider = "github"

// Base is the API root; overridden in tests.
var Base = "https://api.github.com"

// ErrNotConnected means the user has no GitHub token on the gateway.
var ErrNotConnected = errors.New("no GitHub account connected; connect one under Your account → GitHub")

// Sources of a user's GitHub access, as Status reports them.
const (
	SourceApp      = "app"          // the gateway's GitHub App, authorized by the user
	SourceToken    = "token"        // a fine-grained PAT the user pasted
	SourceEnvToken = "GITHUB_TOKEN" // the owner's token from the environment
)

// appMarker is stored in Connection.Scopes for GitHub App connections; PAT
// connections leave Scopes empty. Requested holds the access level the user
// chose ("read"; writes come later).
const appMarker = "app"

// LevelRead is the only access level the App offers so far.
const LevelRead = "read"

// ErrNeedsReconnect matches a ReconnectError with errors.Is.
var ErrNeedsReconnect = errors.New("github account needs reconnecting")

// ReconnectError means GitHub stopped accepting the user's App token: the
// refresh token expired (6 months unused) or the user revoked the App. The
// message is written for an assistant to pass on.
type ReconnectError struct {
	Login string
	URL   string
}

func (e *ReconnectError) Error() string {
	where := "the gateway's account page"
	if e.URL != "" {
		where = e.URL
	}
	return fmt.Sprintf("GitHub account %s needs to be reconnected: GitHub says the gateway's access has expired or been revoked. "+
		"This won't fix itself on retry. Ask the user to open %s and choose Reconnect next to GitHub.", e.Login, where)
}

func (e *ReconnectError) Is(target error) bool { return target == ErrNeedsReconnect }

// Accounts hands out a GitHub client per gateway user. A user connects
// GitHub through the gateway's GitHub App when one is configured (no tokens
// to paste, 8-hour tokens, repos picked on GitHub), or stores a fine-grained
// PAT. GITHUB_TOKEN, if set, is the owner's token only, so a member never
// reads the owner's repos. Either way it's one GitHub identity per user.
type Accounts struct {
	store    *connections.Store // nil when token storage isn't configured
	envToken string
	OwnerID  func() string
	// App is nil when no GitHub App is configured; users can then only
	// paste tokens.
	App *App
	// AccountURL is the account page, named in messages for assistants.
	AccountURL string

	mu sync.Mutex // serializes App token refreshes
}

func NewAccounts(store *connections.Store, envToken string) *Accounts {
	return &Accounts{store: store, envToken: envToken}
}

// isOwner: before setup there is no owner, and calls run as user "" (the
// single-owner data from before users existed), which counts as the owner.
func (a *Accounts) isOwner(userID string) bool {
	return a.OwnerID == nil || userID == a.OwnerID()
}

// State is what the account page and whoami show about a user's GitHub.
type State struct {
	Login          string
	Source         string // SourceApp, SourceToken, SourceEnvToken or ""
	Level          string // for SourceApp: the access level chosen
	NeedsReconnect bool
}

// Status says which GitHub identity a user's calls use: their stored token's
// login, or "GITHUB_TOKEN" for the owner's environment token.
func (a *Accounts) Status(userID string) (login, source string) {
	s := a.State(userID)
	return s.Login, s.Source
}

func (a *Accounts) State(userID string) State {
	if c := a.stored(userID); c != nil {
		if c.Scopes == appMarker {
			return State{Login: c.Account, Source: SourceApp, Level: c.Requested, NeedsReconnect: c.NeedsReconnect}
		}
		return State{Login: c.Account, Source: SourceToken}
	}
	if a.envToken != "" && a.isOwner(userID) {
		return State{Source: SourceEnvToken}
	}
	return State{}
}

func (a *Accounts) stored(userID string) *connections.Connection {
	if a.store == nil {
		return nil
	}
	l, err := a.store.List(userID, Provider)
	if err != nil || len(l) == 0 {
		return nil
	}
	return &l[0]
}

// Client returns a client acting as userID.
func (a *Accounts) Client(userID string) (*Client, error) {
	return a.ClientContext(context.Background(), userID)
}

// ClientContext is Client with a context for refreshing an App token.
func (a *Accounts) ClientContext(ctx context.Context, userID string) (*Client, error) {
	if c := a.stored(userID); c != nil {
		if c.Scopes == appMarker {
			return a.appClient(ctx, c)
		}
		tok, err := a.store.Secret(c.ID)
		if err != nil {
			return nil, err
		}
		return New(string(tok)), nil
	}
	if a.envToken != "" && a.isOwner(userID) {
		return New(a.envToken), nil
	}
	return nil, ErrNotConnected
}

func (a *Accounts) reconnectErr(login string) error {
	return &ReconnectError{Login: login, URL: a.AccountURL}
}

// appClient returns a client with the user's App token, refreshing it first
// when it is about to expire.
func (a *Accounts) appClient(ctx context.Context, c *connections.Connection) (*Client, error) {
	if c.NeedsReconnect {
		// GitHub already said no; only the user can fix it.
		return nil, a.reconnectErr(c.Account)
	}
	if a.App == nil {
		return nil, errors.New("this GitHub connection uses the gateway's GitHub App, which is no longer configured; ask the owner, or save a token on the account page")
	}
	tok, err := a.appToken(c.ID)
	if err != nil {
		return nil, err
	}
	if tok.stale(time.Now()) {
		if tok, err = a.refreshLocked(ctx, c); err != nil {
			return nil, err
		}
	}
	cl := New(tok.Access)
	where := "the gateway's account page"
	if a.AccountURL != "" {
		where = a.AccountURL
	}
	cl.notFound = "If the user expects to see this repo, the gateway's GitHub App may not be installed on it: ask them to open " +
		where + " and use Change repos next to GitHub."
	id, login := c.ID, c.Account
	cl.unauthorized = func() error {
		a.markNeedsReconnect(id, login)
		return a.reconnectErr(login)
	}
	return cl, nil
}

func (a *Accounts) appToken(id string) (*appToken, error) {
	plain, err := a.store.Secret(id)
	if err != nil {
		return nil, err
	}
	var t appToken
	if err := json.Unmarshal(plain, &t); err != nil {
		return nil, fmt.Errorf("reading stored GitHub App token: %w", err)
	}
	return &t, nil
}

// refreshLocked refreshes the token unless another call already did while
// this one waited for the lock. GitHub rotates the refresh token each time,
// so two refreshes racing would leave one of them holding a dead token.
func (a *Accounts) refreshLocked(ctx context.Context, c *connections.Connection) (*appToken, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	tok, err := a.appToken(c.ID)
	if err != nil {
		return nil, err
	}
	if !tok.stale(time.Now()) {
		return tok, nil
	}
	fresh, err := a.App.refresh(ctx, tok)
	if errors.Is(err, errRefreshRefused) {
		a.markNeedsReconnect(c.ID, c.Account)
		return nil, a.reconnectErr(c.Account)
	}
	if err != nil {
		return nil, fmt.Errorf("refreshing GitHub token: %w", err)
	}
	b, _ := json.Marshal(fresh)
	if err := a.store.UpdateSecret(c.ID, b); err != nil {
		return nil, fmt.Errorf("storing refreshed GitHub token: %w", err)
	}
	return fresh, nil
}

func (a *Accounts) markNeedsReconnect(id, login string) {
	slog.Warn("github refused the App token; the account needs reconnecting", "login", login)
	if err := a.store.MarkNeedsReconnect(id); err != nil && !errors.Is(err, connections.ErrNotFound) {
		slog.Error("marking github account for reconnect", "login", login, "err", err)
	}
}

// CanStore reports whether users can save their own tokens.
func (a *Accounts) CanStore() bool { return a.store != nil }

// Connect checks a PAT against GitHub and stores it as the user's token,
// replacing any earlier one.
func (a *Accounts) Connect(ctx context.Context, userID, token string) (*connections.Connection, error) {
	if a.store == nil {
		return nil, errors.New("set GATEWAY_ENCRYPTION_KEY so the gateway can store GitHub tokens")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("paste a GitHub token")
	}
	var me struct {
		Login string `json:"login"`
	}
	if err := New(token).get(ctx, "/user", "", &me); err != nil {
		return nil, errors.New("GitHub didn't accept that token: " + err.Error())
	}
	return a.replace(ctx, userID, me.Login, "", "", []byte(token))
}

// ConnectApp finishes the App's OAuth flow: it trades the code for a user
// token and stores it as the user's GitHub connection, replacing a PAT or
// another login. level is what the user chose on the connect page.
func (a *Accounts) ConnectApp(ctx context.Context, userID, code, level string) (*connections.Connection, error) {
	if a.App == nil {
		return nil, errors.New("no GitHub App is configured on this gateway")
	}
	if a.store == nil {
		return nil, errors.New("set GATEWAY_ENCRYPTION_KEY so the gateway can store GitHub tokens")
	}
	tok, err := a.App.Exchange(ctx, code)
	if err != nil {
		return nil, err
	}
	var me struct {
		Login string `json:"login"`
	}
	if err := New(tok.Access).get(ctx, "/user", "", &me); err != nil {
		return nil, fmt.Errorf("reading your GitHub login: %w", err)
	}
	b, _ := json.Marshal(tok)
	return a.replace(ctx, userID, me.Login, appMarker, level, b)
}

// replace saves the user's one GitHub connection and drops any other, so
// switching between a PAT and the App, or to another login, leaves one row.
// An App authorization that is being given up (another login, or the same
// login switching to a PAT) is revoked at GitHub, best effort.
func (a *Accounts) replace(ctx context.Context, userID, login, scopes, requested string, secret []byte) (*connections.Connection, error) {
	before, err := a.store.List(userID, Provider)
	if err != nil {
		return nil, err
	}
	for _, old := range before {
		if !strings.EqualFold(old.Account, login) || scopes != appMarker {
			_ = a.revokeApp(ctx, &old)
		}
	}
	c, err := a.store.Save(userID, Provider, login, scopes, secret)
	if err != nil {
		return nil, err
	}
	if err := a.store.SetRequested(c.ID, requested); err != nil {
		return nil, err
	}
	c.Scopes, c.Requested = scopes, requested
	for _, old := range before {
		if old.ID != c.ID {
			if err := a.store.Delete(old.ID); err != nil {
				return nil, err
			}
		}
	}
	if err := a.store.SetDefault(c.ID); err != nil {
		return nil, err
	}
	return c, nil
}

// revokeApp removes the App's authorization at GitHub for an App
// connection; for a PAT it does nothing (the user deletes PATs on GitHub).
func (a *Accounts) revokeApp(ctx context.Context, c *connections.Connection) error {
	if c.Scopes != appMarker || a.App == nil {
		return nil
	}
	tok, err := a.appToken(c.ID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return a.App.revoke(ctx, tok.Access)
}

// Disconnect deletes the user's stored token. An App authorization is also
// revoked at GitHub; the installation stays until the user uninstalls it.
func (a *Accounts) Disconnect(userID string) error {
	if a.store == nil {
		return nil
	}
	l, err := a.store.List(userID, Provider)
	if err != nil {
		return err
	}
	var revokeErr error
	for _, c := range l {
		if err := a.revokeApp(context.Background(), &c); err != nil {
			revokeErr = err
		}
		if err := a.store.Delete(c.ID); err != nil {
			return err
		}
	}
	if revokeErr != nil {
		return fmt.Errorf("disconnected here, but revoking at GitHub failed (%v); remove the app at github.com/settings/apps/authorizations", revokeErr)
	}
	return nil
}

// Installations lists where the user's App connection can reach. It is nil
// for PAT connections.
func (a *Accounts) Installations(ctx context.Context, userID string) ([]Installation, error) {
	c := a.stored(userID)
	if c == nil || c.Scopes != appMarker || c.NeedsReconnect {
		return nil, nil
	}
	cl, err := a.appClient(ctx, c)
	if err != nil {
		return nil, err
	}
	return cl.Installations(ctx)
}
