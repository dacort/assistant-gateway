package tools

import (
	"context"
	"slices"

	"github.com/dacort/assistant-gateway/internal/mac"
	"github.com/dacort/assistant-gateway/internal/policy"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tools that run on the user's own Mac. They are defined here rather than
// by the helper app, so a Mac can't add tools or change what one says it does.

type searchNotesIn struct {
	Query  string `json:"query,omitempty" jsonschema:"Words to find in note titles and text; every word must match. Omit to list the most recently changed notes."`
	Folder string `json:"folder,omitempty" jsonschema:"Only notes in this folder, by name"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max notes to return (default 10)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type readNoteIn struct {
	ID     string `json:"id" jsonschema:"Note ID from search_notes"`
	Offset int    `json:"offset,omitempty" jsonschema:"Character offset to continue from (use next_offset)"`
}

type macConnector struct{}

func (macConnector) Name() string { return "mac" }

func (macConnector) Status(_ context.Context, d *Deps, c caller) map[string]any {
	out := map[string]any{"configured": false}
	if d.Macs == nil {
		return out
	}
	macs, err := d.Macs.List(c.UserID)
	if err != nil {
		return map[string]any{"configured": false, "error": err.Error()}
	}
	list := []map[string]any{}
	for _, m := range macs {
		e := map[string]any{"name": m.Name, "connected": m.Online}
		if m.Online {
			// Only names the gateway defines: the rest is the Mac's own wording.
			e["tools"] = slices.DeleteFunc(slices.Clone(m.Tools), func(t string) bool { return !d.names[t] })
		}
		list = append(list, e)
	}
	out["configured"], out["macs"] = len(list) > 0, list
	return out
}

// onMac runs a tool of the same name on the calling user's Mac.
func onMac(ctx context.Context, d *Deps, c caller, tool string, args any) (map[string]any, error) {
	return d.Macs.Call(ctx, c.UserID, mac.Caller{ClientID: c.ClientID, Name: c.ClientName}, tool, args)
}

// paged hands part of a note to policy with the text the Mac sent around
// it, so masking sees past where it was cut.
func paged(note map[string]any, field string) {
	text, ok := note[field].(string)
	if !ok {
		return
	}
	count := func(k string) int {
		n, _ := note[k].(float64)
		return int(min(max(n, 0), float64(len(text))))
	}
	note[field] = policy.Window{Text: text, Before: count("before"), After: count("after")}
	delete(note, "before")
	delete(note, "after")
}

func (macConnector) register(s *mcp.Server, d *Deps) {
	if d.Macs == nil {
		return
	}
	add(s, d, "search_notes", "Search Apple Notes on the user's Mac, newest change first. Returns titles, folders and a short snippet; use read_note for the text.",
		func(ctx context.Context, c caller, in searchNotesIn) (any, error) {
			in.Limit = c.Profile.Limit("search_notes", in.Limit, 10)
			res, err := onMac(ctx, d, c, "search_notes", in)
			if err != nil {
				return nil, err
			}
			items, _ := res["items"].([]any)
			for _, it := range items {
				if note, ok := it.(map[string]any); ok {
					paged(note, "snippet")
				}
			}
			return res, nil
		})
	add(s, d, "read_note", "Read one Apple note as text, with checklists as [ ] and [x]. Attachments are listed by name only.",
		func(ctx context.Context, c caller, in readNoteIn) (any, error) {
			in.Offset = max(in.Offset, 0)
			res, err := onMac(ctx, d, c, "read_note", in)
			if err != nil {
				return nil, err
			}
			paged(res, "text")
			return res, nil
		})
	registerBrowser(s, d)
}
