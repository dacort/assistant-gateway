// Package github is a read-only GitHub REST client. Each gateway user's
// calls use their own credential (see Accounts): a GitHub App user token, or
// a fine-grained PAT. MCP clients never see either.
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
	"regexp"
	"strings"
	"time"
)

var ErrNotConfigured = errors.New("github token not configured")

type Client struct {
	token string
	base  string
	hc    *http.Client
	// notFound, when set, is added to 404 errors: with a GitHub App token a
	// repo the App isn't installed on looks exactly like one that doesn't
	// exist, so the assistant needs to know the user can fix it.
	notFound string
	// unauthorized, when set, is called on a 401 and its error returned
	// instead: GitHub stopped accepting the token, so the user must
	// reconnect.
	unauthorized func() error
}

func New(token string) *Client {
	return &Client{token: token, base: Base, hc: &http.Client{Timeout: 30 * time.Second}}
}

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
	if resp.StatusCode == http.StatusUnauthorized && c.unauthorized != nil {
		return c.unauthorized()
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if resp.StatusCode == http.StatusNotFound && c.notFound != "" {
			return fmt.Errorf("github API 404: %s. %s", strings.TrimSpace(string(b)), c.notFound)
		}
		return fmt.Errorf("github API %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// repoRE is GitHub's own shape for owner/name: owners are letters, digits and
// hyphens; names add dots and underscores.
var repoRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$`)

// ValidRepo accepts only owner/name. Anything looser could carry "." or ".."
// segments into the API path and reach a repo outside the profile's
// github_owners.
func ValidRepo(repo string) bool {
	if !repoRE.MatchString(repo) {
		return false
	}
	_, name, _ := strings.Cut(repo, "/")
	return name != "." && name != ".."
}

// validPath rejects repo paths with "." or ".." segments, which would move
// the request out of the repo it names.
func validPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." || strings.ContainsAny(seg, "\\?#") {
			return false
		}
	}
	return true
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

// Paging across GitHub tools uses page numbers; NextPage returns the cursor
// for the following page, or "" when this page came back short.
func NextPage(page, got, perPage int) string {
	if got < perPage {
		return ""
	}
	return fmt.Sprint(page + 1)
}

func pageVals(limit, page int) url.Values {
	return url.Values{"per_page": {fmt.Sprint(limit)}, "page": {fmt.Sprint(max(page, 1))}}
}

func (c *Client) SearchRepos(ctx context.Context, query string, limit, page int) ([]Repo, error) {
	var res struct{ Items []Repo }
	v := pageVals(limit, page)
	v.Set("q", query)
	err := c.get(ctx, "/search/repositories?"+v.Encode(), "", &res)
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

// ListIssues returns real issues from one page plus how many raw rows the
// page held: the issues endpoint mixes in PRs, so a page can hold fewer than
// `limit` issues and still not be the last page.
func (c *Client) ListIssues(ctx context.Context, repo, state string, limit, page int) ([]Issue, int, error) {
	var raw []ghIssue
	q := pageVals(limit, page)
	q.Set("state", normState(state))
	if err := c.get(ctx, "/repos/"+repo+"/issues?"+q.Encode(), "", &raw); err != nil {
		return nil, 0, err
	}
	out := []Issue{}
	for _, g := range raw {
		if g.PR == nil {
			out = append(out, g.convert(false))
		}
	}
	return out, len(raw), nil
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

func (c *Client) ListPRs(ctx context.Context, repo, state string, limit, page int) ([]PR, error) {
	var raw []ghPR
	q := pageVals(limit, page)
	q.Set("state", normState(state))
	q.Set("sort", "updated")
	q.Set("direction", "desc")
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

// ReadPR returns the PR with per-file stats but no patches; patches are big
// and usually only one or two matter, so they come from ReadPRPatch.
func (c *Client) ReadPR(ctx context.Context, repo string, number int) (*PRDetail, error) {
	var g ghPR
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), "", &g); err != nil {
		return nil, err
	}
	files, err := c.prFiles(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	for i := range files {
		files[i].Patch = ""
	}
	cs, err := c.comments(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	return &PRDetail{PR: g.convert(), Body: g.Body, Additions: g.Additions, Deletions: g.Deletions,
		ChangedFiles: g.ChangedFiles, Files: files, Thread: cs}, nil
}

func (c *Client) prFiles(ctx context.Context, repo string, number int) ([]FileChange, error) {
	var files []FileChange
	err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100", repo, number), "", &files)
	return files, err
}

// ReadPRPatch returns the diff for one file in a PR.
func (c *Client) ReadPRPatch(ctx context.Context, repo string, number int, path string) (*FileChange, error) {
	files, err := c.prFiles(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Filename == path {
			if f.Patch == "" {
				f.Patch = "(no textual diff: binary file or diff too large for the GitHub API)"
			}
			return &f, nil
		}
	}
	return nil, fmt.Errorf("%s is not changed in %s#%d", path, repo, number)
}

type File struct {
	Path    string   `json:"path"`
	Ref     string   `json:"ref,omitempty"`
	Size    int      `json:"size"`
	Content string   `json:"content,omitempty"`
	Entries []string `json:"entries,omitempty"`
	// Line window for files: StartLine..EndLine of TotalLines, 1-based.
	StartLine     int `json:"start_line,omitempty"`
	EndLine       int `json:"end_line,omitempty"`
	TotalLines    int `json:"total_lines,omitempty"`
	NextStartLine int `json:"next_start_line,omitempty"`
}

// ReadFile returns a directory listing, or lines [startLine, startLine+maxLines) of a file.
func (c *Client) ReadFile(ctx context.Context, repo, path, ref string, startLine, maxLines int) (*File, error) {
	if !validPath(path) {
		return nil, fmt.Errorf("invalid path %q", path)
	}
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
	lines := strings.SplitAfter(f.Content, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	f.TotalLines = len(lines)
	start := min(max(startLine, 1), max(len(lines), 1))
	end := len(lines)
	if maxLines > 0 && start-1+maxLines < end {
		end = start - 1 + maxLines
		f.NextStartLine = end + 1
	}
	if len(lines) > 0 {
		f.Content = strings.Join(lines[start-1:end], "")
		f.StartLine, f.EndLine = start, end
	}
	return f, nil
}

type CodeHit struct {
	Repo      string   `json:"repo"`
	Path      string   `json:"path"`
	HTMLURL   string   `json:"html_url"`
	Fragments []string `json:"fragments,omitempty"`
}

func (c *Client) SearchCode(ctx context.Context, query string, limit, page int) ([]CodeHit, error) {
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
	v := pageVals(limit, page)
	v.Set("q", query)
	err := c.get(ctx, "/search/code?"+v.Encode(),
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
