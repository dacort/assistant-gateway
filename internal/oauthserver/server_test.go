package oauthserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s, err := New(filepath.Join(t.TempDir(), "gw.db"), "https://gw.example", "hunter2")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(func() { ts.Close(); s.Close() })
	return s, ts
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func TestFullFlow(t *testing.T) {
	s, ts := newTestServer(t)
	redirect := "https://claude.ai/api/mcp/auth_callback"

	resp, err := http.Post(ts.URL+"/register", "application/json",
		strings.NewReader(`{"client_name":"Claude","redirect_uris":["`+redirect+`"]}`))
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("register: %v %v", err, resp.Status)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.NewDecoder(resp.Body).Decode(&reg)

	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {redirect},
		"state": {"xyz"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	resp, _ = http.Get(ts.URL + "/authorize?" + q.Encode())
	if resp.StatusCode != 200 {
		t.Fatalf("consent page: %v", resp.Status)
	}

	form := url.Values{"client_id": {reg.ClientID}, "redirect_uri": {redirect}, "state": {"xyz"},
		"code_challenge": {challenge}, "decision": {"allow"}, "password": {"wrong"}}
	resp, _ = noRedirect.PostForm(ts.URL+"/authorize", form)
	if resp.StatusCode != 401 {
		t.Fatalf("wrong password should fail, got %v", resp.Status)
	}
	form.Set("password", "hunter2")
	resp, _ = noRedirect.PostForm(ts.URL+"/authorize", form)
	if resp.StatusCode != 302 {
		t.Fatalf("authorize: %v", resp.Status)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "xyz" {
		t.Fatalf("bad redirect %s", loc)
	}

	tok := func(v url.Values) (int, map[string]any) {
		resp, _ := http.PostForm(ts.URL+"/token", v)
		var m map[string]any
		json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	badPKCE := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID},
		"redirect_uri": {redirect}, "code_verifier": {strings.Repeat("x", 50)}}
	if st, _ := tok(badPKCE); st != 400 {
		t.Fatalf("bad PKCE should fail, got %d", st)
	}
	// The failed attempt burned the code; get a fresh one.
	resp, _ = noRedirect.PostForm(ts.URL+"/authorize", form)
	loc, _ = url.Parse(resp.Header.Get("Location"))
	code = loc.Query().Get("code")

	good := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID},
		"redirect_uri": {redirect}, "code_verifier": {verifier}}
	st, m := tok(good)
	if st != 200 {
		t.Fatalf("token: %d %v", st, m)
	}
	if st, _ := tok(good); st != 400 {
		t.Fatal("code replay should fail")
	}

	info, err := s.VerifyToken(context.Background(), m["access_token"].(string), nil)
	if err != nil || info.Extra["client_id"] != reg.ClientID || info.Extra["client_name"] != "Claude" {
		t.Fatalf("verify: %v %+v", err, info)
	}

	st, m2 := tok(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m["refresh_token"].(string)}, "client_id": {reg.ClientID}})
	if st != 200 {
		t.Fatalf("refresh: %d %v", st, m2)
	}
	if st, _ := tok(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m["refresh_token"].(string)}, "client_id": {reg.ClientID}}); st != 400 {
		t.Fatal("refresh token should rotate")
	}

	if err := s.RevokeClient(reg.ClientID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyToken(context.Background(), m2["access_token"].(string), nil); err == nil {
		t.Fatal("revoked client token should fail")
	}
}

func TestRegisterRejectsBadRedirects(t *testing.T) {
	_, ts := newTestServer(t)
	for _, u := range []string{"http://evil.example/cb", "javascript:alert(1)", "https://x/cb#frag"} {
		resp, _ := http.Post(ts.URL+"/register", "application/json", strings.NewReader(`{"redirect_uris":["`+u+`"]}`))
		if resp.StatusCode != 400 {
			t.Errorf("%s accepted", u)
		}
	}
	resp, _ := http.Post(ts.URL+"/register", "application/json", strings.NewReader(`{"redirect_uris":["http://localhost:6274/cb"]}`))
	if resp.StatusCode != 201 {
		t.Error("loopback redirect should be accepted")
	}
}

func TestAuthorizeRejectsUnregisteredRedirect(t *testing.T) {
	_, ts := newTestServer(t)
	resp, _ := http.Post(ts.URL+"/register", "application/json", strings.NewReader(`{"redirect_uris":["https://a.example/cb"]}`))
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.NewDecoder(resp.Body).Decode(&reg)
	q := url.Values{"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {"https://evil.example/cb"},
		"code_challenge": {"abc"}, "code_challenge_method": {"S256"}}
	resp, _ = noRedirect.Get(ts.URL + "/authorize?" + q.Encode())
	if resp.StatusCode != 400 {
		t.Fatalf("expected on-page 400, got %v", resp.Status)
	}
}

// fakeLogin signs in whoever the X-Test-User header names. The owner is "owner".
type fakeLogin struct{ usable bool }

func (f fakeLogin) SessionUserID(r *http.Request) (string, bool) {
	u := r.Header.Get("X-Test-User")
	return u, u != ""
}
func (f fakeLogin) LoginURL(next string) string { return "/login?next=" + url.QueryEscape(next) }
func (f fakeLogin) Usable() bool                { return f.usable }
func (f fakeLogin) OwnerID() string             { return "owner" }
func (f fakeLogin) UserEmail(id string) (string, bool) {
	if id == "removed" {
		return "", false
	}
	return id + "@example.com", true
}

func TestConsentWithSignIn(t *testing.T) {
	s, ts := newTestServer(t)
	s.SetLogin(fakeLogin{usable: true})
	redirect := "https://claude.ai/api/mcp/auth_callback"
	resp, _ := http.Post(ts.URL+"/register", "application/json",
		strings.NewReader(`{"client_name":"Claude","redirect_uris":["`+redirect+`"]}`))
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.NewDecoder(resp.Body).Decode(&reg)
	q := url.Values{"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {redirect},
		"state": {"xyz"}, "code_challenge": {"c"}, "code_challenge_method": {"S256"}}

	// Not signed in, and sign-in is set up: go sign in first, then come back.
	resp, _ = noRedirect.Get(ts.URL + "/authorize?" + q.Encode())
	if resp.StatusCode != 302 || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=%2Fauthorize%3F") {
		t.Fatalf("expected redirect to sign-in, got %v %s", resp.Status, resp.Header.Get("Location"))
	}

	post := func(origin string, user string) *http.Response {
		form := url.Values{"client_id": {reg.ClientID}, "redirect_uri": {redirect}, "state": {"xyz"},
			"code_challenge": {"c"}, "decision": {"allow"}}
		req, _ := http.NewRequest("POST", ts.URL+"/authorize", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if user != "" {
			req.Header.Set("X-Test-User", user)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if r := post("https://gw.example", ""); r.StatusCode != 401 {
		t.Fatalf("not signed in, no password: %v", r.Status)
	}
	if r := post("https://evil.example", "alice"); r.StatusCode != 403 {
		t.Fatalf("cross-origin approval: %v", r.Status)
	}
	r := post("https://gw.example", "alice")
	if r.StatusCode != 302 || !strings.Contains(r.Header.Get("Location"), "code=") {
		t.Fatalf("signed-in approval: %v %s", r.Status, r.Header.Get("Location"))
	}
	// The client is now alice's; bob can't approve it for himself.
	if r := post("https://gw.example", "bob"); r.StatusCode != 403 {
		t.Fatalf("second user approving someone else's client: %v", r.Status)
	}
	if got := s.ClientOwner(reg.ClientID); got != "alice" {
		t.Fatalf("ClientOwner = %q", got)
	}
	if cs, _ := s.Clients("bob"); len(cs) != 0 {
		t.Fatalf("bob sees alice's clients: %v", cs)
	}

	// The token carries the user, and stops working once they're removed.
	loc, _ := url.Parse(r.Header.Get("Location"))
	verifier := strings.Repeat("v", 50)
	if _, err := s.db.Exec(`UPDATE codes SET challenge = ?`, pkce(verifier)); err != nil {
		t.Fatal(err)
	}
	resp, _ = http.PostForm(ts.URL+"/token", url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"client_id": {reg.ClientID}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&tok)
	ti, err := s.VerifyToken(context.Background(), tok.AccessToken, nil)
	if err != nil || ti.UserID != "alice" || ti.Extra["client_id"] != reg.ClientID || ti.Extra["user_email"] != "alice@example.com" {
		t.Fatalf("token info = %+v, %v", ti, err)
	}
	if _, err := s.db.Exec(`UPDATE tokens SET user_id = 'removed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyToken(context.Background(), tok.AccessToken, nil); err == nil {
		t.Fatal("token of a removed user still works")
	}
}

func pkce(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestRegisterLimitsAndSweepsUnapprovedClients(t *testing.T) {
	s, ts := newTestServer(t)
	// A day-old client nobody approved is swept on the next registration.
	old := time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`INSERT INTO clients (client_id, secret_hash, name, redirect_uris, auth_method, created_at) VALUES ('stale', '', 'x', '[]', 'none', ?)`, old); err != nil {
		t.Fatal(err)
	}
	for i := range maxRegistrationsPerHour + 1 {
		resp, err := http.Post(ts.URL+"/register", "application/json", strings.NewReader(`{"redirect_uris":["https://a.example/cb"]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		want := http.StatusCreated
		if i == maxRegistrationsPerHour {
			want = http.StatusTooManyRequests
		}
		if resp.StatusCode != want {
			t.Fatalf("registration %d: %d, want %d", i+1, resp.StatusCode, want)
		}
	}
	if _, err := s.GetClient("stale"); err == nil {
		t.Fatal("unapproved day-old client was not swept")
	}
}
