package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/dacort/assistant-gateway/internal/github"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- GitHub ----

type searchIn struct {
	Query  string `json:"query" jsonschema:"GitHub search query"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max results per page"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type repoListIn struct {
	Repo   string `json:"repo" jsonschema:"owner/name"`
	State  string `json:"state,omitempty" jsonschema:"open (default), closed, or all"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max results per page"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call, to get the next page"`
}

type prFileIn struct {
	Repo   string `json:"repo" jsonschema:"owner/name"`
	Number int    `json:"number" jsonschema:"PR number"`
	Path   string `json:"path" jsonschema:"Changed file path, as listed by read_pr"`
}

type repoNumIn struct {
	Repo   string `json:"repo" jsonschema:"owner/name"`
	Number int    `json:"number" jsonschema:"Issue or PR number"`
}

type repoFileIn struct {
	Repo      string `json:"repo" jsonschema:"owner/name"`
	Path      string `json:"path" jsonschema:"File or directory path in the repo"`
	Ref       string `json:"ref,omitempty" jsonschema:"Branch, tag or commit (default branch if empty)"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"First line to return, 1-based (use next_start_line to continue)"`
	MaxLines  int    `json:"max_lines,omitempty" jsonschema:"Lines to return (default 300)"`
}

// repoClient checks that repo is well formed and allowed for this caller,
// then returns the caller's GitHub client.
func repoClient(d *Deps, c caller, repo string) (*github.Client, error) {
	if !github.ValidRepo(repo) {
		return nil, fmt.Errorf("repo must look like owner/name, got %q", repo)
	}
	if !c.Profile.GitHubOwnerAllowed(repo) {
		return nil, fmt.Errorf("%w: repos owned by %s are outside this profile", errDenied, strings.Split(repo, "/")[0])
	}
	return ghFor(d, c)
}

// scopeQuery pins GitHub searches to the allowed owners, and the results are
// filtered again afterwards in case the query tried to widen itself.
func scopeQuery(c caller, q string) string {
	for _, o := range c.Profile.GitHubOwners {
		q += " user:" + o
	}
	return strings.TrimSpace(q)
}

type githubConnector struct{}

func (githubConnector) Name() string { return "github" }

// ghFor is the GitHub client acting as the calling user.
func ghFor(d *Deps, c caller) (*github.Client, error) {
	if d.GitHub == nil {
		return nil, github.ErrNotConnected
	}
	return d.GitHub.Client(c.UserID)
}

func (githubConnector) Status(ctx context.Context, d *Deps, c caller) map[string]any {
	out := map[string]any{"configured": false}
	if d.GitHub != nil {
		st := d.GitHub.State(c.UserID)
		out["configured"] = st.Source != ""
		if st.Login != "" {
			out["login"] = st.Login
		}
		if st.Source == github.SourceApp {
			out["via"] = "github_app"
			out["access"] = st.Level
			if st.NeedsReconnect {
				out["needs_reconnect"] = true
			} else if ins, err := d.GitHub.Installations(ctx, c.UserID); err == nil {
				// Where the App is installed is what the user's assistants can see.
				out["installed_on"] = ins
			}
		}
	}
	if len(c.Profile.GitHubOwners) > 0 {
		out["owners"] = c.Profile.GitHubOwners
	}
	return out
}

func (githubConnector) register(s *mcp.Server, d *Deps) {
	add(s, d, "search_repos", "Search GitHub repositories visible to your GitHub token on the gateway.",
		func(ctx context.Context, c caller, in searchIn) (any, error) {
			gh, err := ghFor(d, c)
			if err != nil {
				return nil, err
			}
			limit, pg := c.Profile.Limit("search_repos", in.Limit, 10), pageNum(in.Cursor)
			repos, err := gh.SearchRepos(ctx, scopeQuery(c, in.Query), limit, pg)
			if err != nil {
				return nil, err
			}
			next := github.NextPage(pg, len(repos), limit)
			out := repos[:0]
			for _, r := range repos {
				if c.Profile.GitHubOwnerAllowed(r.FullName) {
					out = append(out, r)
				}
			}
			return page(out, next), nil
		})

	add(s, d, "list_issues", "List issues (not PRs) in a repository.",
		func(ctx context.Context, c caller, in repoListIn) (any, error) {
			gh, err := repoClient(d, c, in.Repo)
			if err != nil {
				return nil, err
			}
			limit, pg := c.Profile.Limit("list_issues", in.Limit, 20), pageNum(in.Cursor)
			is, raw, err := gh.ListIssues(ctx, in.Repo, in.State, limit, pg)
			if err != nil {
				return nil, err
			}
			return page(is, github.NextPage(pg, raw, limit)), nil
		})

	add(s, d, "read_issue", "Read an issue with its comment thread.",
		func(ctx context.Context, c caller, in repoNumIn) (any, error) {
			gh, err := repoClient(d, c, in.Repo)
			if err != nil {
				return nil, err
			}
			return gh.ReadIssue(ctx, in.Repo, in.Number)
		})

	add(s, d, "list_prs", "List pull requests in a repository, most recently updated first.",
		func(ctx context.Context, c caller, in repoListIn) (any, error) {
			gh, err := repoClient(d, c, in.Repo)
			if err != nil {
				return nil, err
			}
			limit, pg := c.Profile.Limit("list_prs", in.Limit, 20), pageNum(in.Cursor)
			prs, err := gh.ListPRs(ctx, in.Repo, in.State, limit, pg)
			if err != nil {
				return nil, err
			}
			return page(prs, github.NextPage(pg, len(prs), limit)), nil
		})

	add(s, d, "read_pr", "Read a pull request: description, changed files with line counts, and comments. Diffs are not included; use read_pr_file for the files you care about.",
		func(ctx context.Context, c caller, in repoNumIn) (any, error) {
			gh, err := repoClient(d, c, in.Repo)
			if err != nil {
				return nil, err
			}
			return gh.ReadPR(ctx, in.Repo, in.Number)
		})

	add(s, d, "read_pr_file", "Read the diff for one changed file in a pull request.",
		func(ctx context.Context, c caller, in prFileIn) (any, error) {
			gh, err := repoClient(d, c, in.Repo)
			if err != nil {
				return nil, err
			}
			return gh.ReadPRPatch(ctx, in.Repo, in.Number, in.Path)
		})

	add(s, d, "read_repo_file", "Read a file (or list a directory) from a GitHub repository. Files come back in line windows (default 300 lines); pass start_line=next_start_line to continue.",
		func(ctx context.Context, c caller, in repoFileIn) (any, error) {
			gh, err := repoClient(d, c, in.Repo)
			if err != nil {
				return nil, err
			}
			maxLines := in.MaxLines
			if maxLines <= 0 || maxLines > 1000 {
				maxLines = 300
			}
			return gh.ReadFile(ctx, in.Repo, in.Path, in.Ref, in.StartLine, maxLines)
		})

	add(s, d, "search_code", "Search code across GitHub repositories visible to your GitHub token on the gateway.",
		func(ctx context.Context, c caller, in searchIn) (any, error) {
			gh, err := ghFor(d, c)
			if err != nil {
				return nil, err
			}
			limit, pg := c.Profile.Limit("search_code", in.Limit, 10), pageNum(in.Cursor)
			hits, err := gh.SearchCode(ctx, scopeQuery(c, in.Query), limit, pg)
			if err != nil {
				return nil, err
			}
			next := github.NextPage(pg, len(hits), limit)
			out := hits[:0]
			for _, h := range hits {
				if c.Profile.GitHubOwnerAllowed(h.Repo) {
					out = append(out, h)
				}
			}
			return page(out, next), nil
		})
}
