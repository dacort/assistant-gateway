package policy

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// DefaultMaxBytes keeps a single tool result to a few thousand tokens so one
// call can't flood an assistant's context.
const DefaultMaxBytes = 24000

const minStringCap = 160

// MaxBytes is the response budget for a tool: the tool's own rule, else the
// profile default, else DefaultMaxBytes.
func (p *Profile) MaxBytes(tool string) int {
	if b := p.Rule(tool).MaxBytes; b > 0 {
		return b
	}
	if p.MaxResponseBytes > 0 {
		return p.MaxResponseBytes
	}
	return DefaultMaxBytes
}

type FitReport struct {
	Shortened int `json:"shortened,omitempty"`
	Omitted   int `json:"omitted,omitempty"`
}

// Fit trims obj in place until its JSON fits in max bytes. Long strings are
// shortened first, because that keeps item counts and paging cursors honest;
// only if that isn't enough are trailing items dropped. A "_gateway" note
// tells the assistant what happened and how to read more.
func Fit(obj map[string]any, max int) *FitReport {
	rep := &FitReport{}
	if max <= 0 || jsonLen(obj) <= max {
		return rep
	}
	// The note added below costs bytes too.
	target := max - 300
	for limit := longestString(obj) / 2; limit >= minStringCap && jsonLen(obj) > target; limit /= 2 {
		rep.Shortened += shorten(obj, limit)
	}
	if items, ok := obj["items"].([]any); ok {
		for len(items) > 1 && jsonLen(obj) > target {
			items = items[:len(items)-1]
			obj["items"] = items
			rep.Omitted++
		}
	}
	note := fmt.Sprintf("Trimmed to fit the gateway's %d-byte response budget", max)
	if rep.Shortened > 0 {
		note += fmt.Sprintf("; %d long text fields shortened", rep.Shortened)
	}
	if rep.Omitted > 0 {
		note += fmt.Sprintf("; %d trailing items omitted (ask for a smaller limit)", rep.Omitted)
	}
	note += ". Use this tool's paging or detail arguments to read the rest."
	obj["_gateway"] = map[string]any{"truncated": true, "note": note}
	return rep
}

func jsonLen(v any) int {
	b, _ := json.Marshal(v)
	return len(b)
}

func longestString(v any) int {
	switch t := v.(type) {
	case string:
		return len(t)
	case []any:
		m := 0
		for _, e := range t {
			m = max(m, longestString(e))
		}
		return m
	case map[string]any:
		m := 0
		for _, e := range t {
			m = max(m, longestString(e))
		}
		return m
	}
	return 0
}

func shorten(v any, limit int) int {
	n := 0
	switch t := v.(type) {
	case []any:
		for i, e := range t {
			if s, ok := e.(string); ok && len(s) > limit {
				t[i] = cut(s, limit)
				n++
			} else {
				n += shorten(e, limit)
			}
		}
	case map[string]any:
		for k, e := range t {
			if s, ok := e.(string); ok && len(s) > limit {
				t[k] = cut(s, limit)
				n++
			} else {
				n += shorten(e, limit)
			}
		}
	}
	return n
}

const cutMarker = "…[cut by gateway]"

func cut(s string, limit int) string {
	// Already-cut strings shrink again on later passes; don't stack markers.
	if len(s) > len(cutMarker) && s[len(s)-len(cutMarker):] == cutMarker {
		s = s[:len(s)-len(cutMarker)]
	}
	if len(s) <= limit {
		return s + cutMarker
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + cutMarker
}
