// Package mcphttp serves one MCP server over Streamable HTTP to clients of
// both protocol generations.
//
// go-sdk v1.8.0 serves the 2026-07-28 protocol (SEP-2575) only from a
// stateless handler, and a stateful one answers such requests with
// UnsupportedProtocolVersion. Some clients (ChatGPT) don't fall back from
// that. A stateless handler, on the other hand, gives older clients a
// throwaway session per POST: their initialize capabilities are forgotten
// and there is no GET stream, which breaks approval elicitation and the
// elicitation/complete notification. So each request goes to the handler
// its MCP-Protocol-Version header asks for.
package mcphttp

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Stateless is the first protocol version served by the stateless handler.
const Stateless = "2026-07-28"

const maxInitializeLogBytes = 64 << 10

// Versions are dates, so string order is release order. Anything else goes
// to the stateful handler, which rejects unsupported versions with a 400;
// a plain string comparison would send "zzz" to the stateless one.
var versionShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// New returns a handler that serves server to every protocol version.
func New(server *mcp.Server, logger *slog.Logger) http.Handler {
	get := func(*http.Request) *mcp.Server { return server }
	stateful := mcp.NewStreamableHTTPHandler(get, &mcp.StreamableHTTPOptions{Logger: logger})
	stateless := mcp.NewStreamableHTTPHandler(get, &mcp.StreamableHTTPOptions{Stateless: true, Logger: logger})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UsesStateless(r.Header.Get("MCP-Protocol-Version")) {
			stateless.ServeHTTP(w, r)
			return
		}
		stateful.ServeHTTP(w, r)
	})
}

// LogRequests logs transport metadata, the caller, and legacy initialize
// client details. It must run after the bearer token check.
func LogRequests(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := r.Header.Get("MCP-Protocol-Version")
		args := []any{
			"http_method", r.Method,
			"protocol_version", version,
			"mcp_method", r.Header.Get("Mcp-Method"),
			"has_session", r.Header.Get("Mcp-Session-Id") != "",
			"user_agent", clip(r.UserAgent()),
		}
		if ti := auth.TokenInfoFromContext(r.Context()); ti != nil {
			oauthClient, _ := ti.Extra["client_name"].(string)
			args = append(args, "user_id", ti.UserID, "oauth_client", clip(oauthClient))
		}
		if r.Method == http.MethodPost && !UsesStateless(version) && r.Body != nil {
			// Read at most one byte past the limit, then put it back in
			// front of the rest of the body for the next handler.
			body, err := io.ReadAll(io.LimitReader(r.Body, maxInitializeLogBytes+1))
			if err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
			if len(body) <= maxInitializeLogBytes {
				args = append(args, initializeDetails(body)...)
			}
		}
		logger.InfoContext(r.Context(), "MCP request", args...)
		next.ServeHTTP(w, r)
	})
}

// initializeDetails returns the client's details from a legacy initialize
// request body, or nil for anything else.
func initializeDetails(body []byte) []any {
	var request struct {
		Method string `json:"method"`
		Params struct {
			ProtocolVersion string `json:"protocolVersion"`
			ClientInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"clientInfo"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &request) != nil || request.Method != "initialize" {
		return nil
	}
	return []any{
		"client_protocol_version", clip(request.Params.ProtocolVersion),
		"client_name", clip(request.Params.ClientInfo.Name),
		"client_version", clip(request.Params.ClientInfo.Version),
	}
}

// clip bounds a client-chosen string before it is logged.
func clip(s string) string {
	const max = 200
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "…"
}

// UsesStateless reports whether a request with this MCP-Protocol-Version
// header is served statelessly. Versions newer than the SDK knows go there
// too, so its UnsupportedProtocolVersion answer lists 2026-07-28 for the
// client to fall back to.
func UsesStateless(version string) bool {
	return versionShape.MatchString(version) && version >= Stateless
}
