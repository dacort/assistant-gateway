package admin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/web"
)

// githubView describes the user's GitHub connection for the account page.
// For an App connection it asks GitHub where the App is installed, since
// that, not the authorization, decides which repos assistants can see.
func (a *Admin) githubView(r *http.Request, userID string) web.GitHubStatus {
	st := a.GitHub.State(userID)
	v := web.GitHubStatus{Configured: true, Login: st.Login, Source: st.Source, CanStore: a.GitHub.CanStore(),
		AppConfigured: a.GitHub.App != nil, Level: st.Level, NeedsReconnect: st.NeedsReconnect}
	if a.GitHub.App != nil {
		v.InstallURL = a.GitHub.App.InstallURL()
	}
	if st.Source == github.SourceApp && !st.NeedsReconnect && a.GitHub.App != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		ins, err := a.GitHub.Installations(ctx, userID)
		if err != nil {
			v.InstallError = "Couldn't ask GitHub where the app is installed: " + err.Error()
			// A refused token is marked while listing; show Reconnect now.
			v.NeedsReconnect = a.GitHub.State(userID).NeedsReconnect
		}
		for _, i := range ins {
			v.Installations = append(v.Installations, web.GitHubInstallation{Account: i.Account, AllRepos: i.AllRepos, Repos: i.Repos, URL: i.URL})
		}
	}
	return v
}

var githubLevels = []web.GitHubLevel{
	{Name: github.LevelRead, Label: "Read", Available: true, Selected: true,
		Description: "Search repos and code, read files, issues and pull requests, in the repos you install the app on"},
	{Name: "write", Label: "Read and write",
		Description: "Comment on issues and pull requests, with your OK each time"},
}

const githubStateCookie = "gw_github_state"

// githubStart shows what connecting through the GitHub App shares, and with
// level=read sends the user to GitHub to authorize it.
func (a *Admin) githubStart(w http.ResponseWriter, r *http.Request) {
	if a.GitHub == nil || a.GitHub.App == nil {
		http.Error(w, "No GitHub App is configured on this gateway", http.StatusNotFound)
		return
	}
	me := login.UserFrom(r.Context())
	st := a.GitHub.State(me.ID)
	level := r.URL.Query().Get("level")
	if level != github.LevelRead {
		msg := ""
		if level != "" {
			msg = "Only read access is available so far."
		}
		v := web.GitHubConnectView{Reconnect: st.NeedsReconnect, Levels: githubLevels}
		if st.Source == github.SourceApp {
			v.Login = st.Login
		}
		a.render(w, r, http.StatusOK, "github", "Connect GitHub", msg, v)
		return
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	state := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: githubStateCookie, Value: state + "." + level, Path: GitHubCallbackPath, MaxAge: 600,
		HttpOnly: true, Secure: a.Secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, a.GitHub.App.AuthURL(state), http.StatusFound)
}

// githubCallback stores the user's token, then sends them on to install the
// App if it isn't installed anywhere they can reach: without an
// installation the token sees only public repos.
func (a *Admin) githubCallback(w http.ResponseWriter, r *http.Request) {
	if a.GitHub == nil || a.GitHub.App == nil {
		http.Error(w, "No GitHub App is configured on this gateway", http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	c, err := r.Cookie(githubStateCookie)
	var state, level string
	if err == nil {
		state, level, _ = strings.Cut(c.Value, ".")
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(state), []byte(q.Get("state"))) != 1 {
		http.Error(w, "state mismatch; start again from your account page", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: githubStateCookie, Path: GitHubCallbackPath, MaxAge: -1, HttpOnly: true, Secure: a.Secure})
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			http.Redirect(w, r, "/account", http.StatusSeeOther)
			return
		}
		http.Error(w, "GitHub returned error: "+e, http.StatusBadRequest)
		return
	}
	if level != github.LevelRead {
		http.Error(w, "start again from your account page", http.StatusBadRequest)
		return
	}
	me := login.UserFrom(r.Context())
	if _, err := a.GitHub.ConnectApp(r.Context(), me.ID, q.Get("code"), level); err != nil {
		http.Error(w, "connecting GitHub failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if ins, err := a.GitHub.Installations(r.Context(), me.ID); err == nil && len(ins) == 0 {
		http.Redirect(w, r, a.GitHub.App.InstallURL(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
