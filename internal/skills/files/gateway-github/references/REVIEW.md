# Reviewing a PR through the gateway

1. `read_pr` first. Read the description and comment thread; note what the
   author says the change does.
2. Rank changed files by `additions + deletions` and by role: source before
   tests, tests before generated or lock files. Skip `go.sum`,
   `package-lock.json`, snapshots and vendored code unless asked.
3. `read_pr_file` for the top three to five files. If a patch is cut, read the
   file at the PR's head branch with `read_repo_file(repo, path, ref=<head>)`
   and a `start_line` near the hunk.
4. Summarize: what changed, risks, and questions, citing `path:line`.

The gateway can't comment, approve or merge. Draft the review text for the
user to post.
