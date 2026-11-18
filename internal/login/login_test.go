package login

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type fakeMailer struct{ sent []string }

func (f *fakeMailer) Send(_ context.Context, to, subject, body string) error {
	f.sent = append(f.sent, to+"\n"+body)
	return nil
}

func newServer(t *testing.T, m Mailer, pw string) (*Server, *httptest.Server) {
	t.Helper()
	cfg := Config{PublicURL: "http://gw.test", OwnerEmail: "Me@Example.com", Mailer: m}
	if pw != "" {
		cfg.CheckPassword = func(p string) bool { return p == pw }
	}
	s, err := New(filepath.Join(t.TempDir(), "login.db"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mux := http.NewServeMux()
	member := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u := s.SessionUser(r)
			if u == nil {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r.WithContext(WithUser(r.Context(), u)))
		})
	}
	owner := func(h http.Handler) http.Handler {
		return member(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !UserFrom(r.Context()).IsOwner() {
				http.Error(w, "owner only", http.StatusForbidden)
				return
			}
			h.ServeHTTP(w, r)
		}))
	}
	s.Routes(mux, member, owner)
	mux.Handle("GET /account", member(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(UserFrom(r.Context()).Email)) })))
	mux.Handle("GET /admin", owner(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("admin")) })))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return s, ts
}

// do sends a request with the given cookies and returns the response
// without following redirects.
func do(t *testing.T, method, u string, form url.Values, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	var req *http.Request
	if form != nil {
		req, _ = http.NewRequest(method, u, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req, _ = http.NewRequest(method, u, nil)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func session(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	return nil
}

var linkRe = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)

// withOwner creates the owner directly, as setup would.
func withOwner(t *testing.T, s *Server, email string) *User {
	t.Helper()
	u, err := s.createUser(email, RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestEmailLink(t *testing.T) {
	m := &fakeMailer{}
	s, ts := newServer(t, m, "")
	withOwner(t, s, "Me@Example.com")

	// A stranger's address gets the same reply and no email.
	if r := do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"someone@else.com"}}); r.StatusCode != 200 || len(m.sent) != 0 {
		t.Fatalf("stranger: status %d, sent %d", r.StatusCode, len(m.sent))
	}
	r := do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}, "next": {"/admin/audit"}})
	if r.StatusCode != 200 || len(m.sent) != 1 || !strings.HasPrefix(m.sent[0], "Me@Example.com\n") {
		t.Fatalf("owner: status %d, sent %v", r.StatusCode, m.sent)
	}
	tok := linkRe.FindStringSubmatch(m.sent[0])[1]

	// Opening the link (a GET, as a mail scanner would) doesn't use it up.
	if r := do(t, "GET", ts.URL+"/login/email?token="+tok, nil); r.StatusCode != 200 || session(r) != nil {
		t.Fatalf("GET signed in or failed: %d", r.StatusCode)
	}
	r = do(t, "POST", ts.URL+"/login/email/confirm", url.Values{"token": {tok}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/admin/audit" || session(r) == nil {
		t.Fatalf("confirm: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if r := do(t, "GET", ts.URL+"/admin", nil, session(r)); r.StatusCode != 200 {
		t.Fatalf("session not accepted: %d", r.StatusCode)
	}
	if r := do(t, "POST", ts.URL+"/login/email/confirm", url.Values{"token": {tok}}); session(r) != nil || r.StatusCode != 400 {
		t.Fatal("link worked twice")
	}
}

func TestEmailRateLimit(t *testing.T) {
	m := &fakeMailer{}
	s, ts := newServer(t, m, "")
	withOwner(t, s, "me@example.com")
	for i := 0; i < 5; i++ {
		do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}})
	}
	if r := do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}}); r.StatusCode != http.StatusTooManyRequests || len(m.sent) != 5 {
		t.Fatalf("6th send: %d, sent %d", r.StatusCode, len(m.sent))
	}
}

func TestLogoutAndCrossOrigin(t *testing.T) {
	s, ts := newServer(t, nil, "pw")
	withOwner(t, s, "me@example.com")
	req, _ := http.NewRequest("GET", ts.URL+"/login/password?next=/admin", nil)
	req.SetBasicAuth("", "pw")
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sess := session(resp)
	if sess == nil || resp.Header.Get("Location") != "/admin" {
		t.Fatalf("password sign-in: %d %v", resp.StatusCode, sess)
	}

	// A logout posted from another site is refused.
	req, _ = http.NewRequest("POST", ts.URL+"/logout", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(sess)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin logout: %d", resp.StatusCode)
	}
	do(t, "POST", ts.URL+"/logout", url.Values{}, sess)
	if r := do(t, "GET", ts.URL+"/admin", nil, sess); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session still valid after logout: %d", r.StatusCode)
	}
}

func TestEmailDisabledWithoutMailer(t *testing.T) {
	s, ts := newServer(t, nil, "")
	if !s.Usable() {
		t.Fatal("before setup, the browser flow (/setup) is the way in")
	}
	withOwner(t, s, "me@example.com")
	if s.EmailEnabled() || s.Usable() {
		t.Fatal("an owner with no mailer and no passkeys should fall back to the password prompt")
	}
	if r := do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}}); r.StatusCode != 404 {
		t.Fatalf("status %d", r.StatusCode)
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"":                     "/account",
		"/admin/audit?client=": "/admin/audit?client=",
		"/authorize?a=1&b=2":   "/authorize?a=1&b=2",
		"//evil.com":           "/account",
		"/\\evil.com":          "/account",
		"https://evil.com/":    "/account",
		"javascript:alert(1)":  "/account",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetupWithPassword(t *testing.T) {
	s, ts := newServer(t, nil, "pw")
	var adopted string
	s.OnOwnerCreated = func(id string) { adopted = id }
	if r := do(t, "GET", ts.URL+"/login", nil); r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/setup" {
		t.Fatalf("login before setup: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}, "password": {"nope"}}); r.StatusCode != 400 || s.OwnerID() != "" {
		t.Fatalf("wrong password: %d", r.StatusCode)
	}
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"other@example.com"}, "password": {"pw"}}); r.StatusCode != 400 {
		t.Fatalf("address other than OWNER_EMAIL: %d", r.StatusCode)
	}
	r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}, "password": {"pw"}})
	if r.StatusCode != http.StatusSeeOther || session(r) == nil || s.OwnerID() == "" || adopted != s.OwnerID() {
		t.Fatalf("setup: %d, owner %q, adopted %q", r.StatusCode, s.OwnerID(), adopted)
	}
	if r := do(t, "GET", ts.URL+"/admin", nil, session(r)); r.StatusCode != 200 {
		t.Fatalf("owner can't reach admin: %d", r.StatusCode)
	}
	// Setup only happens once.
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}, "password": {"pw"}}); session(r) != nil {
		t.Fatal("second setup signed someone in")
	}
}

func TestSetupByEmail(t *testing.T) {
	m := &fakeMailer{}
	s, ts := newServer(t, m, "")
	do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}})
	if len(m.sent) != 1 || s.OwnerID() != "" {
		t.Fatalf("setup should email a link first: sent %d, owner %q", len(m.sent), s.OwnerID())
	}
	tok := linkRe.FindStringSubmatch(m.sent[0])[1]
	r := do(t, "POST", ts.URL+"/login/email/confirm", url.Values{"token": {tok}})
	if session(r) == nil || s.OwnerID() == "" {
		t.Fatalf("confirming the setup link: %d", r.StatusCode)
	}
}

func TestOpenSetupFirstComeIsOwner(t *testing.T) {
	cfg := Config{PublicURL: "http://gw.test"}
	s, err := New(filepath.Join(t.TempDir(), "login.db"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mux := http.NewServeMux()
	pass := func(h http.Handler) http.Handler { return h }
	s.Routes(mux, pass, pass)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"first@example.com"}}); session(r) == nil {
		t.Fatalf("open setup: %d", r.StatusCode)
	}
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"second@example.com"}}); session(r) != nil {
		t.Fatal("second person also became owner")
	}
	if o, _ := s.Owner(); o == nil || o.Email != "first@example.com" {
		t.Fatalf("owner = %+v", o)
	}
}

func TestInviteMemberAndRemove(t *testing.T) {
	m := &fakeMailer{}
	s, ts := newServer(t, m, "pw")
	owner := withOwner(t, s, "me@example.com")
	var removed string
	s.OnRemoveUser = func(id string) { removed = id }
	do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}})
	tok := linkRe.FindStringSubmatch(m.sent[0])[1]
	ownerSess := session(do(t, "POST", ts.URL+"/login/email/confirm", url.Values{"token": {tok}}))

	if r := do(t, "POST", ts.URL+"/account/household/invite", url.Values{"email": {"spouse@example.com"}}, ownerSess); r.StatusCode != 200 || len(m.sent) != 2 {
		t.Fatalf("invite: %d, sent %d", r.StatusCode, len(m.sent))
	}
	inv := regexp.MustCompile(`/invite\?token=([A-Za-z0-9_-]+)`).FindStringSubmatch(m.sent[1])[1]
	if r := do(t, "POST", ts.URL+"/invite", url.Values{"token": {inv}}, ownerSess); r.StatusCode == 400 {
		t.Fatal("unexpected 400 before accepting")
	} else if session(r) == nil {
		t.Fatalf("accepting invite: %d", r.StatusCode)
	} else {
		memberSess := session(r)
		if r := do(t, "GET", ts.URL+"/account", nil, memberSess); r.StatusCode != 200 {
			t.Fatalf("member account: %d", r.StatusCode)
		}
		for _, p := range []string{"/admin", "/account/household"} {
			if r := do(t, "GET", ts.URL+p, nil, memberSess); r.StatusCode != http.StatusForbidden {
				t.Fatalf("member reached %s: %d", p, r.StatusCode)
			}
		}
		if r := do(t, "POST", ts.URL+"/account/household/invite", url.Values{"email": {"x@example.com"}}, memberSess); r.StatusCode != http.StatusForbidden {
			t.Fatalf("member invited someone: %d", r.StatusCode)
		}
		// Members sign in by email like the owner.
		do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"spouse@example.com"}})
		if len(m.sent) != 3 || !strings.HasPrefix(m.sent[2], "spouse@example.com\n") {
			t.Fatalf("member email sign-in: %v", m.sent)
		}
		staleLink := linkRe.FindStringSubmatch(m.sent[2])[1]

		member, _ := s.userByEmail("spouse@example.com")
		if r := do(t, "POST", ts.URL+"/account/household/remove", url.Values{"id": {owner.ID}}, ownerSess); r.StatusCode != 400 {
			t.Fatalf("removing the owner: %d", r.StatusCode)
		}
		if r := do(t, "POST", ts.URL+"/account/household/remove", url.Values{"id": {member.ID}}, ownerSess); r.StatusCode != http.StatusSeeOther || removed != member.ID {
			t.Fatalf("remove member: %d, hook %q", r.StatusCode, removed)
		}
		if r := do(t, "GET", ts.URL+"/account", nil, memberSess); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("removed member's session still works: %d", r.StatusCode)
		}
		if r := do(t, "POST", ts.URL+"/login/email/confirm", url.Values{"token": {staleLink}}); session(r) != nil {
			t.Fatal("removed member signed in with an old link")
		}
	}
	// The invite works once.
	if r := do(t, "POST", ts.URL+"/invite", url.Values{"token": {inv}}); session(r) != nil {
		t.Fatal("invite worked twice")
	}
}

func TestSetupNeedsCodeWhenOpen(t *testing.T) {
	s, ts := newServer(t, nil, "")
	s.cfg.SetupCode = "abcd-efgh-ijkl-mnop"
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}}); r.StatusCode != 400 || s.OwnerID() != "" {
		t.Fatalf("setup without the code: %d, owner %q", r.StatusCode, s.OwnerID())
	}
	if r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}, "setup_code": {"wrong"}}); r.StatusCode != 400 || s.OwnerID() != "" {
		t.Fatalf("setup with a wrong code: %d, owner %q", r.StatusCode, s.OwnerID())
	}
	r := do(t, "POST", ts.URL+"/setup", url.Values{"email": {"me@example.com"}, "setup_code": {" ABCD-efgh-ijkl-mnop "}})
	if r.StatusCode != http.StatusSeeOther || session(r) == nil || s.OwnerID() == "" {
		t.Fatalf("setup with the code: %d, owner %q", r.StatusCode, s.OwnerID())
	}
}
