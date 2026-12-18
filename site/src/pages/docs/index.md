---
layout: ../../layouts/Doc.astro
title: How it works
lede: One small server sits between your AI assistants and your accounts. It holds the credentials, decides what each assistant may see, and writes down every call.
---

## The shape of it

```
Claude / ChatGPT / Muse ──OAuth 2.1──▶ /mcp ──policy──▶ Gmail · Calendar · GitHub
                                         │
                                         └──▶ audit log  (Activity)
```

Assistants add the gateway as a **custom connector** (a remote MCP server). They never
see a Google or GitHub token. The gateway makes the upstream call itself, runs the
result through your policy, logs it, and hands back what's left.

- **Read-only.** No tool writes to Gmail, Calendar or GitHub. There is nothing to
  approve because nothing can be sent, deleted or changed.
- **Policy before results leave.** A YAML file decides which tools each assistant may
  call, how far back it may look, which mail it never sees (password resets, sign-in
  codes), and what gets masked everywhere (one-time codes, card numbers, SSNs).
- **Every call logged.** An append-only SQLite log records which assistant called
  which tool with which arguments, and what the policy removed.
- **Small enough to forget about.** One Go binary, SQLite on a volume, about 256 MB of
  memory. On Fly it sleeps when idle.

## Tools

| Tool | Source |
|---|---|
| `whoami` | which assistant you are, which policy profile applies, which accounts you can reach |
| `search_mail`, `read_thread` | Gmail, every connected account (attachments listed, never fetched) |
| `list_events`, `get_event` | Google Calendar |
| `search_repos`, `list_issues`, `read_issue`, `list_prs`, `read_pr`, `read_pr_file`, `read_repo_file`, `search_code` | GitHub, through your own read-only GitHub App or token |

Results load a piece at a time so one call can't flood an assistant's context: lists
page with a cursor, threads arrive as previews until a message is asked for, pull
requests come without diffs until a file is asked for, and every response has a byte
budget. The gateway also serves short usage guides (skills) for mail, calendar and
GitHub that assistants load only when a task needs them.

## What you need

| Item | Why | Chapter |
|---|---|---|
| Somewhere to run it with HTTPS | assistants connect over the internet | [Deploy on Fly](/docs/deploy/) or [Other hosting](/docs/exposure/) |
| A Google Cloud project with an OAuth client | so the gateway can read Gmail and Calendar | [Google Cloud setup](/docs/google/) |
| A GitHub App or fine-grained token (optional) | read-only repo access | [GitHub](/docs/github/) |
| An SMTP account (optional) | emailed sign-in links and invites | [Users and sign-in](/docs/users/) |

Plan on about 30 minutes end to end, most of it in the Google Cloud console.

## Who it's for

One person, or a household. The first person to finish setup is the owner and can
invite others; each person connects their own accounts and sees only their own
assistants and audit log. It is not a multi-tenant service and isn't trying to be.
