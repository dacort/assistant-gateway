package admin

import (
	"strings"
	"testing"

	"github.com/dacort/assistant-gateway/internal/audit"
	"github.com/dacort/assistant-gateway/internal/policy"
)

func TestReadArgs(t *testing.T) {
	for raw, want := range map[string]string{
		`{"account":"a@b","query":"from:stripe invoice","limit":5}`: "from:stripe invoice",
		`{"repo":"torvalds/linux","path":"README"}`:                 "torvalds/linux README",
		`{"repo":"o/r","number":3}`:                                 "o/r #3",
		`{"days":7}`:                                                "days: 7",
		`{}`:                                                        "",
		``:                                                          "",
		`not json`:                                                  "not json",
	} {
		if _, got := readArgs(raw); got != want {
			t.Errorf("readArgs(%q) = %q, want %q", raw, got, want)
		}
	}
	kv, _ := readArgs(`{"query":"x","account":"a@b"}`)
	if len(kv) != 2 || kv[0].Key != "query" || kv[1].Value != "a@b" {
		t.Errorf("kv keeps order and every key: %+v", kv)
	}
}

func TestActivityResult(t *testing.T) {
	pol := &policy.File{Profiles: map[string]*policy.Profile{"default": {
		Tools: map[string]policy.ToolRule{"search_mail": {Allow: true, MaxResults: 25, MaxLookbackDays: 365}},
	}}}
	a := &Admin{Policy: pol}
	for _, c := range []struct {
		e              audit.Entry
		status, result string
	}{
		{audit.Entry{Tool: "search_mail", Decision: "allow", ResultN: 12}, "ok", "12 threads"},
		{audit.Entry{Tool: "read_pr", Decision: "allow", ResultN: 1}, "ok", "1 PR"},
		{audit.Entry{Tool: "whoami", Decision: "allow", ResultN: 1}, "ok", "Allowed"},
		{audit.Entry{Tool: "search_mail", Decision: "allow", ResultN: 3, Redactions: `{"redactions":{"card_number":2},"dropped":{"sign_in_code":4}}`}, "warn", "3 threads · 2 masked, 4 removed"},
		{audit.Entry{Tool: "read_thread", Decision: "withheld"}, "warn", "Withheld"},
		{audit.Entry{Tool: "read_thread", Decision: "approval_required"}, "warn", "Waiting for you"},
		{audit.Entry{Tool: "read_repo_file", Decision: "deny"}, "bad", "Denied"},
		{audit.Entry{Tool: "read_repo_file", Decision: "error"}, "bad", "Failed"},
		{audit.Entry{Tool: "approval", Decision: "approved"}, "ok", "Approved"},
		{audit.Entry{Tool: "approval", Decision: "denied"}, "bad", "Declined"},
	} {
		c.e.Profile = "default"
		v := a.activityEntry(c.e)
		if v.Status != c.status || v.Result != c.result {
			t.Errorf("%s/%s: got %s %q, want %s %q", c.e.Tool, c.e.Decision, v.Status, v.Result, c.status, c.result)
		}
	}
	v := a.activityEntry(audit.Entry{Profile: "default", Tool: "search_mail", Decision: "allow", ResultB: 12000,
		Redactions: `{"redactions":{"card_number":2}}`})
	if v.MaxBytes != policy.DefaultMaxBytes || v.BytesPct != 50 || v.Limits != "25 results, 365 days" {
		t.Errorf("limits: %+v", v)
	}
	if len(v.Changes) != 1 || !strings.Contains(v.Changes[0].Value, "card_number ×2") {
		t.Errorf("changes: %+v", v.Changes)
	}
}
