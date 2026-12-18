---
layout: ../../layouts/Doc.astro
title: How it works
lede: Start with a local test, or choose a host and connect your first account.
---

## Try it

- **Just looking?** [Run a local test](/docs/quickstart/). You can check the connection and see a call in Activity without sharing any data from Google or GitHub.
- **Ready to connect Claude or ChatGPT?** [Deploy on Fly](/docs/deploy/) or [use your own host](/docs/exposure/). Connect [Google](/docs/google/), [GitHub](/docs/github/) or both, then [add the assistant](/docs/connect/).

## What happens when you ask a question?

Say you ask, “When does the field trip bus leave?” The assistant can search your
connected inboxes for “field trip” and request the thread that looks relevant.
Open **Activity** to see the search and the follow-up read.

The gateway keeps your Google and GitHub credentials. The assistant provider receives
the text returned by the tools. By default, an approved assistant can search all
your connected Google accounts and access repositories your GitHub credentials
allow. [Narrow that access](/docs/policy/) before connecting an assistant.

The tools can read data but can't send email, change events or edit repositories.
The default filters look for patterns such as password-reset subjects. They can miss
sensitive text. For some matches, such as sign-in codes, you can approve a single
item for one assistant for ten minutes.

## Tools

| Tool | Source |
|---|---|
| `whoami` | which assistant you are, which policy profile applies, which accounts you can reach |
| `search_mail`, `read_thread` | Gmail, every connected account (attachments listed, never fetched) |
| `list_events`, `get_event` | Google Calendar |
| `search_repos`, `list_issues`, `read_issue`, `list_prs`, `read_pr`, `read_pr_file`, `read_repo_file`, `search_code` | GitHub, through your own read-only GitHub App or token |

Searches return one page at a time. The assistant can ask for a full message after
reading a preview, or request a file diff after listing the files in a pull request.

## What you need

| Item | Why | Chapter |
|---|---|---|
| Somewhere to run it with HTTPS | assistants connect over the internet | [Deploy on Fly](/docs/deploy/) or [Other hosting](/docs/exposure/) |
| Google OAuth client (Google only) | so the gateway can read Gmail and Calendar | [Google Cloud setup](/docs/google/) |
| A GitHub App or fine-grained token (GitHub only) | read-only repo access | [GitHub](/docs/github/) |
| An SMTP account (optional) | emailed sign-in links and invites | [Users and sign-in](/docs/users/) |

## Sharing a gateway

You can [invite people you live with](/docs/users/). Each person connects their own
accounts and sees their own Activity page. Only join a gateway if you trust the
person who runs the server. The audit database includes search terms.
