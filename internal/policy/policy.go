// Package policy decides what each MCP client may call and scrubs results
// before they leave the gateway.
package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type File struct {
	DefaultProfile string              `yaml:"default_profile"`
	Profiles       map[string]*Profile `yaml:"profiles"`
	// ClientProfiles maps an OAuth client ID or client name to a profile name.
	ClientProfiles map[string]string `yaml:"client_profiles"`
	// UserProfiles maps a gateway user's email address to a profile name.
	UserProfiles map[string]string `yaml:"user_profiles"`
}

type Profile struct {
	Name  string              `yaml:"-"`
	Tools map[string]ToolRule `yaml:"tools"`
	// GitHubOwners limits GitHub tools to repos under these owners. Empty means no limit.
	GitHubOwners []string `yaml:"github_owners"`
	// GoogleAccounts limits Gmail and Calendar tools to these connected
	// accounts (email addresses). Empty means every connected account.
	GoogleAccounts []string `yaml:"google_accounts"`
	// MaxResponseBytes caps every tool result unless the tool sets max_bytes.
	MaxResponseBytes int          `yaml:"max_response_bytes"`
	Redact           []RedactRule `yaml:"redact"`
	Drop             []DropRule   `yaml:"drop"`
}

type ToolRule struct {
	Allow           bool `yaml:"allow"`
	MaxResults      int  `yaml:"max_results"`
	MaxLookbackDays int  `yaml:"max_lookback_days"`
	MaxBytes        int  `yaml:"max_bytes"`
}

type RedactRule struct {
	Name        string `yaml:"name"`
	Pattern     string `yaml:"pattern"`
	Replacement string `yaml:"replacement"`
	// Check, if set, must also pass for a match to be masked. "luhn" keeps
	// meeting IDs and order numbers that merely look like card numbers.
	Check string `yaml:"check"`
	// Approvable lets an owner approval lift this rule for one released item.
	Approvable bool `yaml:"approvable"`
	re         *regexp.Regexp
}

// DropRule removes a whole object (a mail thread, an event) when any listed
// field matches. Dropping beats redacting for things like password resets,
// where the surrounding text is itself sensitive.
type DropRule struct {
	Name   string            `yaml:"name"`
	Fields map[string]string `yaml:"fields"`
	// Approvable items are replaced by a stub naming the rule instead of
	// vanishing, and the owner can release one on request.
	Approvable bool `yaml:"approvable"`
	res        map[string]*regexp.Regexp
}

func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

func Parse(b []byte) (*File, error) {
	var f File
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	if len(f.Profiles) == 0 {
		return nil, fmt.Errorf("policy: no profiles defined")
	}
	if f.DefaultProfile == "" {
		f.DefaultProfile = "default"
	}
	if f.Profiles[f.DefaultProfile] == nil {
		return nil, fmt.Errorf("policy: default profile %q not defined", f.DefaultProfile)
	}
	for name, p := range f.Profiles {
		p.Name = name
		for i := range p.Redact {
			r := &p.Redact[i]
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				return nil, fmt.Errorf("policy: profile %s redact %s: %w", name, r.Name, err)
			}
			r.re = re
			if r.Check != "" && checks[r.Check] == nil {
				return nil, fmt.Errorf("policy: profile %s redact %s: unknown check %q", name, r.Name, r.Check)
			}
			if r.Replacement == "" {
				r.Replacement = "[redacted:" + r.Name + "]"
			}
		}
		for i := range p.Drop {
			d := &p.Drop[i]
			d.res = map[string]*regexp.Regexp{}
			for field, pat := range d.Fields {
				re, err := regexp.Compile(pat)
				if err != nil {
					return nil, fmt.Errorf("policy: profile %s drop %s: %w", name, d.Name, err)
				}
				d.res[field] = re
			}
		}
	}
	for client, prof := range f.ClientProfiles {
		if f.Profiles[prof] == nil {
			return nil, fmt.Errorf("policy: client %q mapped to unknown profile %q", client, prof)
		}
	}
	users := map[string]string{}
	for user, prof := range f.UserProfiles {
		if f.Profiles[prof] == nil {
			return nil, fmt.Errorf("policy: user %q mapped to unknown profile %q", user, prof)
		}
		users[strings.ToLower(strings.TrimSpace(user))] = prof
	}
	f.UserProfiles = users
	return &f, nil
}

// ProfileFor resolves by client ID, then the user's email address, then
// client name, then falls back to the default profile. The client name comes
// last because the client picks it at registration: a user mapped to a
// narrower profile must not escape it by naming their assistant after a
// client mapped to a wider one.
func (f *File) ProfileFor(clientID, clientName, userEmail string) *Profile {
	if p, ok := f.ClientProfiles[clientID]; ok {
		return f.Profiles[p]
	}
	if p, ok := f.UserProfiles[strings.ToLower(userEmail)]; ok && userEmail != "" {
		return f.Profiles[p]
	}
	if p, ok := f.ClientProfiles[clientName]; ok {
		return f.Profiles[p]
	}
	return f.Profiles[f.DefaultProfile]
}

// Rule returns the tool's rule; tools missing from the profile are denied.
func (p *Profile) Rule(tool string) ToolRule {
	return p.Tools[tool]
}

// Limit clamps a requested result count to the profile's max for the tool.
func (p *Profile) Limit(tool string, requested, fallback int) int {
	if requested <= 0 {
		requested = fallback
	}
	if max := p.Rule(tool).MaxResults; max > 0 && requested > max {
		return max
	}
	return requested
}

func (p *Profile) GitHubOwnerAllowed(repo string) bool {
	if len(p.GitHubOwners) == 0 {
		return true
	}
	owner, _, _ := strings.Cut(repo, "/")
	for _, o := range p.GitHubOwners {
		if strings.EqualFold(o, owner) {
			return true
		}
	}
	return false
}

func (p *Profile) GoogleAccountAllowed(email string) bool {
	if len(p.GoogleAccounts) == 0 {
		return true
	}
	for _, a := range p.GoogleAccounts {
		if strings.EqualFold(strings.TrimSpace(a), email) {
			return true
		}
	}
	return false
}

type Report struct {
	Redactions map[string]int `json:"redactions,omitempty"`
	Dropped    map[string]int `json:"dropped,omitempty"`
	// Withheld counts approvable list items replaced by a stub.
	Withheld map[string]int `json:"withheld,omitempty"`
	// RootDropped means the whole result matched a drop rule and was withheld.
	RootDropped string `json:"root_dropped,omitempty"`
	// RootApprovable says the owner may release RootDropped.
	RootApprovable bool `json:"-"`
	// Root holds identifying fields of a withheld result, for the approval
	// page. It never goes to the client.
	Root map[string]string `json:"-"`
}

func (r *Report) Empty() bool {
	return len(r.Redactions) == 0 && len(r.Dropped) == 0 && len(r.Withheld) == 0 && r.RootDropped == ""
}

// stubFields survive in the stub that replaces an approvable item, so the
// assistant can tell the user what exists and ask for it by ID.
var stubFields = []string{"account", "thread_id", "id", "from", "date", "start", "end"}

// rootFields describe a withheld result to the owner on the approval page.
var rootFields = []string{"account", "thread_id", "id", "subject", "summary", "from", "organizer", "date", "start"}

// Apply round-trips v through JSON so rules see exactly what the client
// would, then drops and redacts. maxItems truncates any top-level "items".
// Rules named in lift are skipped; that is how an owner approval releases
// one withheld item.
func (p *Profile) Apply(v any, maxItems int, lift map[string]bool) (map[string]any, *Report, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	var root any
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, nil, err
	}
	w := &walker{p: p, lift: lift, rep: &Report{Redactions: map[string]int{}, Dropped: map[string]int{}, Withheld: map[string]int{}}}

	obj, ok := root.(map[string]any)
	if !ok {
		obj = map[string]any{"result": root}
	}
	if d := w.matchDrop(obj); d != nil {
		w.rep.RootDropped, w.rep.RootApprovable = d.Name, d.Approvable
		w.rep.Root = pick(obj, rootFields)
		return map[string]any{"withheld": true, "reason": "blocked by gateway policy: " + d.Name}, w.rep, nil
	}
	cleaned := w.walk(obj).(map[string]any)
	if items, ok := cleaned["items"].([]any); ok && maxItems > 0 && len(items) > maxItems {
		cleaned["items"] = items[:maxItems]
	}
	return cleaned, w.rep, nil
}

// Lift lists the rules an approval of a result withheld by drop rule name
// releases: that rule plus every approvable redaction, since a sign-in code
// email is useless with the code still masked. Rules not marked approvable
// (magic links, card numbers) stay in force.
func (p *Profile) Lift(name string) map[string]bool {
	lift := map[string]bool{name: true}
	for _, r := range p.Redact {
		if r.Approvable {
			lift[r.Name] = true
		}
	}
	return lift
}

func pick(m map[string]any, fields []string) map[string]string {
	out := map[string]string{}
	for _, f := range fields {
		if s, ok := m[f].(string); ok && s != "" {
			out[f] = s
		}
	}
	return out
}

// Window is one page of a longer text, sent with some of the text around it
// so a rule still matches what a page boundary cuts in two. Apply masks the
// whole of Text, then keeps only the page. Without this a caller could pick
// an offset that starts halfway through a masked number.
type Window struct {
	Text   string `json:"_window"`
	Before int    `json:"before"` // runes of Text ahead of the page
	After  int    `json:"after"`  // runes of Text behind the page
}

// window reads a Window back from its JSON form, as text and the page's
// byte offsets in it.
func window(v any) (text string, from, to int, ok bool) {
	m, _ := v.(map[string]any)
	if text, ok = m["_window"].(string); !ok {
		return "", 0, 0, false
	}
	before, _ := m["before"].(float64)
	after, _ := m["after"].(float64)
	to = len(text)
	for ; before > 0 && from < to; before-- {
		_, n := utf8.DecodeRuneInString(text[from:])
		from += n
	}
	for ; after > 0 && to > from; after-- {
		_, n := utf8.DecodeLastRuneInString(text[:to])
		to -= n
	}
	return text, from, to, true
}

type walker struct {
	p    *Profile
	lift map[string]bool
	rep  *Report
}

func (w *walker) walk(v any) any {
	switch t := v.(type) {
	case string:
		return w.redact(t)
	case []any:
		out := make([]any, 0, len(t))
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				if d := w.matchDrop(m); d != nil {
					if !d.Approvable {
						w.rep.Dropped[d.Name]++
						continue
					}
					w.rep.Withheld[d.Name]++
					stub := map[string]any{"withheld": d.Name}
					for k, s := range pick(m, stubFields) {
						stub[k] = w.redact(s)
					}
					out = append(out, stub)
					continue
				}
			}
			out = append(out, w.walk(e))
		}
		return out
	case map[string]any:
		if s, from, to, ok := window(t); ok {
			return w.mask(s, from, to)
		}
		for k, e := range t {
			t[k] = w.walk(e)
		}
		return t
	default:
		return v
	}
}

func (w *walker) matchDrop(m map[string]any) *DropRule {
	for i := range w.p.Drop {
		d := &w.p.Drop[i]
		if w.lift[d.Name] {
			continue
		}
		for field, re := range d.res {
			s, ok := m[field].(string)
			if !ok {
				s, _, _, ok = window(m[field])
			}
			if ok && re.MatchString(s) {
				return d
			}
		}
	}
	return nil
}

func (w *walker) redact(s string) string { return w.mask(s, 0, len(s)) }

// mask applies the redact rules to all of s and returns what then stands
// between the byte offsets from and to. A match across from is kept as its
// replacement; one across to is left for the next page.
func (w *walker) mask(s string, from, to int) string {
	for _, r := range w.p.Redact {
		if w.lift[r.Name] {
			continue
		}
		var b strings.Builder
		n, last, newFrom, newTo := 0, 0, from, to
		for _, m := range r.re.FindAllStringIndex(s, -1) {
			start, end := m[0], m[1]
			if r.Check != "" && !checks[r.Check](s[start:end]) {
				continue
			}
			b.WriteString(s[last:start])
			at := b.Len()
			b.WriteString(r.Replacement)
			last = end
			grown := len(r.Replacement) - (end - start)
			if end <= from {
				newFrom += grown
			} else if start < from {
				newFrom = at
			}
			if end <= to {
				newTo += grown
			} else if start < to {
				newTo = at
			}
			if end > from && start < to {
				n++
			}
		}
		if last > 0 {
			b.WriteString(s[last:])
			s, from, to = b.String(), newFrom, max(newFrom, newTo)
		}
		if n > 0 {
			w.rep.Redactions[r.Name] += n
		}
	}
	return s[from:to]
}

// RedactString applies every redact rule to s.
func (p *Profile) RedactString(s string, rep *Report) string {
	w := &walker{p: p, rep: &Report{Redactions: map[string]int{}}}
	out := w.redact(s)
	if rep != nil {
		for k, n := range w.rep.Redactions {
			rep.Redactions[k] += n
		}
	}
	return out
}

var checks = map[string]func(string) bool{"luhn": luhn}

// luhn reports whether the digits in s pass the checksum every real card
// number carries; separators are ignored.
func luhn(s string) bool {
	sum, n := 0, 0
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			continue
		}
		d := int(c - '0')
		if n%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		n++
	}
	return n > 0 && sum%10 == 0
}
