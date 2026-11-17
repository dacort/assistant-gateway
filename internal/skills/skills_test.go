package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedSkillsConform(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Entries()) != 3 {
		t.Fatalf("want 3 skills, got %d", len(c.Entries()))
	}
	for _, e := range c.Entries() {
		name := e.Frontmatter["name"].(string)
		if e.URI != "skill://"+name+"/SKILL.md" {
			t.Errorf("uri %s does not end in its name %s", e.URI, name)
		}
		var sawSkillMD bool
		for _, f := range e.Resources {
			sum := sha256.Sum256(c.files[f.URI])
			if f.Digest != "sha256:"+hex.EncodeToString(sum[:]) || f.Size != len(c.files[f.URI]) {
				t.Errorf("%s: digest/size mismatch", f.URI)
			}
			sawSkillMD = sawSkillMD || f.URI == e.URI
		}
		if !sawSkillMD {
			t.Errorf("%s: resources must include SKILL.md itself", e.URI)
		}
		// Every relative link in SKILL.md must resolve to a listed file,
		// or hosts verifying against the entry would reject the read.
		md := string(c.files[e.URI])
		for _, part := range strings.Split(md, "](")[1:] {
			link, _, _ := strings.Cut(part, ")")
			if strings.Contains(link, "://") {
				continue
			}
			want := strings.TrimSuffix(e.URI, "SKILL.md") + link
			if _, ok := c.files[want]; !ok {
				t.Errorf("%s links to %s which is not served", e.URI, want)
			}
		}
	}
}

func TestLoadRejectsBadSkills(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"name mismatch":  {"files/a/SKILL.md": {Data: []byte("---\nname: b\ndescription: x\n---\nhi")}},
		"no frontmatter": {"files/a/SKILL.md": {Data: []byte("# hi")}},
		"no description": {"files/a/SKILL.md": {Data: []byte("---\nname: a\n---\nhi")}},
		"no SKILL.md":    {"files/a/README.md": {Data: []byte("hi")}},
	}
	for name, fsys := range cases {
		if _, err := load(fsys, "files"); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestIntercept(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var passed, calls int
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		passed++
		w.Write([]byte("sdk"))
	})
	h := c.Intercept(next, func(*http.Request, string, string, bool) { calls++ })
	do := func(body string) (int, map[string]any, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/mcp", strings.NewReader(body)))
		var m map[string]any
		json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m, rec.Body.String()
	}

	_, m, _ := do(`{"jsonrpc":"2.0","id":1,"method":"skills/list","params":{}}`)
	skills := m["result"].(map[string]any)["skills"].([]any)
	if len(skills) != 3 || m["id"].(float64) != 1 {
		t.Fatalf("list: %v", m)
	}

	_, m, _ = do(`{"jsonrpc":"2.0","id":"x","method":"skills/get","params":{"uri":"skill://gateway-mail/SKILL.md"}}`)
	if m["result"].(map[string]any)["skill"].(map[string]any)["uri"] != "skill://gateway-mail/SKILL.md" {
		t.Fatalf("get: %v", m)
	}

	_, m, _ = do(`{"jsonrpc":"2.0","id":2,"method":"skills/get","params":{"uri":"skill://nope/SKILL.md"}}`)
	if m["error"].(map[string]any)["code"].(float64) != -32602 {
		t.Fatalf("unknown skill: %v", m)
	}

	if _, _, body := do(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); body != "sdk" {
		t.Fatal("other methods must pass through")
	}
	if passed != 1 || calls != 3 {
		t.Fatalf("passed=%d calls=%d", passed, calls)
	}
}
