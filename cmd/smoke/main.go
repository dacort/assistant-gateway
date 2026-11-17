// Command smoke walks the same path a real connector does: unauthenticated
// 401, metadata discovery, dynamic registration, consent, PKCE token
// exchange, then MCP calls with the bearer token.
//
//	go run ./cmd/smoke -url https://<app>.fly.dev -password "$ADMIN_PASSWORD"
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	base := flag.String("url", "http://localhost:8080", "gateway base URL")
	pw := flag.String("password", os.Getenv("ADMIN_PASSWORD"), "admin password for the consent step")
	calls := flag.String("calls", "", `extra tool calls as JSON: [{"name":"list_prs","args":{"repo":"dacort/x"}}]`)
	flag.Parse()
	if err := run(strings.TrimRight(*base, "/"), *pw, *calls); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS")
}

func step(format string, a ...any) { fmt.Printf("✓ "+format+"\n", a...) }

func run(base, pw, extra string) error {
	ctx := context.Background()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	resp, err := http.Post(base+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		return err
	}
	if resp.StatusCode != 401 || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "resource_metadata") {
		return fmt.Errorf("expected 401 with resource_metadata, got %s %q", resp.Status, resp.Header.Get("WWW-Authenticate"))
	}
	step("unauthenticated /mcp -> 401 with resource_metadata")

	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := getJSON(base+"/.well-known/oauth-protected-resource", &prm); err != nil {
		return err
	}
	var asm struct {
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		RegistrationEndpoint  string `json:"registration_endpoint"`
	}
	if err := getJSON(prm.AuthorizationServers[0]+"/.well-known/oauth-authorization-server", &asm); err != nil {
		return err
	}
	step("discovered resource %s, AS %s", prm.Resource, prm.AuthorizationServers[0])

	redirect := "http://localhost:6274/oauth/callback"
	resp, err = http.Post(asm.RegistrationEndpoint, "application/json",
		strings.NewReader(`{"client_name":"smoke-test","redirect_uris":["`+redirect+`"],"token_endpoint_auth_method":"none"}`))
	if err != nil {
		return err
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	if reg.ClientID == "" {
		return fmt.Errorf("registration failed: %s", resp.Status)
	}
	step("registered client %s", reg.ClientID)

	vb := make([]byte, 32)
	_, _ = rand.Read(vb)
	verifier := base64.RawURLEncoding.EncodeToString(vb)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {redirect},
		"state": {"s1"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "scope": {"mcp"}, "resource": {prm.Resource}}
	resp, err = http.Get(asm.AuthorizationEndpoint + "?" + q.Encode())
	if err != nil || resp.StatusCode != 200 {
		return fmt.Errorf("consent page: %v %v", err, resp.Status)
	}
	step("consent page served")

	form := url.Values{"client_id": {reg.ClientID}, "redirect_uri": {redirect}, "state": {"s1"},
		"code_challenge": {challenge}, "scope": {"mcp"}, "decision": {"allow"}, "password": {pw}}
	resp, err = noRedirect.PostForm(asm.AuthorizationEndpoint, form)
	if err != nil || resp.StatusCode != 302 {
		return fmt.Errorf("consent submit: %v %v (wrong password?)", err, resp.Status)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	code := loc.Query().Get("code")
	step("consent granted, got code")

	resp, err = http.PostForm(asm.TokenEndpoint, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {reg.ClientID}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
	if err != nil {
		return err
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tok)
	if tok.AccessToken == "" {
		return fmt.Errorf("token exchange: %s", resp.Status)
	}
	step("PKCE token exchange")

	hc := &http.Client{Transport: bearer{tok.AccessToken}}
	client := mcp.NewClient(&mcp.Implementation{Name: "smoke", Version: "0"}, nil)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: prm.Resource, HTTPClient: hc}, nil)
	if err != nil {
		return fmt.Errorf("mcp connect: %w", err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	var names []string
	for _, t := range tools.Tools {
		names = append(names, t.Name)
	}
	step("tools: %s", strings.Join(names, ", "))

	if _, ok := sess.InitializeResult().Capabilities.Extensions["io.modelcontextprotocol/skills"]; !ok {
		return fmt.Errorf("server does not declare the skills extension")
	}
	var skillList struct {
		Result struct {
			Skills []struct {
				URI         string         `json:"uri"`
				Frontmatter map[string]any `json:"frontmatter"`
				Resources   []struct {
					URI string `json:"uri"`
				} `json:"resources"`
			} `json:"skills"`
		} `json:"result"`
	}
	if err := rpc(hc, prm.Resource, "skills/list", map[string]any{}, &skillList); err != nil {
		return err
	}
	if len(skillList.Result.Skills) == 0 {
		return fmt.Errorf("skills/list returned nothing")
	}
	var skillNames []string
	for _, sk := range skillList.Result.Skills {
		skillNames = append(skillNames, fmt.Sprintf("%v (%d files)", sk.Frontmatter["name"], len(sk.Resources)))
	}
	step("skills/list: %s", strings.Join(skillNames, ", "))
	first := skillList.Result.Skills[0]
	var got struct {
		Result struct {
			Skill struct{ URI string } `json:"skill"`
		} `json:"result"`
	}
	if err := rpc(hc, prm.Resource, "skills/get", map[string]any{"uri": first.URI}, &got); err != nil || got.Result.Skill.URI != first.URI {
		return fmt.Errorf("skills/get %s: %v", first.URI, err)
	}
	rr, err := sess.ReadResource(ctx, &mcp.ReadResourceParams{URI: first.URI})
	if err != nil || len(rr.Contents) == 0 || !strings.HasPrefix(rr.Contents[0].Text, "---\n") {
		return fmt.Errorf("resources/read %s: %v", first.URI, err)
	}
	step("skills/get + resources/read %s (%d bytes)", first.URI, len(rr.Contents[0].Text))

	type call struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	}
	list := []call{{Name: "whoami"}}
	if extra != "" {
		var more []call
		if err := json.Unmarshal([]byte(extra), &more); err != nil {
			return fmt.Errorf("-calls: %w", err)
		}
		list = append(list, more...)
	}
	for _, c := range list {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: c.Name, Arguments: c.Args})
		if err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		text := ""
		for _, ct := range res.Content {
			if tc, ok := ct.(*mcp.TextContent); ok {
				text += tc.Text
			}
		}
		if len(text) > 400 {
			text = text[:400] + "…"
		}
		status := "ok"
		if res.IsError {
			status = "tool error"
		}
		step("%s(%v) [%s]: %s", c.Name, c.Args, status, text)
	}
	return nil
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func rpc(hc *http.Client, endpoint, method string, params any, out any) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: %s", method, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func getJSON(u string, out any) error {
	resp, err := http.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
