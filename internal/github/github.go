// Package github is a read-only GitHub REST client authenticated with a
// fine-grained PAT held only by the gateway.
package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrNotConfigured = errors.New("github token not configured (set GITHUB_TOKEN)")

type Client struct {
	token string
	base  string
	hc    *http.Client
}

func New(token string) *Client {
	return &Client{token: token, base: "https://api.github.com", hc: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) Configured() bool { return c.token != "" }

func (c *Client) get(ctx context.Context, path string, accept string, out any) error {
	if c.token == "" {
		return ErrNotConfigured
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("github API %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func ValidRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && owner != "" && name != "" && !strings.ContainsAny(repo, " ?#") && !strings.Contains(name, "/")
}

type Repo struct {
	FullName    string `json:"full_name"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	Language    string `json:"language"`
	Stars       int    `json:"stargazers_count"`
	UpdatedAt   string `json:"updated_at"`
	HTMLURL     string `json:"html_url"`
}

func (c *Client) SearchRepos(ctx context.Context, query string, limit int) ([]Repo, error) {
	var res struct{ Items []Repo }
	err := c.get(ctx, "/search/repositories?"+url.Values{"q": {query}, "per_page": {fmt.Sprint(limit)}}.Encode(), "", &res)
	return res.Items, err
}

type Issue struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	State     string   `json:"state"`
	User      string   `json:"user"`
	Labels    []string `json:"labels,omitempty"`
	Comments  int      `json:"comments"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
	HTMLURL   string   `json:"html_url"`
	Body      string   `json:"body,omitempty"`
}

type ghIssue struct {
	Number    int                     `json:"number"`
	Title     string                  `json:"title"`
	State     string                  `json:"state"`
	Body      string                  `json:"body"`
	Comments  int                     `json:"comments"`
	CreatedAt string                  `json:"created_at"`
	UpdatedAt string                  `json:"updated_at"`
	HTMLURL   string                  `json:"html_url"`
	User      struct{ Login string }  `json:"user"`
	Labels    []struct{ Name string } `json:"labels"`
	PR        *struct{}               `json:"pull_request"`
}

func (g ghIssue) convert(withBody bool) Issue {
	i := Issue{Number: g.Number, Title: g.Title, State: g.State, User: g.User.Login, Comments: g.Comments,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt, HTMLURL: g.HTMLURL}
	for _, l := range g.Labels {
		i.Labels = append(i.Labels, l.Name)
	}
	if withBody {
		i.Body = g.Body
	}
	return i
}

func normState(s string) string {
	switch s {
	case "closed", "all":
		return s
	}
	return "open"
}

func (c *Client) ListIssues(ctx context.Context, repo, state string, limit int) ([]Issue, error) {
	var raw []ghIssue
	// The issues endpoint also returns PRs; over-fetch so filtering them out
	// still leaves roughly `limit` real issues.
	q := url.Values{"state": {normState(state)}, "per_page": {fmt.Sprint(min(limit*2, 100))}}
	if err := c.get(ctx, "/repos/"+repo+"/issues?"+q.Encode(), "", &raw); err != nil {
		return nil, err
	}
	out := []Issue{}
	for _, g := range raw {
		if g.PR != nil {
			continue
		}
		out = append(out, g.convert(false))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

type Comment struct {
	User      string `json:"user"`
	CreatedAt string `json:"created_at"`
	Body      string `json:"body"`
}

type IssueDetail struct {
	Issue
	Thread []Comment `json:"thread"`
}

func (c *Client) comments(ctx context.Context, repo string, number int) ([]Comment, error) {
	var raw []struct {
		Body      string                 `json:"body"`
		CreatedAt string                 `json:"created_at"`
		User      struct{ Login string } `json:"user"`
	}
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=50", repo, number), "", &raw); err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(raw))
	for _, r := range raw {
		out = append(out, Comment{User: r.User.Login, CreatedAt: r.CreatedAt, Body: r.Body})
	}
	return out, nil
}

func (c *Client) ReadIssue(ctx context.Context, repo string, number int) (*IssueDetail, error) {
	var g ghIssue
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/issues/%d", repo, number), "", &g); err != nil {
		return nil, err
	}
	cs, err := c.comments(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	return &IssueDetail{Issue: g.convert(true), Thread: cs}, nil
}

type PR struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Draft     bool   `json:"draft"`
	User      string `json:"user"`
	Head      string `json:"head"`
	Base      string `json:"base"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	MergedAt  string `json:"merged_at,omitempty"`
	HTMLURL   string `json:"html_url"`
}

type ghPR struct {
	Number       int                    `json:"number"`
	Title        string                 `json:"title"`
	State        string                 `json:"state"`
	Draft        bool                   `json:"draft"`
	Body         string                 `json:"body"`
	CreatedAt    string                 `json:"created_at"`
	UpdatedAt    string                 `json:"updated_at"`
	MergedAt     string                 `json:"merged_at"`
	HTMLURL      string                 `json:"html_url"`
	Additions    int                    `json:"additions"`
	Deletions    int                    `json:"deletions"`
	ChangedFiles int                    `json:"changed_files"`
	User         struct{ Login string } `json:"user"`
	Head         struct{ Ref string }   `json:"head"`
	Base         struct{ Ref string }   `json:"base"`
}

func (g ghPR) convert() PR {
	return PR{Number: g.Number, Title: g.Title, State: g.State, Draft: g.Draft, User: g.User.Login,
		Head: g.Head.Ref, Base: g.Base.Ref, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt, MergedAt: g.MergedAt, HTMLURL: g.HTMLURL}
}

func (c *Client) ListPRs(ctx context.Context, repo, state string, limit int) ([]PR, error) {
	var raw []ghPR
	q := url.Values{"state": {normState(state)}, "per_page": {fmt.Sprint(limit)}, "sort": {"updated"}, "direction": {"desc"}}
	if err := c.get(ctx, "/repos/"+repo+"/pulls?"+q.Encode(), "", &raw); err != nil {
		return nil, err
	}
	out := make([]PR, 0, len(raw))
	for _, g := range raw {
		out = append(out, g.convert())
	}
	return out, nil
}

type FileChange struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch,omitempty"`
}

type PRDetail struct {
	PR
	Body         string       `json:"body"`
	Additions    int          `json:"additions"`
	Deletions    int          `json:"deletions"`
	ChangedFiles int          `json:"changed_files"`
	Files        []FileChange `json:"files"`
	Thread       []Comment    `json:"thread"`
}

const maxPatchChars = 4000

func (c *Client) ReadPR(ctx context.Context, repo string, number int) (*PRDetail, error) {
	var g ghPR
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), "", &g); err != nil {
		return nil, err
	}
	var files []FileChange
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100", repo, number), "", &files); err != nil {
		return nil, err
	}
	budget := 40000
	for i := range files {
		p := files[i].Patch
		if len(p) > maxPatchChars {
			p = p[:maxPatchChars] + "\n[patch truncated by gateway]"
		}
		if budget <= 0 {
			p = ""
		}
		budget -= len(p)
		files[i].Patch = p
	}
	cs, err := c.comments(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	return &PRDetail{PR: g.convert(), Body: g.Body, Additions: g.Additions, Deletions: g.Deletions,
		ChangedFiles: g.ChangedFiles, Files: files, Thread: cs}, nil
}

type File struct {
	Path      string   `json:"path"`
	Ref       string   `json:"ref,omitempty"`
	Size      int      `json:"size"`
	Content   string   `json:"content,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Entries   []string `json:"entries,omitempty"`
}

const maxFileChars = 100000

func (c *Client) ReadFile(ctx context.Context, repo, path, ref string) (*File, error) {
	p := "/repos/" + repo + "/contents/" + strings.TrimLeft(url.PathEscape(path), "/")
	p = strings.ReplaceAll(p, "%2F", "/")
	if ref != "" {
		p += "?ref=" + url.QueryEscape(ref)
	}
	var raw json.RawMessage
	if err := c.get(ctx, p, "", &raw); err != nil {
		return nil, err
	}
	if len(raw) > 0 && raw[0] == '[' {
		var entries []struct{ Name, Type string }
		_ = json.Unmarshal(raw, &entries)
		f := &File{Path: path, Ref: ref}
		for _, e := range entries {
			name := e.Name
			if e.Type == "dir" {
				name += "/"
			}
			f.Entries = append(f.Entries, name)
		}
		return f, nil
	}
	var g struct {
		Path, Encoding, Content string
		Size                    int
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	f := &File{Path: g.Path, Ref: ref, Size: g.Size}
	if g.Encoding == "base64" {
		b, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(g.Content, "\n", ""))
		f.Content = string(b)
	}
	if len(f.Content) > maxFileChars {
		f.Content = f.Content[:maxFileChars]
		f.Truncated = true
	}
	return f, nil
}

type CodeHit struct {
	Repo      string   `json:"repo"`
	Path      string   `json:"path"`
	HTMLURL   string   `json:"html_url"`
	Fragments []string `json:"fragments,omitempty"`
}

func (c *Client) SearchCode(ctx context.Context, query string, limit int) ([]CodeHit, error) {
	var res struct {
		Items []struct {
			Path       string `json:"path"`
			HTMLURL    string `json:"html_url"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			TextMatches []struct {
				Fragment string `json:"fragment"`
			} `json:"text_matches"`
		}
	}
	err := c.get(ctx, "/search/code?"+url.Values{"q": {query}, "per_page": {fmt.Sprint(limit)}}.Encode(),
		"application/vnd.github.text-match+json", &res)
	if err != nil {
		return nil, err
	}
	out := make([]CodeHit, 0, len(res.Items))
	for _, it := range res.Items {
		h := CodeHit{Repo: it.Repository.FullName, Path: it.Path, HTMLURL: it.HTMLURL}
		for _, m := range it.TextMatches {
			h.Fragments = append(h.Fragments, m.Fragment)
		}
		out = append(out, h)
	}
	return out, nil
}
