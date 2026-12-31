// Command assistant-gateway is a privacy-first remote MCP server that sits
// between cloud AI assistants and personal data. See CLAUDE.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dacort/assistant-gateway/internal/admin"
	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/connections"
	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/login"
	"github.com/dacort/assistant-gateway/internal/mac"
	"github.com/dacort/assistant-gateway/internal/mcphttp"
	"github.com/dacort/assistant-gateway/internal/oauthserver"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/dacort/assistant-gateway/internal/secrets"
	"github.com/dacort/assistant-gateway/internal/skills"
	"github.com/dacort/assistant-gateway/internal/tools"
	"github.com/dacort/assistant-gateway/internal/web"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

var version = "dev"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if len(os.Args) > 1 && os.Args[1] == "mcp-probe" {
		if err := mcpProbe(log, os.Args[2:]); err != nil {
			log.Error("fatal", "err", err)
			os.Exit(1)
		}
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	addr := env("LISTEN_ADDR", ":8080")
	dataDir := env("DATA_DIR", "./data")
	publicURL := strings.TrimRight(env("PUBLIC_URL", defaultPublicURL()), "/")
	adminPW := os.Getenv("ADMIN_PASSWORD")
	ownerEmail := strings.TrimSpace(os.Getenv("OWNER_EMAIL"))
	mailer := smtpFromEnv()
	if adminPW == "" && (ownerEmail == "" || mailer == nil) {
		// Setup is then open: whoever reaches /setup first becomes the owner.
		log.Warn("no ADMIN_PASSWORD, and no OWNER_EMAIL with SMTP: the first person to open /setup becomes the owner")
	}
	if fake := os.Getenv("FAKE_UPSTREAM_URL"); fake != "" {
		// End-to-end tests only: Google and GitHub calls go to e2e/fakeupstream.
		log.Warn("FAKE_UPSTREAM_URL is set: Google and GitHub calls go to a test server", "url", fake)
		google.UseFakeUpstream(fake)
		github.Base = fake + "/github"
		github.OAuthBase = fake + "/github-web"
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}

	pol, err := policy.Load(env("POLICY_PATH", "policy.yaml"))
	if err != nil {
		return err
	}
	auditLog, err := audit.Open(filepath.Join(dataDir, "audit.db"))
	if err != nil {
		return err
	}
	defer auditLog.Close()
	oauth, err := oauthserver.New(filepath.Join(dataDir, "gateway.db"), publicURL, adminPW)
	if err != nil {
		return err
	}
	defer oauth.Close()
	var checkPW func(string) bool
	if oauth.HasPassword() {
		checkPW = oauth.CheckPassword
	}
	views, err := web.FromEnv()
	if err != nil {
		return err
	}
	oauth.SetWeb(views)
	cfg := login.Config{PublicURL: publicURL, OwnerEmail: ownerEmail, CheckPassword: checkPW, Web: views}
	if mailer != nil { // a nil *login.SMTP must not become a non-nil Mailer
		cfg.Mailer = mailer
	}
	signin, err := login.New(filepath.Join(dataDir, "login.db"), cfg)
	if err != nil {
		return err
	}
	defer signin.Close()
	oauth.SetLogin(signin)
	conns, err := openConnections(log, dataDir)
	if err != nil {
		return err
	}
	if conns != nil {
		defer conns.Close()
	}
	gclient, err := openGoogle(publicURL, conns)
	if err != nil {
		return err
	}
	gh := github.NewAccounts(conns, os.Getenv("GITHUB_TOKEN"))
	gh.OwnerID = signin.OwnerID
	gh.AccountURL = publicURL + "/account"
	gh.App = github.NewApp(os.Getenv("GITHUB_APP_CLIENT_ID"), os.Getenv("GITHUB_APP_CLIENT_SECRET"),
		os.Getenv("GITHUB_APP_SLUG"), publicURL+admin.GitHubCallbackPath)
	if gh.App != nil && conns == nil {
		return errors.New("GATEWAY_ENCRYPTION_KEY must be set to store GitHub App tokens")
	}
	if gh.App == nil && (os.Getenv("GITHUB_APP_CLIENT_ID") != "" || os.Getenv("GITHUB_APP_CLIENT_SECRET") != "") {
		log.Warn("GitHub App half configured: set GITHUB_APP_CLIENT_ID, GITHUB_APP_CLIENT_SECRET and GITHUB_APP_SLUG")
	}
	macStore, err := mac.OpenStore(filepath.Join(dataDir, "macs.db"))
	if err != nil {
		return err
	}
	defer macStore.Close()
	macs := mac.NewHub(macStore)
	macs.OwnerID, macs.AccountURL = signin.OwnerID, publicURL+admin.MacPath
	macs.Record = func(m mac.Mac, e mac.Event) error {
		return auditLog.Record(audit.Entry{Time: e.Time, UserID: m.UserID, ClientID: m.ID, ClientName: m.Name, Profile: "-",
			Tool: e.Kind, Args: audit.JSON(e.Detail), Decision: "allow"})
	}
	// Connections saved before users existed belong to the owner.
	adopt := func(owner string) {
		if conns != nil {
			if err := conns.Adopt(owner); err != nil {
				log.Error("cannot give old connections to the owner", "err", err)
			}
		}
	}
	if owner := signin.OwnerID(); owner != "" {
		adopt(owner)
	}
	signin.OnOwnerCreated = adopt
	approvals, err := approval.Open(filepath.Join(dataDir, "approvals.db"))
	if err != nil {
		return err
	}
	defer approvals.Close()
	signin.OnRemoveUser = func(id string) {
		if err := approvals.DeleteUser(id); err != nil {
			log.Error("cannot delete removed user's approvals", "err", err, "user", id)
		}
		if conns != nil {
			if err := conns.DeleteUser(id); err != nil {
				log.Error("cannot delete removed user's connections", "err", err, "user", id)
			}
		}
		if err := macs.RemoveUser(id); err != nil {
			log.Error("cannot unpair removed user's Macs", "err", err, "user", id)
		}
		if err := oauth.RevokeUser(id); err != nil {
			log.Error("cannot revoke removed user's clients", "err", err, "user", id)
		}
	}

	catalog, err := skills.Load()
	if err != nil {
		return err
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "assistant-gateway", Title: "Private assistant gateway", Version: version},
		&mcp.ServerOptions{
			Instructions: "Read-only access to the signed-in user's mail, calendar and GitHub, and to notes on their own Mac if they paired one, filtered by policy. If they turned it on there, also a separate web browser on that Mac that you can use for them, but not to buy things. Every call is logged. The user may have several Google accounts connected; whoami lists them, and mail and calendar tools take an optional account.\n\n" + catalog.Instructions(),
			Capabilities: skills.Capabilities(),
		})
	deps := &tools.Deps{Policy: pol, Audit: auditLog, Google: gclient, GitHub: gh, Macs: macs, Logger: log, Approvals: approvals, PublicURL: publicURL}
	tools.Register(server, deps)
	catalog.Register(server)

	mcpURL := publicURL + "/mcp"
	prmURL := publicURL + "/.well-known/oauth-protected-resource"
	mcpHandler := catalog.Intercept(mcphttp.New(server, log),
		func(r *http.Request, method, uri string, ok bool) {
			e := audit.Entry{ClientID: "anonymous", ClientName: "anonymous", Profile: "-", Tool: method, Decision: "allow"}
			if ti := auth.TokenInfoFromContext(r.Context()); ti != nil {
				e.UserID = ti.UserID
				e.ClientID, _ = ti.Extra["client_id"].(string)
				e.ClientName, _ = ti.Extra["client_name"].(string)
			}
			if uri != "" {
				e.Args = audit.JSON(map[string]string{"uri": uri})
			}
			if !ok {
				e.Decision, e.Reason = "error", "unknown skill"
			}
			if err := auditLog.Record(e); err != nil {
				log.Error("audit write failed", "err", err, "method", method)
			}
		})
	protected := auth.RequireBearerToken(oauth.VerifyToken, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: prmURL,
		Scopes:              []string{oauthserver.Scope},
	})(mcphttp.LogRequests(log, mcpHandler))

	mux := http.NewServeMux()
	mux.Handle("/mcp", protected)
	prm := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               mcpURL,
		AuthorizationServers:   []string{publicURL},
		ScopesSupported:        []string{oauthserver.Scope},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "Private assistant gateway",
	})
	// Clients derive the metadata path either from the origin or from the
	// resource path (RFC 9728 §3.1), so serve both.
	mux.Handle("/.well-known/oauth-protected-resource", prm)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", prm)
	oauth.Routes(mux)
	adm := &admin.Admin{OAuth: oauth, Audit: auditLog, Google: gclient, GitHub: gh, Macs: macs, Approvals: approvals, Login: signin, Policy: pol, Secure: strings.HasPrefix(publicURL, "https://"), Web: views, MCPURL: mcpURL}
	adm.Routes(mux)
	macs.Routes(mux, log)
	signin.Routes(mux, adm.Member, adm.Owner)
	views.Routes(mux)
	// Public pages for the Google consent screen's Branding settings.
	contact := strings.TrimSpace(os.Getenv("CONTACT_EMAIL"))
	if contact == "" {
		contact = ownerEmail
	}
	for page, title := range map[string]string{"privacy": "Privacy policy", "terms": "Terms of service"} {
		mux.HandleFunc("GET /"+page, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
			views.Render(w, r, http.StatusOK, page, web.Page{Title: title, Data: web.LegalView{Contact: contact}})
		})
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	// Browsers go to Home, which sends signed-out visitors to sign in (or to
	// setup before there's an owner). Other clients get one line of text.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept"), "text/html") {
			http.Redirect(w, r, "/account", http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("assistant-gateway: MCP endpoint at " + mcpURL + "\n"))
	})

	handler := nosniff(mux)
	if strings.HasPrefix(publicURL, "https://") {
		handler = hsts(handler)
	}
	srv := &http.Server{Addr: addr, Handler: logRequests(log, handler), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		macs.Close() // their streams never end by themselves
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", addr, "mcp", mcpURL, "google", gclient != nil, "github_env_token", os.Getenv("GITHUB_TOKEN") != "", "github_app", gh.App != nil, "token_storage", conns != nil)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// defaultPublicURL is the app's fly.dev address on Fly.io, which sets
// FLY_APP_NAME, and localhost anywhere else.
func defaultPublicURL() string {
	if app := os.Getenv("FLY_APP_NAME"); app != "" {
		return "https://" + app + ".fly.dev"
	}
	return "http://localhost:8080"
}

// smtpFromEnv returns the mailer for sign-in links, or nil if SMTP isn't set.
func smtpFromEnv() *login.SMTP {
	host, from := os.Getenv("SMTP_HOST"), os.Getenv("SMTP_FROM")
	if host == "" || from == "" {
		return nil
	}
	return &login.SMTP{Host: host, Port: env("SMTP_PORT", "587"), Username: os.Getenv("SMTP_USERNAME"),
		Password: os.Getenv("SMTP_PASSWORD"), From: from}
}

// openConnections opens the sealed store for connected accounts (Google
// accounts, users' GitHub tokens). It is nil without GATEWAY_ENCRYPTION_KEY.
func openConnections(log *slog.Logger, dataDir string) (*connections.Store, error) {
	key := os.Getenv("GATEWAY_ENCRYPTION_KEY")
	if key == "" {
		return nil, nil
	}
	keys, err := secrets.NewKeyring(key, os.Getenv("GATEWAY_ENCRYPTION_KEY_PREVIOUS"))
	if err != nil {
		return nil, err
	}
	conns, err := connections.Open(filepath.Join(dataDir, "connections.db"), keys)
	if err != nil {
		return nil, err
	}
	if n, err := conns.Rotate(); err != nil {
		conns.Close()
		return nil, fmt.Errorf("re-sealing connections with the current key: %w", err)
	} else if n > 0 {
		log.Info("re-sealed connections with the current encryption key; GATEWAY_ENCRYPTION_KEY_PREVIOUS can be removed", "count", n)
	}
	return conns, nil
}

// openGoogle sets up the Google OAuth client, or returns nil when Google
// isn't configured.
func openGoogle(publicURL string, conns *connections.Store) (*google.Accounts, error) {
	id, secret := os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET")
	if id == "" || secret == "" {
		return nil, nil
	}
	if conns == nil {
		return nil, errors.New("GATEWAY_ENCRYPTION_KEY must be set to store Google tokens")
	}
	g := google.New(id, secret, publicURL+admin.GoogleCallbackPath, conns)
	g.AccountURL = publicURL + "/account"
	return g, nil
}

// nosniff stops browsers from guessing a response is a page or script.
func nosniff(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// hsts tells browsers to use HTTPS only, so session cookies and sign-in
// links never go over plain HTTP after the first visit.
func hsts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		// Path only: query strings on /authorize and the Google callback carry codes.
		log.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) { s.status = code; s.ResponseWriter.WriteHeader(code) }

// Unwrap lets handlers set deadlines on the connection.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Flush keeps SSE streaming working through the wrapper.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
