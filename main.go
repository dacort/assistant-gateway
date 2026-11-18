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
	"github.com/dacort/assistant-gateway/internal/oauthserver"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/dacort/assistant-gateway/internal/secrets"
	"github.com/dacort/assistant-gateway/internal/skills"
	"github.com/dacort/assistant-gateway/internal/tools"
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
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	addr := env("LISTEN_ADDR", ":8080")
	dataDir := env("DATA_DIR", "./data")
	publicURL := strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/")
	adminPW := os.Getenv("ADMIN_PASSWORD")
	ownerEmail := strings.TrimSpace(os.Getenv("OWNER_EMAIL"))
	mailer := smtpFromEnv()
	if adminPW == "" && (ownerEmail == "" || mailer == nil) {
		// Without one of these there'd be no way to sign in the first time.
		return errors.New("set ADMIN_PASSWORD, or OWNER_EMAIL plus SMTP_HOST and SMTP_FROM for email sign-in")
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
	cfg := login.Config{PublicURL: publicURL, OwnerEmail: ownerEmail, CheckPassword: checkPW}
	if mailer != nil { // a nil *login.SMTP must not become a non-nil Mailer
		cfg.Mailer = mailer
	}
	signin, err := login.New(filepath.Join(dataDir, "login.db"), cfg)
	if err != nil {
		return err
	}
	defer signin.Close()
	oauth.SetLogin(signin)
	gclient, conns, err := openGoogle(log, dataDir, publicURL)
	if err != nil {
		return err
	}
	if conns != nil {
		defer conns.Close()
	}
	gh := github.New(os.Getenv("GITHUB_TOKEN"))

	catalog, err := skills.Load()
	if err != nil {
		return err
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "assistant-gateway", Title: "Private assistant gateway", Version: version},
		&mcp.ServerOptions{
			Instructions: "Read-only access to the owner's mail, calendar and GitHub, filtered by policy. Every call is logged. The owner may have several Google accounts connected; whoami lists them, and mail and calendar tools take an optional account.\n\n" + catalog.Instructions(),
			Capabilities: skills.Capabilities(),
		})
	approvals := approval.NewStore()
	deps := &tools.Deps{Policy: pol, Audit: auditLog, Google: gclient, GitHub: gh, Logger: log, Approvals: approvals, PublicURL: publicURL}
	tools.Register(server, deps)
	catalog.Register(server)

	mcpURL := publicURL + "/mcp"
	prmURL := publicURL + "/.well-known/oauth-protected-resource"
	mcpHandler := catalog.Intercept(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil),
		func(r *http.Request, method, uri string, ok bool) {
			e := audit.Entry{ClientID: "anonymous", ClientName: "anonymous", Profile: "-", Tool: method, Decision: "allow"}
			if ti := auth.TokenInfoFromContext(r.Context()); ti != nil {
				e.ClientID = ti.UserID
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
	})(mcpHandler)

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
	adm := &admin.Admin{OAuth: oauth, Audit: auditLog, Google: gclient, Approvals: approvals, Login: signin, Secure: strings.HasPrefix(publicURL, "https://")}
	adm.Routes(mux)
	signin.Routes(mux, adm.Protect)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("assistant-gateway: MCP endpoint at " + mcpURL + "\n"))
	})

	srv := &http.Server{Addr: addr, Handler: logRequests(log, mux), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", addr, "mcp", mcpURL, "google", gclient != nil, "github", gh.Configured())
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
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

// openGoogle sets up connected-account storage and the Google OAuth client.
// Both are nil when Google isn't configured.
func openGoogle(log *slog.Logger, dataDir, publicURL string) (*google.Accounts, *connections.Store, error) {
	id, secret := os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET")
	if id == "" || secret == "" {
		return nil, nil, nil
	}
	key := os.Getenv("GATEWAY_ENCRYPTION_KEY")
	if key == "" {
		return nil, nil, errors.New("GATEWAY_ENCRYPTION_KEY must be set to store Google tokens")
	}
	keys, err := secrets.NewKeyring(key, os.Getenv("GATEWAY_ENCRYPTION_KEY_PREVIOUS"))
	if err != nil {
		return nil, nil, err
	}
	conns, err := connections.Open(filepath.Join(dataDir, "connections.db"), keys)
	if err != nil {
		return nil, nil, err
	}
	if n, err := conns.Rotate(); err != nil {
		conns.Close()
		return nil, nil, fmt.Errorf("re-sealing connections with the current key: %w", err)
	} else if n > 0 {
		log.Info("re-sealed connections with the current encryption key; GATEWAY_ENCRYPTION_KEY_PREVIOUS can be removed", "count", n)
	}
	g := google.New(id, secret, publicURL+"/admin/google/callback", conns)
	// Single-account token file from before connections existed.
	if err := g.ImportLegacy(filepath.Join(dataDir, "google-token.enc"), key); err != nil {
		log.Error("cannot import old Google token; reconnect at /admin", "err", err)
	}
	// Per-account token files from the interim multi-account build.
	n, err := g.ImportDir(filepath.Join(dataDir, "google"), key)
	if err != nil {
		log.Error("some Google token files were not imported; reconnect those accounts at /admin", "err", err)
	}
	if n > 0 {
		log.Info("imported Google accounts", "count", n)
	}
	return g, conns, nil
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

// Flush keeps SSE streaming working through the wrapper.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
