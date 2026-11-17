// Package policy decides what each MCP client may call and scrubs results
// before they leave the gateway.
package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type File struct {
	DefaultProfile string              `yaml:"default_profile"`
	Profiles       map[string]*Profile `yaml:"profiles"`
	// ClientProfiles maps an OAuth client ID or client name to a profile name.
	ClientProfiles map[string]string `yaml:"client_profiles"`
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
	re    *regexp.Regexp
}

// DropRule removes a whole object (a mail thread, an event) when any listed
// field matches. Dropping beats redacting for things like password resets,
// where the surrounding text is itself sensitive.
type DropRule struct {
	Name   string            `yaml:"name"`
	Fields map[string]string `yaml:"fields"`
	res    map[string]*regexp.Regexp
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
	return &f, nil
}

// ProfileFor resolves by client ID first, then client name.
func (f *File) ProfileFor(clientID, clientName string) *Profile {
	if p, ok := f.ClientProfiles[clientID]; ok {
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
	// RootDropped means the whole result matched a drop rule and was withheld.
	RootDropped string `json:"root_dropped,omitempty"`
}

func (r *Report) Empty() bool {
	return len(r.Redactions) == 0 && len(r.Dropped) == 0 && r.RootDropped == ""
}

// Apply round-trips v through JSON so rules see exactly what the client
// would, then drops and redacts. maxItems truncates any top-level "items".
func (p *Profile) Apply(v any, maxItems int) (map[string]any, *Report, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	var root any
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, nil, err
	}
	rep := &Report{Redactions: map[string]int{}, Dropped: map[string]int{}}

	obj, ok := root.(map[string]any)
	if !ok {
		obj = map[string]any{"result": root}
	}
	if rule := p.matchDrop(obj); rule != "" {
		rep.RootDropped = rule
		return map[string]any{"withheld": true, "reason": "blocked by gateway policy: " + rule}, rep, nil
	}
	cleaned := p.walk(obj, rep).(map[string]any)
	if items, ok := cleaned["items"].([]any); ok && maxItems > 0 && len(items) > maxItems {
		cleaned["items"] = items[:maxItems]
	}
	return cleaned, rep, nil
}

func (p *Profile) walk(v any, rep *Report) any {
	switch t := v.(type) {
	case string:
		return p.RedactString(t, rep)
	case []any:
		out := make([]any, 0, len(t))
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				if rule := p.matchDrop(m); rule != "" {
					rep.Dropped[rule]++
					continue
				}
			}
			out = append(out, p.walk(e, rep))
		}
		return out
	case map[string]any:
		for k, e := range t {
			t[k] = p.walk(e, rep)
		}
		return t
	default:
		return v
	}
}

func (p *Profile) matchDrop(m map[string]any) string {
	for _, d := range p.Drop {
		for field, re := range d.res {
			if s, ok := m[field].(string); ok && re.MatchString(s) {
				return d.Name
			}
		}
	}
	return ""
}

func (p *Profile) RedactString(s string, rep *Report) string {
	for _, r := range p.Redact {
		n := 0
		s = r.re.ReplaceAllStringFunc(s, func(m string) string {
			if r.Check != "" && !checks[r.Check](m) {
				return m
			}
			n++
			return r.Replacement
		})
		if n > 0 && rep != nil {
			rep.Redactions[r.Name] += n
		}
	}
	return s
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
