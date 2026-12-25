package tools

import (
	"context"
	"fmt"
	"time"

	"github.com/dacort/assistant-gateway/internal/approval"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Multi round-trip requests (SEP-2322) replace server-to-client requests
// from this protocol version on.
const mrtrProtocolVersion = "2026-07-28"

// itemKey identifies a withheld result across retries, whatever arguments
// the client used to reach it.
func itemKey(root map[string]string) string {
	id := root["thread_id"]
	if id == "" {
		id = root["id"]
	}
	if id == "" || root["account"] == "" {
		return ""
	}
	return root["account"] + ":" + id
}

// askApproval sends the owner to the gateway's approval page by the best
// route the client supports. Only URL-mode elicitation is used: in form
// mode the client itself returns the answer, so a misbehaving client could
// approve its own request. On the gateway's page, the owner's admin
// password decides.
func (d *Deps) askApproval(req *mcp.CallToolRequest, c caller, r approval.Request, created bool) (*mcp.CallToolResult, any, error) {
	link := d.PublicURL + "/account/approvals/" + r.ID
	what := "an item"
	if from := r.Summary["from"]; from != "" {
		what = "a message from " + from
	} else if org := r.Summary["organizer"]; org != "" {
		what = "an event organized by " + org
	}
	next := "Give the user this link and ask them to approve. When they say they have, repeat this exact call."
	msg := fmt.Sprintf("%s wants to read %s that the gateway withholds (%s). Approve or deny it on the gateway.", c.ClientName, what, r.Rule)
	if r.Message != "" {
		msg = r.Message
		next += " If another source would do, use that instead of waiting."
	}
	// Summary was taken before redaction; this text goes to the client.
	msg = c.Profile.RedactString(msg, nil)

	caps := req.ClientCapabilities()
	// Elicit once per request. A client may retry as soon as the user opens
	// the link, before deciding; re-eliciting would prompt them again.
	if created && caps != nil && caps.Elicitation != nil && caps.Elicitation.URL != nil {
		elicit := &mcp.ElicitParams{Mode: "url", Message: msg, URL: link, ElicitationID: r.ID}
		// The client retries the call once the user is done; the retry finds
		// the decision in the store, so nothing is carried in RequestState.
		if req.ProtocolVersion() >= mrtrProtocolVersion {
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{r.ID: elicit}}, nil, nil
		}
		if ss := req.Session; ss != nil {
			d.Approvals.OnDecide(r.ID, func(approval.Status) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := ss.NotifyElicitationComplete(ctx, &mcp.ElicitationCompleteParams{ElicitationID: r.ID}); err != nil {
					d.Logger.Info("elicitation complete not delivered", "err", err, "approval", r.ID)
				}
			})
		}
		return nil, nil, mcp.URLElicitationRequiredError([]*mcp.ElicitParams{elicit})
	}

	return nil, map[string]any{
		"withheld": true,
		"reason":   msg,
		"approval": map[string]any{
			"status":     "pending",
			"url":        link,
			"expires_at": r.Expires.UTC().Format(time.RFC3339),
			"next_step":  next,
		},
	}, nil
}

// elicitationModes lists the elicitation modes a client declared. An empty
// elicitation object means form only, per the spec's backward compatibility.
func elicitationModes(caps *mcp.ClientCapabilities) []string {
	modes := []string{}
	if caps == nil || caps.Elicitation == nil {
		return modes
	}
	e := caps.Elicitation
	if e.Form != nil || e.URL == nil {
		modes = append(modes, "form")
	}
	if e.URL != nil {
		modes = append(modes, "url")
	}
	return modes
}

// stillLiftable keeps the rules a grant lifts that the current policy would
// still lift for the same withheld rule.
func stillLiftable(granted, now map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k, v := range granted {
		if v && now[k] {
			out[k] = true
		}
	}
	return out
}
