# assistant-gateway

A private, read-only MCP gateway for cloud AI assistants. Claude, ChatGPT and
friends connect to it as a custom connector; it holds the real Gmail, Calendar
and GitHub credentials, strips what they shouldn't see, and logs every call.

```
Claude / ChatGPT / Muse ──OAuth 2.1──▶ /mcp ──policy──▶ Gmail · Calendar · GitHub
                                         │
                                         └──▶ audit.db  (/account/audit)
```

## Tools (all read-only)

| Tool | Source |
|---|---|
| `whoami` | client identity + policy profile |
| `search_mail`, `read_thread` | Gmail (attachments listed, never fetched) |
| `list_events`, `get_event` | Google Calendar (primary) |

Each user connects as many Google accounts as they like from `/account`. Mail and calendar tools take an
optional `account` (the Gmail address) and use the default account otherwise; `whoami`
lists the accounts a client can reach, and `google_accounts` in `policy.yaml` limits them
per profile.
| `search_repos`, `list_issues`, `read_issue`, `list_prs`, `read_pr`, `read_pr_file`, `read_repo_file`, `search_code` | GitHub with the user's own token, limited to `github_owners` |

Results load progressively so one call can't flood an assistant's context: lists
come a page at a time (`next_cursor`), threads come as previews until a message is
asked for, PRs come without diffs until a file is asked for, files come in line
windows, and every response is capped by a byte budget set in `policy.yaml`.

It also serves three skills over the MCP [Skills Extension](https://modelcontextprotocol.io/seps/2640-skills-extension)
(`gateway-mail`, `gateway-calendar`, `gateway-github`). Hosts see only their names and
descriptions until a task needs one, then load its `SKILL.md`, then a reference file
if the skill points to it. Edit them under `internal/skills/files/`.

What gets dropped or masked is in [policy.yaml](policy.yaml): password-reset and
sign-in-code mail is removed entirely; one-time codes, card numbers, SSNs, tokens
and magic links are masked everywhere.

## Run locally

```bash
go test ./...
ADMIN_PASSWORD=dev GITHUB_TOKEN=$(gh auth token) go run .
```

In another terminal, walk the full connector handshake and make some calls:

```bash
go run ./cmd/smoke -url http://localhost:8080 -password dev -calls '[{"name":"list_prs","args":{"repo":"dacort/claude-os"}}]'
```

Open http://localhost:8080/ in a browser: the first visit goes to `/setup`, where the admin
password makes you the owner. Your pages are at `/account`; the owner also gets
`/account/household` for members and invites.

The look of every page comes from a theme you can replace or write yourself: see
[docs/themes.md](docs/themes.md).

Before shipping a change, run the browser end-to-end suite (`e2e/run.sh`, see
[e2e/README.md](e2e/README.md)). It runs every user flow against a fake Google, GitHub
and mail server.

## Deploy to Fly.io

```bash
fly launch --no-deploy --copy-config --name dacort-assistant-gateway
fly volumes create gateway_data --size 1 --region sjc
fly secrets set ADMIN_PASSWORD="$(openssl rand -base64 24)" GATEWAY_ENCRYPTION_KEY="$(openssl rand -base64 32)"
fly secrets set GITHUB_TOKEN=github_pat_...            # fine-grained, read-only
fly secrets set GOOGLE_CLIENT_ID=... GOOGLE_CLIENT_SECRET=...
fly deploy
go run ./cmd/smoke -url https://dacort-assistant-gateway.fly.dev -password '<admin password>'
```

Save the admin password somewhere (1Password); `fly secrets` won't show it again.

### Google OAuth client

1. Google Cloud Console → APIs & Services → enable **Gmail API** and **Google Calendar API**.
2. OAuth consent screen: External, add yourself as a test user, scopes `gmail.readonly`
   and `calendar.readonly`. (In "Testing" status Google expires refresh tokens after 7
   days; publish the app to "In production" to avoid that. Unverified is fine for one user.)
3. Credentials → Create OAuth client ID → Web application. Authorized redirect URI:
   `https://dacort-assistant-gateway.fly.dev/admin/google/callback`.
4. Set the two secrets, deploy, then open `/account` → **Connect a Google account** and approve.
   Repeat for each account. In Testing status, add each account as a test user first.

To rotate `GATEWAY_ENCRYPTION_KEY`, set the new value and put the old one in
`GATEWAY_ENCRYPTION_KEY_PREVIOUS`. On start the gateway re-seals every stored token with
the new key and logs how many; then remove the previous key.

### GitHub token

Each user pastes their own fine-grained token under **Your account → GitHub**; it is
sealed like a Google token. `GITHUB_TOKEN`, if set, is the owner's token only, so members
never read the owner's repos. Create one at github.com/settings/personal-access-tokens →
fine-grained → all repositories (or a selection), permissions **Contents**, **Issues**,
**Pull requests**, **Metadata**: read-only. A GitHub App (install once, no tokens to paste)
is planned to replace this.

## Owner, household members and signing in

The first person to finish `/setup` becomes the owner, like most self-hosted apps.
What setup asks for depends on configuration: the admin password if `ADMIN_PASSWORD` is
set; otherwise an emailed link to `OWNER_EMAIL` (if SMTP is set up); otherwise nothing,
so finish setup before sharing the URL.

The owner invites people from `/account/household`. An invite is a one-time link (7 days),
emailed if SMTP is set up and always shown on the page. Each user has their own
assistants, Google accounts, GitHub token, passkeys and audit log under `/account`, and
nobody sees anyone else's, the owner included: audit rows hold each call's arguments,
such as mail searches. Removing a user deletes their connected accounts and cuts off
their assistants.
`user_profiles` in `policy.yaml` gives a user a different policy profile by email.

Signing in:

- **Passkey.** After setup you land on `/account/passkeys`; add one per device or
  password manager. After that `/login` takes you straight in.
- **Email link.** With an SMTP server set, `/login` can email any user a one-time link
  (15 minutes, works once). Any SMTP provider works, e.g. Fastmail, Resend, Postmark or a
  Gmail app password:

```bash
fly secrets set OWNER_EMAIL=you@example.com SMTP_HOST=smtp.fastmail.com SMTP_PORT=465 \
  SMTP_USERNAME=you@example.com SMTP_PASSWORD=app-password SMTP_FROM=gateway@example.com
```

`ADMIN_PASSWORD` keeps working for the owner as a fallback (and for scripts, over HTTP
Basic). Passkeys are tied to the gateway's domain, so changing `PUBLIC_URL` means adding
them again.

**Upgrading from the single-user version:** nothing breaks. Until someone finishes setup
the gateway behaves as before. At setup, existing assistants, Google accounts and audit
history become the owner's.

## Connect an assistant

The MCP URL is `https://dacort-assistant-gateway.fly.dev/mcp`.

**Claude:** Settings → Connectors → Add custom connector → paste the URL → Connect.
A consent page from the gateway opens; sign in if asked, then Allow.

**ChatGPT (Dots):** Settings → Apps & Connectors → Advanced → enable Developer mode.
Then Create → name it, paste the URL, authentication OAuth → Create, and approve on the
gateway's consent page. It then shows up under Plugins.

**Muse:** ask it in chat to connect the MCP server at the URL, then approve on the
consent page.

Each assistant registers as its own OAuth client and belongs to the user who approved it,
so the audit log shows them separately. Disconnect any of them from `/account`.

## MCP Inspector

```bash
npx @modelcontextprotocol/inspector
```

Choose "Streamable HTTP", paste the `/mcp` URL, and use "Open Auth Settings" →
"Quick OAuth Flow".
