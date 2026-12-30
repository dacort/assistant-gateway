package login

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"
)

func TestFullCeremonyMapEvictsOldest(t *testing.T) {
	s, _ := newServer(t, nil, "pw")
	hold := func() *http.Request {
		w := httptest.NewRecorder()
		s.holdCeremony(w, &webauthn.SessionData{})
		r := httptest.NewRequest("POST", "/login/passkey/finish", nil)
		r.AddCookie(w.Result().Cookies()[0])
		return r
	}
	first := hold()
	for range maxCeremonies - 1 {
		hold()
	}
	latest := hold()
	if n := len(s.ceremonies); n != maxCeremonies {
		t.Fatalf("holding %d challenges, want %d", n, maxCeremonies)
	}
	if _, err := s.takeCeremony(latest); err != nil {
		t.Fatalf("sign-in started while full: %v", err)
	}
	if _, err := s.takeCeremony(first); err == nil {
		t.Fatal("the oldest challenge should have been evicted")
	}
}
