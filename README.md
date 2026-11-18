# assistant-gateway

A private, read-only MCP gateway for cloud AI assistants. Claude, ChatGPT and
friends connect to it as a custom connector; it holds the real Gmail, Calendar
and GitHub credentials, strips what they shouldn't see, and logs every call.

```
Claude / ChatGPT / Muse ──OAuth 2.1──▶ /mcp ──policy──▶ Gmail · Calendar · GitHub
                                         │
                                         └──▶ audit.db  (/admin/audit)
```

## Tools (all read-only)

| Tool | Source |
|---|---|
| `whoami` | client identity + policy profile |
| `search_mail`, `read_thread` | Gmail (attachments listed, never fetched) |
| `list_events`, `get_event` | Google Calendar (primary) |

Connect as many Google accounts as you like from `/admin`. Mail and calendar tools take an
optional `account` (the Gmail address) and use the default account otherwise; `whoami`
lists the accounts a client can reach, and `google_accounts` in `policy.yaml` limits them
per profile.
| `search_repos`, `list_issues`, `read_issue`, `list_prs`, `read_pr`, `read_pr_file`, `read_repo_file`, `search_code` | GitHub, limited to `github_owners` |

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

Admin pages are at http://localhost:8080/admin (any username, the admin password).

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
4. Set the two secrets, deploy, then open `/admin` → **Connect a Google account** and approve.
   Repeat for each account. In Testing status, add each account as a test user first.

To rotate `GATEWAY_ENCRYPTION_KEY`, set the new value and put the old one in
`GATEWAY_ENCRYPTION_KEY_PREVIOUS`. On start the gateway re-seals every stored token with
the new key and logs how many; then remove the previous key.

### GitHub token

github.com/settings/personal-access-tokens → fine-grained → resource owner `dacort`,
all repositories (or a selection), permissions **Contents**, **Issues**, **Pull
requests**, **Metadata**: read-only.

## Signing in

The consent page and `/admin` need you to be signed in. Two ways:

- **Passkey.** Sign in once with the admin password at `/login/password`, open
  `/admin/passkeys`, and add one per device or password manager. After that `/login`
  takes you straight in.
- **Email link.** Set `OWNER_EMAIL` and an SMTP server, and `/login` can email you a
  one-time link (15 minutes, works once). Any SMTP provider works, e.g. Fastmail, Resend,
  Postmark or a Gmail app password:

```bash
fly secrets set OWNER_EMAIL=you@example.com SMTP_HOST=smtp.fastmail.com SMTP_PORT=465 \
  SMTP_USERNAME=you@example.com SMTP_PASSWORD=app-password SMTP_FROM=gateway@example.com
```

With email set up, `ADMIN_PASSWORD` becomes optional. If it's set, it still works as a
fallback (and for scripts, over HTTP Basic). Passkeys are tied to the gateway's domain, so
changing `PUBLIC_URL` means adding them again.

## Connect an assistant

The MCP URL is `https://dacort-assistant-gateway.fly.dev/mcp`.

**Claude:** Settings → Connectors → Add custom connector → paste the URL → Connect.
A consent page from the gateway opens; sign in if asked, then Allow.

**ChatGPT (Dots):** Settings → Apps & Connectors → Advanced → enable Developer mode.
Then Create → name it, paste the URL, authentication OAuth → Create, and approve on the
gateway's consent page. It then shows up under Plugins.

**Muse:** ask it in chat to connect the MCP server at the URL, then approve on the
consent page.

Each assistant registers as its own OAuth client, so `/admin/audit` shows them
separately. Revoke any of them from `/admin`.

## MCP Inspector

```bash
npx @modelcontextprotocol/inspector
```

Choose "Streamable HTTP", paste the `/mcp` URL, and use "Open Auth Settings" →
"Quick OAuth Flow".
