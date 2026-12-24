// Package web renders the gateway's HTML pages through themes.
//
// A theme is a folder:
//
//	theme.json        name, description, "extends" (another theme), labels
//	layout.html       shared {{define}}s: the "app" and "card" layouts, partials
//	*.html            any other shared {{define}}s
//	pages/<page>.html one per page: defines "content", and "page" to pick a layout
//	static/           files served at /theme/<name>/..., theme.css is linked automatically
//
// Themes stack: a theme only contains what it changes, and everything else
// comes from the theme it extends, and finally from the built-in "base"
// theme. Templates receive a Page (see views.go), which is the contract a
// theme is written against. Pages that ask for consent (the assistant
// consent screen and approvals) always use base's page body, so a theme
// can restyle them but can't drop what the user must see before allowing
// access.
//
// Themes come from GATEWAY_THEME_DIR, then the built-in ones. With
// GATEWAY_THEME_DEV set, templates are re-read on every request and
// ?view=json shows the data a page receives.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed all:themes
var builtin embed.FS

// Base is the built-in theme every theme ends up extending.
const Base = "base"

// Pages lists every page a theme can render, so themes are checked at startup.
var Pages = []string{"login", "message", "setup", "invite", "confirm", "passkeys", "household", "mac",
	"account", "google", "github", "audit", "approval", "consent", "privacy", "terms"}

// locked pages always take their body from base: they show what the user is
// agreeing to.
var locked = map[string]bool{"consent": true, "approval": true}

type Options struct {
	Theme string // theme name; "" means base
	Dir   string // folder of user themes, one subfolder each; may be ""
	Dev   bool   // re-read templates on each request; ?view=json
}

// Theme is one loaded theme folder.
type Theme struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Extends     string            `json:"extends,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	fsys        fs.FS
}

type Renderer struct {
	opts   Options
	chain  []*Theme // the chosen theme first, base last
	labels map[string]string
	css    []string

	mu    sync.Mutex
	cache map[string]*template.Template
}

// FromEnv builds the renderer from GATEWAY_THEME, GATEWAY_THEME_DIR and
// GATEWAY_THEME_DEV.
func FromEnv() (*Renderer, error) {
	return New(Options{Theme: os.Getenv("GATEWAY_THEME"), Dir: os.Getenv("GATEWAY_THEME_DIR"),
		Dev: os.Getenv("GATEWAY_THEME_DEV") != ""})
}

// New loads the theme and parses every page, so a broken theme fails at
// startup with the file and line, not on the first visit.
func New(o Options) (*Renderer, error) {
	if o.Theme == "" {
		o.Theme = Base
	}
	r := &Renderer{opts: o, cache: map[string]*template.Template{}}
	seen := map[string]bool{}
	for name := o.Theme; ; {
		if seen[name] {
			return nil, fmt.Errorf("theme %q: extends loop", name)
		}
		seen[name] = true
		t, err := loadTheme(o.Dir, name)
		if err != nil {
			return nil, err
		}
		r.chain = append(r.chain, t)
		if name == Base {
			break
		}
		name = t.Extends
		if name == "" {
			name = Base
		}
	}
	r.labels = map[string]string{}
	for i := len(r.chain) - 1; i >= 0; i-- {
		t := r.chain[i]
		for k, v := range t.Labels {
			r.labels[k] = v
		}
		if _, err := fs.Stat(t.fsys, "static/theme.css"); err == nil {
			r.css = append(r.css, "/theme/"+t.Name+"/theme.css")
		}
	}
	for _, p := range Pages {
		if _, err := r.template(p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

var (
	defaultOnce sync.Once
	defaultR    *Renderer
)

// Default is the base theme, for callers (mostly tests) given no renderer.
func Default() *Renderer {
	defaultOnce.Do(func() {
		r, err := New(Options{})
		if err != nil {
			panic(err)
		}
		defaultR = r
	})
	return defaultR
}

func validName(n string) bool {
	if n == "" || n == "." || n == ".." {
		return false
	}
	for _, c := range n {
		if !(c == '-' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// loadTheme finds a theme in dir first, then among the built-in ones.
func loadTheme(dir, name string) (*Theme, error) {
	if !validName(name) {
		return nil, fmt.Errorf("theme name %q: use letters, digits, - and _", name)
	}
	var fsys fs.FS
	if dir != "" && name != Base {
		if st, err := os.Stat(path.Join(dir, name)); err == nil && st.IsDir() {
			fsys = os.DirFS(path.Join(dir, name))
		}
	}
	if fsys == nil {
		sub, err := fs.Sub(builtin, "themes/"+name)
		if err != nil {
			return nil, err
		}
		if _, err := fs.Stat(sub, "."); err != nil {
			where := "built-in themes"
			if dir != "" {
				where = dir + " or the built-in themes"
			}
			return nil, fmt.Errorf("theme %q not found in %s", name, where)
		}
		fsys = sub
	}
	t := &Theme{Name: name, fsys: fsys}
	b, err := fs.ReadFile(fsys, "theme.json")
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, t); err != nil {
			return nil, fmt.Errorf("theme %q: theme.json: %w", name, err)
		}
		t.Name = name // the folder name is the theme's name
	}
	return t, nil
}

// template parses base first, then each extending theme on top, so a
// later {{define}} replaces an earlier one.
func (r *Renderer) template(page string) (*template.Template, error) {
	if !r.opts.Dev {
		r.mu.Lock()
		t := r.cache[page]
		r.mu.Unlock()
		if t != nil {
			return t, nil
		}
	}
	t := template.New(page).Funcs(r.funcs())
	for i := len(r.chain) - 1; i >= 0; i-- {
		th := r.chain[i]
		files, _ := fs.Glob(th.fsys, "*.html")
		if !locked[page] || th.Name == Base {
			files = append(files, "pages/"+page+".html")
		}
		for _, f := range files {
			b, err := fs.ReadFile(th.fsys, f)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if _, err := t.New(th.Name + "/" + f).Parse(string(b)); err != nil {
				return nil, fmt.Errorf("theme %q: %w", th.Name, err)
			}
		}
	}
	if t.Lookup("page") == nil {
		return nil, fmt.Errorf("theme %q: page %q has no {{define \"page\"}}", r.chain[0].Name, page)
	}
	if !r.opts.Dev {
		r.mu.Lock()
		r.cache[page] = t
		r.mu.Unlock()
	}
	return t, nil
}

func (r *Renderer) funcs() template.FuncMap {
	return template.FuncMap{
		// label looks up wording a theme can change without copying a page:
		// {{label "nav.account"}}. Unknown keys render as the key.
		"label": func(key string) string {
			if v, ok := r.labels[key]; ok {
				return v
			}
			return key
		},
		"date":     func(t time.Time) string { return t.UTC().Format("2006-01-02") },
		"datetime": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") },
		"add":      func(a, b int) int { return a + b },
		"join":     strings.Join,
		// kb is a byte count for people: "812 B", "8.1 KB".
		"kb": func(n int) string {
			if n < 1000 {
				return fmt.Sprintf("%d B", n)
			}
			return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1000), ".0") + " KB"
		},
		// iso is for <time datetime>; local-times turns it into the viewer's zone.
		"iso": func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
		// active is for nav: true when the current path is (or is under) p.
		"active": func(cur, p string) bool { return cur == p || strings.HasPrefix(cur, p+"/") },
	}
}

// Render writes page with status. The caller sets any other headers first.
func (r *Renderer) Render(w http.ResponseWriter, req *http.Request, status int, page string, p Page) {
	p.Name = page
	p.Path = req.URL.Path
	p.Theme = ThemeInfo{Name: r.chain[0].Name, Stylesheets: r.css}
	if r.opts.Dev && req.URL.Query().Get("view") == "json" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		_ = e.Encode(p)
		return
	}
	t, err := r.template(page)
	var buf bytes.Buffer
	if err == nil {
		err = t.ExecuteTemplate(&buf, "page", p)
	}
	if err != nil {
		msg := "page failed to render"
		if r.opts.Dev {
			msg += ": " + err.Error()
		}
		http.Error(w, msg, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// Routes serves theme files at /theme/<theme>/<file> from each theme's
// static folder, for the themes in use.
func (r *Renderer) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /theme/{theme}/{file...}", func(w http.ResponseWriter, req *http.Request) {
		i := slices.IndexFunc(r.chain, func(t *Theme) bool { return t.Name == req.PathValue("theme") })
		if i < 0 {
			http.NotFound(w, req)
			return
		}
		sub, err := fs.Sub(r.chain[i].fsys, "static")
		if err != nil {
			http.NotFound(w, req)
			return
		}
		if st, err := fs.Stat(sub, req.PathValue("file")); err != nil || st.IsDir() {
			http.NotFound(w, req)
			return
		}
		if !r.opts.Dev {
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		http.ServeFileFS(w, req, sub, req.PathValue("file"))
	})
}
