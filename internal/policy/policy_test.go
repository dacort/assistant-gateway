package policy

import (
	"os"
	"strings"
	"testing"
)

func loadRepoPolicy(t *testing.T) *File {
	t.Helper()
	b, err := os.ReadFile("../../policy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestRepoPolicyParses(t *testing.T) {
	f := loadRepoPolicy(t)
	p := f.ProfileFor("anything", "anything", "")
	if p.Name != "default" {
		t.Fatalf("got profile %q", p.Name)
	}
	if !p.Rule("search_mail").Allow {
		t.Fatal("search_mail should be allowed")
	}
	if p.Rule("send_mail").Allow {
		t.Fatal("unlisted tools must be denied")
	}
}

func TestRedaction(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	cases := []struct {
		in       string
		rule     string
		mustLose string
	}{
		{"Your code is 482913, it expires soon", "one_time_code", "482913"},
		{"OTP: 1234", "one_time_code", "1234"},
		{"card 4111 1111 1111 1111 charged", "card_number", "4111 1111 1111 1111"},
		{"card 4111-1111-1111-1111", "card_number", "1111-1111"},
		{"ssn 123-45-6789", "us_ssn", "123-45-6789"},
		{"api_key=sk_live_abcdefghijklmnop", "bearer_token", "sk_live_abcdefghijklmnop"},
		{"leaked ghp_abcdefghijklmnopqrstuvwxyz0123456789", "github_token", "ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"click https://example.com/reset?token=abc123", "magic_link", "token=abc123"},
	}
	for _, c := range cases {
		rep := &Report{Redactions: map[string]int{}}
		out := p.RedactString(c.in, rep)
		if strings.Contains(out, c.mustLose) {
			t.Errorf("%q: %q survived: %q", c.rule, c.mustLose, out)
		}
		if rep.Redactions[c.rule] == 0 {
			t.Errorf("%q: expected rule %s to fire, got %v (out=%q)", c.in, c.rule, rep.Redactions, out)
		}
	}
}

func TestRedactionLeavesOrdinaryText(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	for _, s := range []string{
		"Lunch on 2026-11-17 at 12:30?",
		"See PR 4521 and issue 77",
		"Meeting in room 1204",
		"Join by phone: +1 650-555-0100 PIN: 123 456 789 0123#",
		"Order 1234567890123456 has shipped",
		"https://github.com/dacort/assistant-gateway/pull/3",
	} {
		rep := &Report{Redactions: map[string]int{}}
		if out := p.RedactString(s, rep); out != s {
			t.Errorf("unexpected redaction: %q -> %q", s, out)
		}
	}
}

func TestApplyDropsAndTruncates(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	type item struct {
		Subject string `json:"subject"`
		Snippet string `json:"snippet"`
	}
	in := struct {
		Items []item `json:"items"`
	}{Items: []item{
		{"Dinner Friday?", "are you free"},
		{"Reset your password", "click here"},
		{"Your verification code", "123456"},
		{"Receipt", "paid with 4111 1111 1111 1111"},
		{"Notes", "fine"},
	}}
	out, rep, err := p.Apply(in, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("want 2 items after truncation, got %d", len(items))
	}
	if rep.Dropped["password_reset"] != 1 || rep.Withheld["sign_in_code"] != 1 {
		t.Fatalf("drops: %v", rep.Dropped)
	}
	if rep.Redactions["card_number"] != 1 {
		t.Fatalf("redactions: %v", rep.Redactions)
	}
}

func TestApplyWithholdsRoot(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	out, rep, err := p.Apply(map[string]any{"subject": "Password reset request", "body": "secret link"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.RootDropped != "password_reset" || out["withheld"] != true {
		t.Fatalf("expected root withheld, got %v %v", out, rep)
	}
	if strings.Contains(stringify(out), "secret link") {
		t.Fatal("body leaked")
	}
}

func TestProfileResolution(t *testing.T) {
	f, err := Parse([]byte(`
profiles:
  default: { tools: { whoami: { allow: true } } }
  strict:  { tools: {} }
client_profiles:
  "Muse": strict
  "abc123": strict
`))
	if err != nil {
		t.Fatal(err)
	}
	if f.ProfileFor("x", "Muse", "").Name != "strict" || f.ProfileFor("abc123", "Duet", "").Name != "strict" {
		t.Fatal("client mapping not applied")
	}
	if f.ProfileFor("x", "Duet", "").Name != "default" {
		t.Fatal("fallback not applied")
	}
}

func TestLimitAndOwners(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	if got := p.Limit("search_mail", 500, 25); got != 25 {
		t.Fatalf("limit clamp: %d", got)
	}
	if got := p.Limit("search_mail", 0, 10); got != 10 {
		t.Fatalf("limit default: %d", got)
	}
	if !p.GitHubOwnerAllowed("someone/foo") {
		t.Fatal("the shipped policy has no owner limit, so any owner is allowed")
	}
	p.GitHubOwners = []string{"alice"}
	if !p.GitHubOwnerAllowed("alice/foo") || !p.GitHubOwnerAllowed("ALICE/foo") || p.GitHubOwnerAllowed("someone/foo") {
		t.Fatal("owner allowlist wrong")
	}
}

func TestBadPolicyRejected(t *testing.T) {
	for _, y := range []string{
		``,
		`profiles: { other: {} }`,
		`profiles: { default: { redact: [ { name: x, pattern: "(" } ] } }`,
		"profiles: { default: {} }\nclient_profiles: { a: missing }",
	} {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("expected error for %q", y)
		}
	}
}

func stringify(m map[string]any) string {
	var sb strings.Builder
	for k, v := range m {
		sb.WriteString(k)
		if s, ok := v.(string); ok {
			sb.WriteString(s)
		}
	}
	return sb.String()
}

func TestGoogleAccountAllowed(t *testing.T) {
	open := &Profile{}
	if !open.GoogleAccountAllowed("anyone@example.com") {
		t.Fatal("empty list should allow every account")
	}
	p := &Profile{GoogleAccounts: []string{"Me@Gmail.com"}}
	if !p.GoogleAccountAllowed("me@gmail.com") {
		t.Fatal("match should ignore case")
	}
	if p.GoogleAccountAllowed("work@example.com") {
		t.Fatal("unlisted account allowed")
	}
}

func TestUnknownCheckRejected(t *testing.T) {
	_, err := Parse([]byte("profiles:\n  default:\n    redact:\n      - {name: x, pattern: 'x', check: crc}\n"))
	if err == nil {
		t.Fatal("unknown check should fail to load")
	}
}

func TestApprovableDropLeavesStub(t *testing.T) {
	f, err := Parse([]byte(`
profiles:
  default:
    drop:
      - {name: code, approvable: true, fields: {subject: 'code'}}
      - {name: reset, fields: {subject: 'reset'}}
`))
	if err != nil {
		t.Fatal(err)
	}
	p := f.Profiles["default"]
	in := map[string]any{"items": []any{
		map[string]any{"account": "me@x", "thread_id": "t1", "from": "GitHub", "subject": "Your code", "snippet": "123456"},
		map[string]any{"thread_id": "t2", "subject": "Password reset"},
	}}
	out, rep, err := p.Apply(in, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := out["items"].([]any)
	if len(items) != 1 || rep.Withheld["code"] != 1 || rep.Dropped["reset"] != 1 {
		t.Fatalf("items %v report %+v", items, rep)
	}
	stub := items[0].(map[string]any)
	if stub["withheld"] != "code" || stub["thread_id"] != "t1" || stub["subject"] != nil || stub["snippet"] != nil {
		t.Fatalf("stub should identify the item without its content: %v", stub)
	}
	if lift := p.Lift("code"); !lift["code"] || lift["reset"] {
		t.Fatalf("lift: %v", lift)
	}
}

func TestUserProfiles(t *testing.T) {
	f, err := Parse([]byte(`
default_profile: default
profiles:
  default: {tools: {whoami: {allow: true}}}
  family: {tools: {search_mail: {allow: true}}}
client_profiles:
  Muse: default
user_profiles:
  Partner@Example.com: family
`))
	if err != nil {
		t.Fatal(err)
	}
	if f.ProfileFor("x", "Claude", "partner@example.com").Name != "family" {
		t.Fatal("user mapping should apply, ignoring case")
	}
	if f.ProfileFor("x", "Muse", "partner@example.com").Name != "family" {
		t.Fatal("a user mapping wins over a client name, which the client chooses itself")
	}
	if f.ProfileFor("x", "Claude", "").Name != "default" {
		t.Fatal("no user falls back to default")
	}
	if _, err := Parse([]byte("default_profile: d\nprofiles: {d: {}}\nuser_profiles: {a@b: nope}\n")); err == nil {
		t.Fatal("unknown profile in user_profiles should fail")
	}
}

func TestWindowMasksAcrossPageBoundaries(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	const text = "é my ssn is 123-45-6789 ok, card 4111 1111 1111 1111 end"
	total := len([]rune(text))
	for from := 0; from <= total; from++ {
		for to := from; to <= total; to++ {
			out, _, err := p.Apply(map[string]any{"text": Window{text, from, total - to}}, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := out["text"].(string)
			if rest := strings.NewReplacer("[redacted:us_ssn]", "", "[redacted:card_number]", "").Replace(got); strings.ContainsAny(rest, "0123456789") {
				t.Fatalf("page %d-%d leaks: %q", from, to, got)
			}
		}
	}
	// Pages that cut nothing join up to the masked whole.
	at := func(from, to int) string {
		out, _, _ := p.Apply(map[string]any{"text": Window{text, from, total - to}}, 0, nil)
		return out["text"].(string)
	}
	if got, want := at(0, 15)+at(15, total), at(0, total); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWindowStillMatchesDropRules(t *testing.T) {
	p := loadRepoPolicy(t).Profiles["default"]
	_, rep, err := p.Apply(map[string]any{"subject": Window{Text: "Reset your password"}}, 0, nil)
	if err != nil || rep.RootDropped != "password_reset" {
		t.Fatal(rep, err)
	}
}
