package tools

import (
	"strings"
	"testing"

	"github.com/dacort/assistant-gateway/internal/google"
	"github.com/dacort/assistant-gateway/internal/policy"
)

func TestNoteWithheld(t *testing.T) {
	m := map[string]any{"items": []any{}}
	noteWithheld(m, &policy.Report{Dropped: map[string]int{}})
	if _, ok := m["_gateway"]; ok {
		t.Fatal("note added with nothing withheld")
	}

	// Merges with a budget note rather than replacing it.
	m["_gateway"] = map[string]any{"truncated": true, "note": "Trimmed."}
	noteWithheld(m, &policy.Report{Dropped: map[string]int{"sign_in_code": 2, "password_reset": 1}})
	g := m["_gateway"].(map[string]any)
	if g["truncated"] != true || g["withheld"].(map[string]int)["sign_in_code"] != 2 {
		t.Fatalf("gateway note: %+v", g)
	}
	note := g["note"].(string)
	if !strings.HasPrefix(note, "Trimmed. 3 result(s) withheld") || !strings.Contains(note, "password_reset, sign_in_code") {
		t.Fatalf("note: %q", note)
	}
}

// The shipped policy must not mask Gmail links as magic links.
func TestThreadLinkSurvivesPolicy(t *testing.T) {
	pol, err := policy.Load("../../policy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	link := google.ThreadLink("login.auth+token@example.com", "1a1ea49982e5a136")
	out, rep, err := pol.ProfileFor("", "", "").Apply(map[string]any{"link": link}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out["link"] != link || len(rep.Redactions) != 0 {
		t.Fatalf("link changed to %v (%v)", out["link"], rep.Redactions)
	}
}
