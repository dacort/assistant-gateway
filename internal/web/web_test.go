package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func render(t *testing.T, r *Renderer, page string, p Page) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	r.Render(w, httptest.NewRequest(http.MethodGet, "/account", nil), http.StatusOK, page, p)
	return w.Code, w.Body.String()
}

func TestBaseRendersEveryPage(t *testing.T) {
	r := Default()
	views := map[string]any{"login": LoginView{}, "message": MessageView{}, "setup": SetupView{}, "invite": InviteView{},
		"confirm": ConfirmView{}, "passkeys": PasskeysView{}, "household": HouseholdView{}, "account": AccountView{},
		"audit": AuditView{}, "approval": ApprovalView{}, "consent": ConsentView{}}
	for _, p := range Pages {
		code, body := render(t, r, p, Page{Title: "T", Me: &Viewer{Email: "a@b"}, Data: views[p]})
		if code != 200 || !strings.Contains(body, `href="/theme/base/theme.css"`) {
			t.Fatalf("%s: %d %s", p, code, body)
		}
	}
}

func TestThemeOverlays(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"mid/theme.json":         `{"labels":{"nav.account":"Home","nav.audit":"Activity"}}`,
		"mid/static/theme.css":   `body{}`,
		"top/theme.json":         `{"extends":"mid","labels":{"nav.audit":"Log"}}`,
		"top/layout.html":        `{{define "nav"}}<nav class="top">{{label "nav.account"}} {{label "nav.audit"}}</nav>{{end}}`,
		"top/pages/audit.html":   `{{define "page"}}{{template "app" .}}{{end}}{{define "content"}}custom {{len .Data.Entries}}{{end}}`,
		"top/pages/consent.html": `{{define "content"}}no client name here{{end}}`,
		"top/static/theme.css":   `body{}`,
	})
	r, err := New(Options{Theme: "top", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	_, body := render(t, r, "audit", Page{Data: AuditView{Entries: []AuditEntry{{}, {}}}})
	for _, want := range []string{`<nav class="top">Home Log</nav>`, "custom 2",
		`/theme/base/theme.css`, `/theme/mid/theme.css`, `/theme/top/theme.css`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}
	if strings.Index(body, "/theme/base/") > strings.Index(body, "/theme/top/") {
		t.Fatal("base stylesheet must come first")
	}
	// The account page isn't overridden, so it's base's, inside top's nav.
	_, body = render(t, r, "account", Page{Data: AccountView{}})
	if !strings.Contains(body, "Your assistants") || !strings.Contains(body, `class="top"`) {
		t.Fatal(body)
	}
	// Consent is locked to base's body.
	_, body = render(t, r, "consent", Page{Data: ConsentView{ClientName: "Claude"}})
	if strings.Contains(body, "no client name here") || !strings.Contains(body, "Connect “Claude”?") {
		t.Fatal(body)
	}
}

func TestBadThemesFailAtStartup(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"broken/pages/login.html": `{{define "content"}}{{.Nope}`,
		"loop-a/theme.json":       `{"extends":"loop-b"}`,
		"loop-b/theme.json":       `{"extends":"loop-a"}`,
	})
	for _, name := range []string{"broken", "loop-a", "missing", "../etc"} {
		if _, err := New(Options{Theme: name, Dir: dir}); err == nil {
			t.Fatalf("%s: want an error", name)
		}
	}
}

func TestStaticFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"t/static/theme.css": "x{}", "t/static/img/a.svg": "<svg/>", "t/layout.html": "secret"})
	r, err := New(Options{Theme: "t", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	r.Routes(mux)
	for path, want := range map[string]int{"/theme/t/theme.css": 200, "/theme/t/img/a.svg": 200, "/theme/base/theme.css": 200,
		"/theme/t/img": 404, "/theme/t/../layout.html": 404, "/theme/t/layout.html": 404, "/theme/other/theme.css": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want && !(want == 404 && w.Code >= 300 && w.Code < 500) {
			t.Fatalf("%s: %d, want %d", path, w.Code, want)
		}
	}
}

func TestDevShowsViewJSON(t *testing.T) {
	r, err := New(Options{Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.Render(w, httptest.NewRequest(http.MethodGet, "/account?view=json", nil), 200, "account", Page{Data: AccountView{AuditPath: "/x"}})
	if !strings.Contains(w.Body.String(), `"AuditPath": "/x"`) {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	Default().Render(w, httptest.NewRequest(http.MethodGet, "/account?view=json", nil), 200, "account", Page{Data: AccountView{}})
	if strings.Contains(w.Header().Get("Content-Type"), "json") {
		t.Fatal("view=json must be dev only")
	}
}

func TestExampleThemesLoad(t *testing.T) {
	for _, name := range []string{"sidebar", "console", "alpine", "plain"} {
		r, err := New(Options{Theme: name, Dir: "../../examples/themes"})
		if err != nil {
			t.Fatal(err)
		}
		code, body := render(t, r, "account", Page{Me: &Viewer{Email: "a@b", IsOwner: true}, Data: AccountView{
			Assistants: []Assistant{{ID: "c1", Name: "Claude", Calls: 3}}, GoogleConfigured: true}})
		if code != 200 || !strings.Contains(body, "Claude") || !strings.Contains(body, "/theme/"+name+"/theme.css") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
	}
}
