---
name: gateway-github
description: Browse the owner's GitHub repos, issues, PRs and code through the private assistant gateway. Use for questions about the owner's projects, code, open work, or a specific PR.
---

# GitHub through the gateway

Read-only, and limited by policy to the owner's repositories. A repo outside
that scope returns "denied by gateway policy"; don't retry with variations.

## Workflow

1. **Find the repo.** `search_repos(query)` if you don't know the exact
   `owner/name`.
2. **List before reading.** `list_issues` / `list_prs` return compact rows.
   Use `state: all` for history. Follow `next_cursor` only if needed.
3. **Read one item.** `read_issue` and `read_pr` return the body and comments.
   `read_pr` lists changed files with line counts but **no diffs**.
4. **Diffs on demand.** `read_pr_file(repo, number, path)` returns one file's
   patch. Pick the files that matter from the counts in `read_pr`.
5. **Files in windows.** `read_repo_file(repo, path)` returns 300 lines; pass
   `start_line=next_start_line` to continue, or `max_lines` up to 1000. An empty
   or directory `path` lists entries instead.
6. **Search code.** `search_code(query)` returns paths and matching fragments;
   then read the file around the match with `start_line`.

See [references/REVIEW.md](references/REVIEW.md) for reviewing a PR efficiently.
