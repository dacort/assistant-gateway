# assistant-gateway

Give Claude or ChatGPT read-only access to Gmail, Google Calendar and GitHub
through an MCP server you run yourself.

For example, ask “When does the field trip bus leave?” The assistant can search
several inboxes, read the matching thread and check your calendar. Open **Activity**
to see which tools it called and what it searched for.

Your Google and GitHub credentials stay on the server. Your assistant provider
receives the results. The default policy filters common password-reset messages
and masks patterns such as card numbers. It can miss sensitive text, so
[limit access](#the-policy-file) to the accounts and repositories you want to share.

Setup guide and docs: https://assistant-gateway.1dot21.com (source in [`site/`](site/)).

```
Claude, ChatGPT, ...  ──OAuth──▶  /mcp  ──policy──▶  Gmail, Calendar, GitHub
                                    │
                                    └──▶  audit log (/account/audit)
```

It's built for one person and maybe a few people they live with. Each person signs in
with a passkey, connects their own accounts, and sees only their own data and logs. It is
not meant to be run as a service for strangers.

## What assistants can do

Every tool is read-only.

| Tool | What it does |
|---|---|
| `whoami` | Shows which user, assistant and policy profile a connection is using, and which accounts it can reach |
| `search_mail`, `read_thread` | Search Gmail and read threads. Attachments are listed, never downloaded |
| `list_events`, `get_event` | Read Google Calendar (primary calendar) |
| `search_repos`, `list_issues`, `read_issue`, `list_prs`, `read_pr`, `read_pr_file`, `read_repo_file`, `search_code` | Read GitHub with the user's own token |

If you connect several Google accounts, searches cover all of them unless the assistant
names one.

Results come back in small pieces so a single call can't flood the assistant's context:
lists are paged, threads arrive as previews until a message is asked for, pull requests
come without diffs until a file is asked for, and every response has a size cap.

The gateway also serves three short skills (`gateway-mail`, `gateway-calendar`,
`gateway-github`) that tell assistants how to use these tools well. They live in
`internal/skills/files/`.

## Setting it up

You'll need:

- A place to run it with a public HTTPS address. Assistants connect from the internet,
  and passkeys need HTTPS. The steps below cover [Fly.io](#run-it-on-flyio) and
  [Docker](#run-it-with-docker).
- A Google Cloud project if you want Gmail or Calendar. Skip step 2 for GitHub alone.
- Optionally, for GitHub, your own GitHub App (five minutes, see
  [docs/github-app.md](docs/github-app.md)) or a fine-grained token.
- Optionally, an SMTP account for sign-in links and invites. Any provider works
  (Fastmail, Resend, Postmark, a Gmail app password, and so on).

Setup takes about 30 minutes, most of it in the Google Cloud console.

### 1. Pick your address

Decide where the gateway will live before anything else, because Google needs the
callback URL and passkeys are tied to the hostname. On Fly.io it will be
`https://<app-name>.fly.dev` unless you add your own domain. Below, `https://gateway.example.com`
stands in for your address.

### 2. Create a Google OAuth client

1. In the [Google Cloud console](https://console.cloud.google.com/), create a project (or
   pick one).
2. Under **APIs & Services → Library**, enable the **Gmail API** and the **Google Calendar API**.
3. Under **APIs & Services → OAuth consent screen**:
   - User type: **External**.
   - Add the scopes `gmail.readonly` and `calendar.events.readonly`. Users choose which
     of Gmail and Calendar to share when they connect an account, and the gateway only
     asks Google for those.
   - Add every Google account you plan to connect as a test user.
4. Under **APIs & Services → Credentials**, choose **Create credentials → OAuth client ID**:
   - Application type: **Web application**.
   - Authorized redirect URI: `https://gateway.example.com/admin/google/callback`
5. Copy the client ID and client secret.

About the consent screen's publishing status: while it's in **Testing**, Google expires
the gateway's access after 7 days and you'll have to reconnect each account (your
account page flags the account and offers **Reconnect**, and assistants are told to send
you there). To avoid
that, click **Publish app** to move it to **In production**. You don't need Google's
verification for this. You'll see an "unverified app" warning when connecting an account
and can click through it, and unverified apps are limited to 100 users, which is plenty
here.

Google's **Branding** page wants a home page, privacy policy and terms of service before
you can publish. The gateway serves the last two itself, so use `https://gateway.example.com/`,
`https://gateway.example.com/privacy` and `https://gateway.example.com/terms`, and add
`gateway.example.com` under **Authorized domains**. Leave the logo empty: a logo needs
Google's verification before it shows.

### 3. Generate two secrets

```bash
openssl rand -base64 32   # GATEWAY_ENCRYPTION_KEY
openssl rand -base64 24   # ADMIN_PASSWORD
```

`GATEWAY_ENCRYPTION_KEY` encrypts the stored Google and GitHub tokens. If you lose it,
everyone has to reconnect their accounts. `ADMIN_PASSWORD` protects the first-run setup
page and is the owner's fallback sign-in. Save both in your password manager.

### 4a. Run it on Fly.io

For GitHub alone, omit both `GOOGLE_` settings below.

Install [flyctl](https://fly.io/docs/flyctl/install/) and sign in, then from a clone of
this repository:

```bash
fly launch --no-deploy --copy-config --name <app-name>
fly volumes create gateway_data --size 1
fly secrets set \
  GATEWAY_ENCRYPTION_KEY='...' \
  ADMIN_PASSWORD='...' \
  GOOGLE_CLIENT_ID='...' \
  GOOGLE_CLIENT_SECRET='...'
fly deploy
```

`PUBLIC_URL` defaults to `https://<app-name>.fly.dev`. If you use your own domain, set it
under `[env]` in `fly.toml` before deploying.

To deploy on every push to `main` once the tests pass, create a deploy token and add
it to your fork or copy of this repository, then set the app name as a variable:

```bash
fly tokens create deploy -a <app-name> | gh secret set FLY_API_TOKEN
gh variable set FLY_APP --body <app-name>
```

The deploy job is skipped while `FLY_APP` is unset, and it never runs for pull requests.

The machine stops when idle and starts on the next request, which takes a second or
two. It uses about 256 MB of memory. Keep it to one machine: the data is in SQLite files
on the volume.

### 4b. Run it with Docker

```bash
cp .env.example .env    # then fill it in
docker compose up -d
```

The compose file pulls the published image (`ghcr.io/dacort/assistant-gateway`, for
amd64 and arm64), stores data in a Docker volume, mounts your
`policy.yaml`, and listens on `127.0.0.1:8080`. Put an HTTPS reverse proxy in front of it.
With [Caddy](https://caddyserver.com/), this is the whole config:

```
gateway.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

A Cloudflare Tunnel or Tailscale Funnel works too, as long as the address is public
and uses HTTPS. Set `PUBLIC_URL` in `.env` to that address.

To build the image from your checkout instead, change `image:` to `build: .` in
`compose.yaml`. To run the binary without Docker, `go build` and run it with the same environment
variables. It stores its data in `./data` unless you set `DATA_DIR`.

### 5. Finish setup in the browser

Open your gateway's address. The first visit goes to `/setup`. Enter your email and the
admin password, and you become the owner.

You'll land on the passkeys page next. Add a passkey for each device or password
manager you use. After that, `/login` signs you in with one tap.

### 6. Connect your accounts

On **Home** (`/account`):

- **Google:** click **Connect Google** and approve. Repeat for each account.
  Reconnecting an account you already added refreshes its access.
- **GitHub:** with a GitHub App configured ([docs/github-app.md](docs/github-app.md)),
  click **Connect GitHub**, authorize the app, and install it on the repositories you
  want assistants to see. Without one, paste a
  [fine-grained token](https://github.com/settings/personal-access-tokens/new) with
  read-only access to **Contents**, **Issues**, **Pull requests** and **Metadata** on those
  repositories, or set the owner's token as the `GITHUB_TOKEN` environment variable.

### 7. Add it to your assistant

The connector URL is your address followed by `/mcp`, for example
`https://gateway.example.com/mcp`.

- **Claude:** Settings → Connectors → Add custom connector. Paste the URL and click
  Connect. The gateway's consent page opens; sign in if asked, then click Allow.
- **ChatGPT** → **Plugins** → **+** → **Add custom MCP server**. Enter a name,
  description and the URL, choose OAuth and review the warning. Create and install
  the plugin, then select it with `@` in a new chat.
- **Other MCP clients** that support remote servers with OAuth work the same way.

Each assistant registers separately, so the audit log shows them apart, and you can
disconnect any of them from `/account`. To check that it worked, ask the assistant to
call `whoami`.

## Adding people

The owner invites people from **People** (`/account/household`). An invite is a
one-time link that lasts 7 days. It's emailed if SMTP is configured and is always shown
on the page so you can send it yourself.

Each person gets their own passkeys, assistants, Google accounts, GitHub connection and audit
log. The web interface keeps these separate. The server operator can access the
underlying databases, including search terms. Removing someone deletes their connected accounts and cuts
off their assistants.

## Signing in

- **Passkey:** the usual way.
- **Email link:** with SMTP configured, `/login` can email a one-time link (valid for
  15 minutes, works once).
- **Admin password:** the owner can always sign in with `ADMIN_PASSWORD`. Ten wrong
  attempts in 15 minutes lock out password sign-in for a while; passkeys and email links
  still work.

Passkeys belong to the gateway's hostname. If you change `PUBLIC_URL` to a different
host, everyone has to add their passkeys again.

To turn on email, set these (port 587 uses STARTTLS, 465 uses TLS):

```
OWNER_EMAIL=you@example.com
SMTP_HOST=smtp.fastmail.com
SMTP_PORT=465
SMTP_USERNAME=you@example.com
SMTP_PASSWORD=app-password
SMTP_FROM=gateway@example.com
```

If you set neither `ADMIN_PASSWORD` nor `OWNER_EMAIL` with SMTP, whoever opens `/setup`
first becomes the owner. The gateway logs a warning at startup when that's the case.

## The policy file

[`policy.yaml`](policy.yaml) decides what each assistant can call and what gets removed
from results. The default:

- allows every tool, with limits on result counts and how far back searches go;
- drops password-reset emails entirely;
- holds back sign-in codes and new sign-in alerts, leaving a stub. If an assistant tries
  to read one, you get an approval request on `/account` and can release that one item
  to that one assistant for 10 minutes;
- masks one-time codes, card numbers (Luhn-checked), US Social Security numbers, API
  tokens, GitHub tokens and magic links in every string.

Things you'll probably want to change:

- `github_owners`: limit GitHub tools to repositories owned by certain users or
  organizations. Without it, assistants can read anything the user's token can.
- `google_accounts`: limit a profile to some of the connected Google accounts.
- `client_profiles` and `user_profiles`: give a particular assistant or person a different
  profile. A client ID mapping wins, then the user's, then a client name. Assistants
  choose their own names when they register, so a name mapping is a convenience,
  not a restriction.

On Fly.io the policy file is built into the image, so a change means committing and
running `fly deploy`. With Docker Compose it's mounted from the repository; edit it and
run `docker compose restart`.

## Configuration

| Variable | Required | What it's for |
|---|---|---|
| `PUBLIC_URL` | yes, except on Fly.io | The gateway's public address. Used as the OAuth issuer and for passkeys |
| `GATEWAY_ENCRYPTION_KEY` | for Google, the GitHub App and saved GitHub tokens | Encrypts stored tokens |
| `ADMIN_PASSWORD` | recommended | Protects `/setup`; the owner's fallback sign-in |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | for Gmail and Calendar | Your Google OAuth client |
| `GITHUB_APP_CLIENT_ID`, `GITHUB_APP_CLIENT_SECRET`, `GITHUB_APP_SLUG` | no | Your GitHub App, so people connect GitHub with a click (see [docs/github-app.md](docs/github-app.md)) |
| `GITHUB_TOKEN` | no | The owner's GitHub token. Other people save their own on `/account` |
| `OWNER_EMAIL` | no | Only this address can finish setup |
| `CONTACT_EMAIL` | no | Contact address on `/privacy` and `/terms` (defaults to `OWNER_EMAIL`) |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | no | Email for sign-in links and invites. `SMTP_PORT` defaults to 587 |
| `GATEWAY_ENCRYPTION_KEY_PREVIOUS` | no | The old key while rotating (see below) |
| `DATA_DIR` | no | Where data is stored. Default `./data`; `/data` in the Docker image |
| `POLICY_PATH` | no | Default `policy.yaml` |
| `LISTEN_ADDR` | no | Default `:8080` |
| `GATEWAY_THEME`, `GATEWAY_THEME_DIR` | no | Pick a custom theme for the web pages (see [docs/themes.md](docs/themes.md)) |

## Keeping it running

**Data.** Everything is in six SQLite files in the data directory: `login.db` (people,
passkeys, sessions), `gateway.db` (assistants and their tokens), `connections.db`
(encrypted Google and GitHub tokens), `macs.db` (paired Macs, keys hashed, and sites you allowed),
`audit.db` (the call log) and `approvals.db` (approval requests, deleted when they expire).
Back up the directory
and your encryption key together. On Fly.io, volume snapshots are taken daily.

**Upgrading.** With the published image, `docker compose pull && docker compose up -d`.
From source, pull, then `fly deploy` or `docker compose up -d --build`. Database changes
are applied at startup.

**Rotating the encryption key.** Set the new key as `GATEWAY_ENCRYPTION_KEY` and the old
one as `GATEWAY_ENCRYPTION_KEY_PREVIOUS`, then restart. The gateway re-encrypts every
stored token and logs how many. Then remove the old key.

**Health check.** `GET /healthz` returns `ok`.

## Development

Use Go 1.26 or later. The browser tests also need Node 22.

```bash
go test ./...
LISTEN_ADDR=127.0.0.1:8080 ADMIN_PASSWORD=dev go run .
```

Open <http://localhost:8080/> and finish setup with `dev`. In a second terminal
in the same directory, run the test client. No Google or GitHub account is needed.

```bash
go run ./cmd/smoke -url http://localhost:8080 -password dev
```

Look for `whoami` with `[ok]` in the output and find it in **Activity**.
The client can print `PASS` even if an individual tool returned an error.

`e2e/run.sh` runs the browser test suite: every user flow, in a real Chromium, against
fake Google, GitHub and mail servers. It takes about 20 seconds and needs no accounts.
See [e2e/README.md](e2e/README.md). CI runs both on every pull request.

To poke at the MCP side by hand, run `npx @modelcontextprotocol/inspector`, choose
Streamable HTTP, paste the `/mcp` URL, and use Open Auth Settings → Quick OAuth Flow.

The look of every page comes from a theme you can replace or write yourself: see
[docs/themes.md](docs/themes.md).

[CLAUDE.md](CLAUDE.md) describes how the code is organized.

## Security

See [SECURITY.md](SECURITY.md) for what the gateway protects, what it doesn't, and how to
report a problem privately.

## License

[AGPL-3.0](LICENSE). You can run, change and share it. If you run a modified version for
other people over a network, you have to offer them your source.
