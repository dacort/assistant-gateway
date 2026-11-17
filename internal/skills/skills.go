// Package skills serves the gateway's usage skills over MCP per SEP-2640
// (io.modelcontextprotocol/skills). Hosts see only names and descriptions
// until a task needs a skill, then load its SKILL.md, then any reference
// file it points at: progressive disclosure, so long workflow guidance stays
// out of tool descriptions that every conversation pays for.
package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

const (
	ExtensionID = "io.modelcontextprotocol/skills"
	scheme      = "skill://"
)

//go:embed files
var embedded embed.FS

type FileRef struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

type Entry struct {
	URI         string         `json:"uri"`
	Frontmatter map[string]any `json:"frontmatter"`
	Resources   []FileRef      `json:"resources"`
}

type Catalog struct {
	entries []Entry
	byURI   map[string]*Entry
	files   map[string][]byte // resource URI -> content
}

// Load reads every skill under files/. A skill directory's name must match
// its frontmatter name, which SEP-2640 requires so the URI alone names it.
func Load() (*Catalog, error) {
	return load(embedded, "files")
}

func load(fsys fs.FS, root string) (*Catalog, error) {
	c := &Catalog{byURI: map[string]*Entry{}, files: map[string][]byte{}}
	dirs, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		skillRoot := path.Join(root, name)
		md, err := fs.ReadFile(fsys, path.Join(skillRoot, "SKILL.md"))
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", name, err)
		}
		fm, err := frontmatter(md)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", name, err)
		}
		if fm["name"] != name {
			return nil, fmt.Errorf("skill %s: frontmatter name %v must match directory", name, fm["name"])
		}
		if s, _ := fm["description"].(string); s == "" {
			return nil, fmt.Errorf("skill %s: description required", name)
		}
		e := Entry{URI: scheme + name + "/SKILL.md", Frontmatter: fm}
		err = fs.WalkDir(fsys, skillRoot, func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() {
				return err
			}
			b, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			uri := scheme + name + "/" + strings.TrimPrefix(p, skillRoot+"/")
			sum := sha256.Sum256(b)
			e.Resources = append(e.Resources, FileRef{URI: uri, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: len(b)})
			c.files[uri] = b
			return nil
		})
		if err != nil {
			return nil, err
		}
		c.entries = append(c.entries, e)
	}
	sort.Slice(c.entries, func(i, j int) bool { return c.entries[i].URI < c.entries[j].URI })
	for i := range c.entries {
		c.byURI[c.entries[i].URI] = &c.entries[i]
	}
	return c, nil
}

func frontmatter(md []byte) (map[string]any, error) {
	rest, ok := bytes.CutPrefix(md, []byte("---\n"))
	if !ok {
		return nil, fmt.Errorf("SKILL.md must start with YAML frontmatter")
	}
	block, _, ok := bytes.Cut(rest, []byte("\n---"))
	if !ok {
		return nil, fmt.Errorf("unterminated frontmatter")
	}
	var fm map[string]any
	if err := yaml.Unmarshal(block, &fm); err != nil {
		return nil, err
	}
	return fm, nil
}

func (c *Catalog) Entries() []Entry { return c.entries }

// Instructions is a server-instructions pointer to the skills, which also
// serves hosts that don't implement the extension but can read resources.
func (c *Catalog) Instructions() string {
	var sb strings.Builder
	sb.WriteString("Before using these tools for a task, read the matching skill with resources/read:")
	for _, e := range c.entries {
		fmt.Fprintf(&sb, "\n- %s: %s", e.URI, e.Frontmatter["description"])
	}
	return sb.String()
}

// Register exposes every skill file as an MCP resource and declares the extension.
func (c *Catalog) Register(s *mcp.Server) {
	for _, e := range c.entries {
		for _, f := range e.Resources {
			r := &mcp.Resource{URI: f.URI, MIMEType: mimeFor(f.URI), Size: int64(f.Size)}
			if f.URI == e.URI {
				r.Name, _ = e.Frontmatter["name"].(string)
				r.Description, _ = e.Frontmatter["description"].(string)
			} else {
				r.Name = strings.TrimPrefix(f.URI, scheme)
			}
			content := c.files[f.URI]
			s.AddResource(r, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: r.URI, MIMEType: r.MIMEType, Text: string(content)}}}, nil
			})
		}
	}
}

func Capabilities() *mcp.ServerCapabilities {
	caps := &mcp.ServerCapabilities{}
	caps.AddExtension(ExtensionID, map[string]any{})
	return caps
}

func mimeFor(uri string) string {
	if strings.HasSuffix(uri, ".md") {
		return "text/markdown"
	}
	if t := mime.TypeByExtension(path.Ext(uri)); t != "" {
		return t
	}
	return "text/plain"
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// Intercept answers skills/list and skills/get ahead of the MCP SDK, which
// rejects methods it doesn't know before any middleware runs. Everything
// else passes through untouched. onCall, if set, is told about each call.
func (c *Catalog) Intercept(next http.Handler, onCall func(r *http.Request, method, uri string, ok bool)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		r.Body.Close()
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var req rpcRequest
		if json.Unmarshal(body, &req) != nil || (req.Method != "skills/list" && req.Method != "skills/get") || len(req.ID) == 0 {
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			next.ServeHTTP(w, r)
			return
		}
		result, uri, rpcErr := c.handle(req)
		if onCall != nil {
			onCall(r, req.Method, uri, rpcErr == nil)
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = result
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *Catalog) handle(req rpcRequest) (any, string, *rpcError) {
	switch req.Method {
	case "skills/list":
		// The catalog is a handful of embedded skills, so it is always one page.
		return map[string]any{"resultType": "complete", "skills": c.entries}, "", nil
	default:
		var p struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(req.Params, &p)
		e, ok := c.byURI[p.URI]
		if !ok {
			return nil, p.URI, &rpcError{Code: -32602, Message: "unknown skill: " + p.URI}
		}
		return map[string]any{"resultType": "complete", "skill": e}, p.URI, nil
	}
}
