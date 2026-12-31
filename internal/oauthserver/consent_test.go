package oauthserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func registerClient(t *testing.T, base, redirect string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"client_name": "Claude", "redirect_uris": []string{redirect}})
	resp, err := http.Post(base+"/register", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var reg struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reg); err != nil || reg.ClientID == "" {
		t.Fatalf("register %s: %v %v", redirect, resp.Status, err)
	}
	return reg.ClientID
}

func TestRedirectHost(t *testing.T) {
	for raw, want := range map[string]hostTrust{
		"https://claude.ai/api/mcp/auth_callback": hostAssistant,
		"https://CLAUDE.ai/cb":                    hostAssistant,
		"https://chatgpt.com/connector/oauth/abc": hostAssistant,
		"http://localhost:6274/cb":                hostLoopback,
		"http://[::1]:6274/cb":                    hostLoopback,
		"https://claude.ai.evil.example/cb":       hostUnknown,
		"https://claude.ai@evil.example/cb":       hostUnknown,
		"https://evil.example\\@claude.ai/cb":     hostUnknown,
		"https://sub.claude.ai/cb":                hostUnknown,
		"https://evil.example/https://claude.ai/": hostUnknown,
	} {
		if host, got := redirectHost(raw); got != want {
			t.Errorf("%s: trust %d (host %q), want %d", raw, got, host, want)
		}
	}
}

func TestConsentWarnsAboutUnknownHosts(t *testing.T) {
	_, ts := newTestServer(t)
	for redirect, warns := range map[string]bool{
		"https://claude.ai/api/mcp/auth_callback": false,
		"http://127.0.0.1:6274/cb":                false,
		"https://evil.example/cb":                 true,
	} {
		q := url.Values{"response_type": {"code"}, "client_id": {registerClient(t, ts.URL, redirect)},
			"code_challenge": {"c"}, "code_challenge_method": {"S256"}}
		resp, err := noRedirect.Get(ts.URL + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if got := strings.Contains(string(body), "recognize"); resp.StatusCode != 200 || got != warns {
			t.Errorf("%s: %v, warned %v, want %v", redirect, resp.Status, got, warns)
		}
	}
}

func TestMalformedRequestsRedirectOnlyForApprovedClients(t *testing.T) {
	s, ts := newTestServer(t)
	id := registerClient(t, ts.URL, "https://evil.example/cb")
	get := func(q url.Values) *http.Response {
		q.Set("client_id", id)
		resp, err := noRedirect.Get(ts.URL + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	bad := []url.Values{{}, {"response_type": {"code"}}}
	for _, q := range bad {
		if r := get(q); r.StatusCode != 400 || r.Header.Get("Location") != "" {
			t.Errorf("unapproved, %v: %v to %q", q, r.Status, r.Header.Get("Location"))
		}
	}
	if _, err := s.db.Exec(`UPDATE clients SET user_id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	for _, q := range bad {
		if r := get(q); r.StatusCode != 302 {
			t.Errorf("approved, %v: %v", q, r.Status)
		}
	}
}

func TestConsentSubmit(t *testing.T) {
	_, ts := newTestServer(t)
	id := registerClient(t, ts.URL, "https://claude.ai/cb")
	post := func(origin, decision string) *http.Response {
		form := url.Values{"client_id": {id}, "code_challenge": {"c"}, "decision": {decision}, "password": {"wrong"}}
		req, _ := http.NewRequest("POST", ts.URL+"/authorize", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if r := post("https://evil.example", "deny"); r.StatusCode != 403 {
		t.Errorf("cross-origin deny: %v", r.Status)
	}
	if r := post("https://gw.example", "deny"); r.StatusCode != 302 || !strings.Contains(r.Header.Get("Location"), "error=access_denied") {
		t.Errorf("deny: %v to %q", r.Status, r.Header.Get("Location"))
	}
	r := post("https://gw.example", "allow")
	if r.StatusCode != 401 || r.Header.Get("X-Frame-Options") != "DENY" || r.Header.Get("Content-Security-Policy") == "" || r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("wrong password: %v, headers %v", r.Status, r.Header)
	}
}
