package github

import (
	"context"
	"errors"
	"strings"

	"github.com/dacort/assistant-gateway/internal/connections"
)

const Provider = "github"

// Base is the API root; overridden in tests.
var Base = "https://api.github.com"

// ErrNotConnected means the user has no GitHub token on the gateway.
var ErrNotConnected = errors.New("no GitHub token connected; add one under Your account → GitHub")

// Accounts hands out a GitHub client per gateway user. Each user stores their
// own fine-grained PAT (sealed like any connection). GITHUB_TOKEN, if set, is
// the owner's token only, so a member never reads the owner's repos.
//
// A GitHub App (one install per user, short-lived tokens, no PATs to paste)
// is the planned replacement; Client and Status are the seam it will use.
type Accounts struct {
	store    *connections.Store // nil when token storage isn't configured
	envToken string
	OwnerID  func() string
}

func NewAccounts(store *connections.Store, envToken string) *Accounts {
	return &Accounts{store: store, envToken: envToken}
}

// isOwner: before setup there is no owner, and calls run as user "" (the
// single-owner data from before users existed), which counts as the owner.
func (a *Accounts) isOwner(userID string) bool {
	return a.OwnerID == nil || userID == a.OwnerID()
}

// Status says which GitHub identity a user's calls use: their stored token's
// login, or "GITHUB_TOKEN" for the owner's environment token.
func (a *Accounts) Status(userID string) (login, source string) {
	if c := a.stored(userID); c != nil {
		return c.Account, "token"
	}
	if a.envToken != "" && a.isOwner(userID) {
		return "", "GITHUB_TOKEN"
	}
	return "", ""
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
	if c := a.stored(userID); c != nil {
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
	if err := a.Disconnect(userID); err != nil {
		return nil, err
	}
	return a.store.Save(userID, Provider, me.Login, "", []byte(token))
}

// Disconnect deletes the user's stored token.
func (a *Accounts) Disconnect(userID string) error {
	if a.store == nil {
		return nil
	}
	l, err := a.store.List(userID, Provider)
	if err != nil {
		return err
	}
	for _, c := range l {
		if err := a.store.Delete(c.ID); err != nil {
			return err
		}
	}
	return nil
}
