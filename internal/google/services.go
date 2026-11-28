package google

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Service is one Google product the gateway can reach for an account. Users
// choose services when they connect an account, and Google lets them untick
// any of them on its consent screen, so each account can have a different
// set. Tools for a service only use the accounts that granted it.
type Service string

const (
	Gmail    Service = "gmail"
	Calendar Service = "calendar"
)

// Services lists every service, in display order.
var Services = []Service{Gmail, Calendar}

const scopePrefix = "https://www.googleapis.com/auth/"

// identityScopes give the account's address and display name.
var identityScopes = []string{"openid", "email", "profile"}

// readScopes is what the gateway asks for when a user picks read access.
// Calendar uses the events-only scope: the tools read events on the primary
// calendar and nothing else.
var readScopes = map[Service][]string{
	Gmail:    {scopePrefix + "gmail.readonly"},
	Calendar: {scopePrefix + "calendar.events.readonly"},
}

// readGrants are the scopes that let the gateway read a service. Broader
// scopes count too: older grants have calendar.readonly, and a grant made
// for another app on the same client may carry write scopes.
var readGrants = map[Service][]string{
	Gmail: {scopePrefix + "gmail.readonly", scopePrefix + "gmail.modify", "https://mail.google.com/"},
	Calendar: {scopePrefix + "calendar.events.readonly", scopePrefix + "calendar.readonly",
		scopePrefix + "calendar.events", scopePrefix + "calendar"},
}

func (s Service) Label() string {
	switch s {
	case Gmail:
		return "Gmail"
	case Calendar:
		return "Calendar"
	}
	return string(s)
}

// ParseServices reads a comma or space separated list of service names.
// Unknown names are an error; duplicates are dropped; the result is in
// display order.
func ParseServices(s string) ([]Service, error) {
	var out []Service
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		svc := Service(strings.ToLower(f))
		if _, ok := readScopes[svc]; !ok {
			return nil, fmt.Errorf("unknown Google service %q", f)
		}
		if !slices.Contains(out, svc) {
			out = append(out, svc)
		}
	}
	return sortServices(out), nil
}

func sortServices(in []Service) []Service {
	var out []Service
	for _, s := range Services {
		if slices.Contains(in, s) {
			out = append(out, s)
		}
	}
	return out
}

// JoinServices is the stored and URL form of a service list.
func JoinServices(svcs []Service) string {
	s := make([]string, len(svcs))
	for i, v := range svcs {
		s[i] = string(v)
	}
	return strings.Join(s, ",")
}

// ScopesFor returns the scopes to request for services, identity first.
func ScopesFor(svcs []Service) []string {
	out := slices.Clone(identityScopes)
	for _, s := range sortServices(svcs) {
		out = append(out, readScopes[s]...)
	}
	return out
}

// Granted returns the services a granted scope string (space separated, as
// Google returns it) covers.
func Granted(scopes string) []Service {
	have := strings.Fields(scopes)
	var out []Service
	for _, s := range Services {
		for _, g := range readGrants[s] {
			if slices.Contains(have, g) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// Requested reads a stored requested-services value. Connections made
// before users could choose asked for every service then available.
func Requested(stored string) []Service {
	if strings.TrimSpace(stored) == "" {
		return []Service{Gmail, Calendar}
	}
	svcs, _ := ParseServices(stored)
	return svcs
}

// Missing returns the services in want that granted lacks.
func Missing(want, granted []Service) []Service {
	var out []Service
	for _, s := range want {
		if !slices.Contains(granted, s) {
			out = append(out, s)
		}
	}
	return out
}

// ErrNotGranted matches a ScopeError with errors.Is.
var ErrNotGranted = errors.New("google service not granted")

// ScopeError means an account hasn't given the gateway access to a service:
// the user didn't choose it, or unticked it on Google's consent screen. The
// message is written for an assistant to pass on.
type ScopeError struct {
	Email   string
	Service Service
	URL     string // where the user adds it
}

func (e *ScopeError) Error() string {
	where := "the gateway's account page"
	if e.URL != "" {
		where = e.URL
	}
	l := e.Service.Label()
	return fmt.Sprintf("Google account %s hasn't given the gateway %s access. "+
		"This won't fix itself on retry. If the user wants it, ask them to open %s and choose Add %s next to %s.", e.Email, l, where, l, e.Email)
}

func (e *ScopeError) Is(target error) bool { return target == ErrNotGranted }
