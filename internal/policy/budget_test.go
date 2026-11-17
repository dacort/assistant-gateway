package policy

import (
	"strings"
	"testing"
)

func TestFitUnderBudgetUntouched(t *testing.T) {
	obj := map[string]any{"items": []any{map[string]any{"a": "short"}}}
	rep := Fit(obj, 1000)
	if rep.Shortened != 0 || rep.Omitted != 0 || obj["_gateway"] != nil {
		t.Fatalf("should not touch small results: %+v %v", rep, obj)
	}
}

func TestFitShortensBeforeDropping(t *testing.T) {
	items := []any{}
	for i := 0; i < 5; i++ {
		items = append(items, map[string]any{"subject": "s", "body": strings.Repeat("x", 5000)})
	}
	obj := map[string]any{"items": items, "next_cursor": "abc"}
	rep := Fit(obj, 4000)
	if jsonLen(obj) > 4000 {
		t.Fatalf("still over budget: %d", jsonLen(obj))
	}
	if rep.Omitted != 0 || len(obj["items"].([]any)) != 5 {
		t.Fatalf("items should survive when shortening is enough: %+v", rep)
	}
	if rep.Shortened == 0 || obj["next_cursor"] != "abc" || obj["_gateway"] == nil {
		t.Fatalf("expected shortened text, kept cursor, and a note: %+v %v", rep, obj["_gateway"])
	}
	body := obj["items"].([]any)[0].(map[string]any)["body"].(string)
	if strings.Count(body, cutMarker) != 1 {
		t.Fatalf("marker should appear once: %q", body[len(body)-40:])
	}
}

func TestFitDropsItemsAsLastResort(t *testing.T) {
	items := []any{}
	for i := 0; i < 200; i++ {
		items = append(items, map[string]any{"subject": strings.Repeat("y", 150), "id": i})
	}
	obj := map[string]any{"items": items}
	rep := Fit(obj, 3000)
	if jsonLen(obj) > 3000 || rep.Omitted == 0 {
		t.Fatalf("expected dropped items within budget: %+v size=%d", rep, jsonLen(obj))
	}
	if !strings.Contains(obj["_gateway"].(map[string]any)["note"].(string), "smaller limit") {
		t.Fatal("note should explain how to get the rest")
	}
}

func TestCutKeepsUTF8(t *testing.T) {
	s := strings.Repeat("é", 300)
	out := cut(s, 201)
	if !strings.HasSuffix(out, cutMarker) || !utf8Valid(out) {
		t.Fatalf("bad cut: %q", out)
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "�") == s }

func TestMaxBytesResolution(t *testing.T) {
	f, err := Parse([]byte(`
profiles:
  default:
    max_response_bytes: 5000
    tools: { a: { allow: true, max_bytes: 100 }, b: { allow: true } }
  bare: { tools: {} }
`))
	if err != nil {
		t.Fatal(err)
	}
	p := f.Profiles["default"]
	if p.MaxBytes("a") != 100 || p.MaxBytes("b") != 5000 || f.Profiles["bare"].MaxBytes("x") != DefaultMaxBytes {
		t.Fatal("max bytes resolution wrong")
	}
}
