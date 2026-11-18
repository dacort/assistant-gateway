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
	protect := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.Authenticated(r) {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	s.Routes(mux, protect)
	mux.Handle("GET /admin", protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("admin")) })))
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

func TestEmailLink(t *testing.T) {
	m := &fakeMailer{}
	_, ts := newServer(t, m, "")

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
	_, ts := newServer(t, m, "")
	for i := 0; i < 5; i++ {
		do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}})
	}
	if r := do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}}); r.StatusCode != http.StatusTooManyRequests || len(m.sent) != 5 {
		t.Fatalf("6th send: %d, sent %d", r.StatusCode, len(m.sent))
	}
}

func TestLogoutAndCrossOrigin(t *testing.T) {
	_, ts := newServer(t, nil, "pw")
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
	if s.EmailEnabled() || s.Usable() {
		t.Fatal("no mailer and no passkeys should not be usable")
	}
	if r := do(t, "POST", ts.URL+"/login/email", url.Values{"email": {"me@example.com"}}); r.StatusCode != 404 {
		t.Fatalf("status %d", r.StatusCode)
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"":                     "/admin",
		"/admin/audit?client=": "/admin/audit?client=",
		"/authorize?a=1&b=2":   "/authorize?a=1&b=2",
		"//evil.com":           "/admin",
		"/\\evil.com":          "/admin",
		"https://evil.com/":    "/admin",
		"javascript:alert(1)":  "/admin",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}
