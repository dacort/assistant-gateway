package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuthBase is where GitHub's web OAuth endpoints live (github.com, not
// api.github.com); overridden in tests.
var OAuthBase = "https://github.com"

// App is a GitHub App the gateway signs users in with. Each user authorizes
// it and installs it on the accounts and repos they choose; the gateway then
// acts with a user access token, which reaches only repos that both the
// user and the installation can see. The App's permissions are set on
// github.com and are read-only, so the token can't write even if the gateway
// asked it to.
//
// Only the OAuth client ID and secret are needed: no private key, no
// webhook. That keeps self-hosting to three settings.
type App struct {
	ClientID     string
	ClientSecret string
	Slug         string // github.com/apps/<slug>
	RedirectURL  string // ${PUBLIC_URL}/account/github/callback

	hc *http.Client
}

// NewApp returns nil unless the App is fully configured.
func NewApp(clientID, clientSecret, slug, redirectURL string) *App {
	if clientID == "" || clientSecret == "" || slug == "" {
		return nil
	}
	return &App{ClientID: clientID, ClientSecret: clientSecret, Slug: slug, RedirectURL: redirectURL,
		hc: &http.Client{Timeout: 20 * time.Second}}
}

// AuthURL sends the user to GitHub to authorize the App. A GitHub App's
// permissions are fixed on the App, so there are no scopes to choose here.
func (a *App) AuthURL(state string) string {
	v := url.Values{"client_id": {a.ClientID}, "redirect_uri": {a.RedirectURL}, "state": {state}}
	return OAuthBase + "/login/oauth/authorize?" + v.Encode()
}

// InstallURL is where a user installs the App and picks repos. After
// installing, GitHub sends them to the App's Setup URL (the account page).
func (a *App) InstallURL() string {
	return OAuthBase + "/apps/" + url.PathEscape(a.Slug) + "/installations/new"
}

// appToken is a GitHub App user access token as the gateway stores it. With
// "Expire user authorization tokens" on (GitHub's default), the access token
// lasts 8 hours and the refresh token 6 months; each refresh rotates both.
type appToken struct {
	Access        string    `json:"access_token"`
	Refresh       string    `json:"refresh_token,omitempty"`
	Expiry        time.Time `json:"expiry,omitzero"`
	RefreshExpiry time.Time `json:"refresh_expiry,omitzero"`
}

// isAppToken tells a stored App token (JSON) from a stored PAT (bare token).
func isAppToken(secret []byte) bool { return len(secret) > 0 && secret[0] == '{' }

// stale reports whether the access token should be refreshed before use.
func (t *appToken) stale(now time.Time) bool {
	return t.Refresh != "" && !t.Expiry.IsZero() && now.Add(2*time.Minute).After(t.Expiry)
}

// errRefreshRefused means GitHub won't refresh the token again (expired
// after 6 months, revoked, or the user removed the App's authorization).
var errRefreshRefused = errors.New("github refused the refresh token")

// Exchange trades the callback's code for a user access token.
func (a *App) Exchange(ctx context.Context, code string) (*appToken, error) {
	if code == "" {
		return nil, errors.New("GitHub sent no code")
	}
	return a.token(ctx, url.Values{"code": {code}, "redirect_uri": {a.RedirectURL}})
}

// refresh rotates the token pair.
func (a *App) refresh(ctx context.Context, t *appToken) (*appToken, error) {
	return a.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}})
}

func (a *App) token(ctx context.Context, v url.Values) (*appToken, error) {
	v.Set("client_id", a.ClientID)
	v.Set("client_secret", a.ClientSecret)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, OAuthBase+"/login/oauth/access_token", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := a.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	// GitHub answers OAuth errors with 200 and an "error" field.
	var r struct {
		AccessToken           string `json:"access_token"`
		ExpiresIn             int    `json:"expires_in"`
		RefreshToken          string `json:"refresh_token"`
		RefreshTokenExpiresIn int    `json:"refresh_token_expires_in"`
		Error                 string `json:"error"`
		Description           string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("github token endpoint %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	switch {
	case r.Error == "bad_refresh_token":
		return nil, errRefreshRefused
	case r.Error != "":
		return nil, fmt.Errorf("github: %s (%s)", r.Error, r.Description)
	case r.AccessToken == "":
		return nil, fmt.Errorf("github token endpoint %d returned no token", resp.StatusCode)
	}
	now := time.Now()
	t := &appToken{Access: r.AccessToken, Refresh: r.RefreshToken}
	if r.ExpiresIn > 0 {
		t.Expiry = now.Add(time.Duration(r.ExpiresIn) * time.Second)
	}
	if r.RefreshTokenExpiresIn > 0 {
		t.RefreshExpiry = now.Add(time.Duration(r.RefreshTokenExpiresIn) * time.Second)
	}
	return t, nil
}

// revoke deletes the user's authorization of the App, which invalidates
// every token it issued them. The installation stays; only the user can
// uninstall it on GitHub.
func (a *App) revoke(ctx context.Context, access string) error {
	b, _ := json.Marshal(map[string]string{"access_token": access})
	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, Base+"/applications/"+url.PathEscape(a.ClientID)+"/grant", strings.NewReader(string(b)))
	req.SetBasicAuth(a.ClientID, a.ClientSecret)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := a.hc.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	// 404/422: GitHub no longer knows the token, which is the goal anyway.
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != 404 && resp.StatusCode != 422 {
		return fmt.Errorf("revoke returned %d", resp.StatusCode)
	}
	return nil
}

// Installation is one account (user or org) the App is installed on that
// the user can reach.
type Installation struct {
	ID      int64  `json:"id"`
	Account string `json:"account"` // login of the user or org
	// AllRepos is true when the App can see every repo of the account;
	// otherwise Repos counts the repos the installation was given.
	AllRepos bool   `json:"all_repos"`
	Repos    int    `json:"repos,omitempty"`
	URL      string `json:"-"` // where the user changes which repos it can see
}

// Installations lists the App's installations this user can reach.
func (c *Client) Installations(ctx context.Context) ([]Installation, error) {
	var res struct {
		Installations []struct {
			ID      int64 `json:"id"`
			Account struct {
				Login string `json:"login"`
			} `json:"account"`
			RepositorySelection string `json:"repository_selection"`
			HTMLURL             string `json:"html_url"`
		} `json:"installations"`
	}
	if err := c.get(ctx, "/user/installations?per_page=100", "", &res); err != nil {
		return nil, err
	}
	out := make([]Installation, 0, len(res.Installations))
	for _, in := range res.Installations {
		i := Installation{ID: in.ID, Account: in.Account.Login, AllRepos: in.RepositorySelection == "all", URL: in.HTMLURL}
		if !i.AllRepos {
			var repos struct {
				TotalCount int `json:"total_count"`
			}
			if err := c.get(ctx, fmt.Sprintf("/user/installations/%d/repositories?per_page=1", in.ID), "", &repos); err == nil {
				i.Repos = repos.TotalCount
			}
		}
		out = append(out, i)
	}
	return out, nil
}
