package google

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAuthURLAsksOnlyForChosenServices(t *testing.T) {
	g := newAccounts(t)
	scopes := func(u string) []string {
		p, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		if p.Query().Get("include_granted_scopes") != "true" {
			t.Errorf("no include_granted_scopes: %s", u)
		}
		return strings.Fields(p.Query().Get("scope"))
	}
	got := scopes(g.AuthURL("s", "", []Service{Calendar}))
	want := []string{"openid", "email", "profile", scopePrefix + "calendar.events.readonly"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calendar only: %v", got)
	}
	got = scopes(g.AuthURL("s", "", []Service{Calendar, Gmail}))
	if !slices.Contains(got, scopePrefix+"gmail.readonly") || len(got) != 5 {
		t.Fatalf("both: %v", got)
	}
	for _, s := range got {
		if !strings.Contains(s, "readonly") && !slices.Contains(identityScopes, s) {
			t.Fatalf("asked for a write scope: %s", s)
		}
	}
}

func TestGranted(t *testing.T) {
	cases := map[string][]Service{
		"":                                nil,
		"openid email":                    nil,
		scopePrefix + "gmail.readonly":    {Gmail},
		scopePrefix + "calendar.readonly": {Calendar}, // grants from before the narrower scope
		"https://mail.google.com/ openid": {Gmail},
		scopePrefix + "calendar.events.readonly " + scopePrefix + "gmail.readonly": {Gmail, Calendar},
	}
	for scopes, want := range cases {
		if got := Granted(scopes); !reflect.DeepEqual(got, want) {
			t.Errorf("Granted(%q) = %v, want %v", scopes, got, want)
		}
	}
}

func TestParseServices(t *testing.T) {
	got, err := ParseServices("calendar, GMAIL,calendar")
	if err != nil || !reflect.DeepEqual(got, []Service{Gmail, Calendar}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := ParseServices("drive"); err == nil {
		t.Fatal("unknown service accepted")
	}
	if got := Requested(""); !reflect.DeepEqual(got, []Service{Gmail, Calendar}) {
		t.Fatalf("legacy requested: %v", got)
	}
}

func TestMissingServiceFailsWithoutCallingGoogle(t *testing.T) {
	a := &Account{Email: "me@gmail.com", granted: []Service{Gmail}, scopeURL: "https://gw/account"}
	_, _, err := a.ListEvents(context.Background(), time.Now(), time.Now(), 1, "")
	var se *ScopeError
	if !errors.As(err, &se) || !errors.Is(err, ErrNotGranted) || se.Service != Calendar {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "Add Calendar") || !strings.Contains(err.Error(), "https://gw/account") {
		t.Fatalf("message: %s", err)
	}
}
