package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/dacort/assistant-gateway/internal/google"
)

// mcpProbe is the Phase 0 spike for moving Google calls onto Google's
// Workspace MCP servers. For each connected Google account it connects to
// the Gmail and Calendar MCP servers with that account's stored token, lists
// their tools and tries one read call each, then prints a JSON report. The
// report holds no mail or calendar content: tool names, argument names,
// result sizes and error messages only. Run it where the gateway's data and
// environment are, e.g.
//
//	fly ssh console -C "/assistant-gateway mcp-probe"
func mcpProbe(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("mcp-probe", flag.ContinueOnError)
	only := fs.String("account", "", "probe only this Google account (email address)")
	path := fs.String("path", "/mcp/v1self", "MCP path on each server: /mcp/v1self or /mcp/v1")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dataDir := env("DATA_DIR", "./data")
	publicURL := strings.TrimRight(env("PUBLIC_URL", defaultPublicURL()), "/")
	conns, err := openConnections(log, dataDir)
	if err != nil {
		return err
	}
	if conns == nil {
		return errors.New("GATEWAY_ENCRYPTION_KEY is not set")
	}
	defer conns.Close()
	g, err := openGoogle(publicURL, conns)
	if err != nil {
		return err
	}
	if g == nil {
		return errors.New("GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET are not set")
	}
	list, err := conns.ListProvider(google.Provider)
	if err != nil {
		return err
	}

	ctx := context.Background()
	today := time.Now().UTC()
	// Calendar MCP wants times without an offset, plus timeZone.
	const localTime = "2006-01-02T15:04:05"
	plan := map[google.Service]struct {
		calls    []google.ProbeCall
		describe []string
	}{
		google.Gmail: {
			// The same search with each view, plus sent mail, to see which
			// results Google withholds as DATA_PROTECTION_POLICY.
			calls: []google.ProbeCall{
				{Tool: "search_threads", Args: map[string]any{"query": "newer_than:30d", "pageSize": 10}},
				{Tool: "search_threads", Label: "ids", Args: map[string]any{"query": "newer_than:30d", "pageSize": 10, "view": "THREAD_VIEW_IDS_ONLY"}},
				{Tool: "search_threads", Label: "metadata", Args: map[string]any{"query": "newer_than:30d", "pageSize": 10, "view": "THREAD_VIEW_METADATA_ONLY"}},
				{Tool: "search_threads", Label: "sent", Args: map[string]any{"query": "in:sent newer_than:30d", "pageSize": 10}},
			},
			describe: []string{"search_threads", "get_thread", "get_message", "list_labels"},
		},
		google.Calendar: {
			calls: []google.ProbeCall{{Tool: "list_events", Args: map[string]any{
				"startTime": today.Format(localTime), "endTime": today.Add(14 * 24 * time.Hour).Format(localTime), "timeZone": "UTC", "pageSize": 10}}},
			describe: []string{"list_events", "get_event", "search_events", "list_calendars"},
		},
	}
	var reports []google.ProbeReport
	for _, c := range list {
		if *only != "" && !strings.EqualFold(c.Account, *only) {
			continue
		}
		a, err := g.Account(ctx, c.UserID, c.Account)
		if err != nil {
			reports = append(reports, google.ProbeReport{Account: c.Account, Error: err.Error()})
			continue
		}
		for _, svc := range google.Services {
			p := plan[svc]
			calls := p.calls
			if !a.Can(svc) {
				calls = nil // still see whether the server accepts the token
			}
			reports = append(reports, a.ProbeMCP(ctx, google.WorkspaceMCP[svc]+*path, calls, p.describe))
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(reports)
}
