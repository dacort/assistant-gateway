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
	"log/slog"
	"net/http"
	"regexp"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Stateless is the first protocol version served by the stateless handler.
const Stateless = "2026-07-28"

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

// UsesStateless reports whether a request with this MCP-Protocol-Version
// header is served statelessly. Versions newer than the SDK knows go there
// too, so its UnsupportedProtocolVersion answer lists 2026-07-28 for the
// client to fall back to.
func UsesStateless(version string) bool {
	return versionShape.MatchString(version) && version >= Stateless
}
