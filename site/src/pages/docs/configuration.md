---
layout: ../../layouts/Doc.astro
title: Configuration
lede: Everything is an environment variable. Secrets go in your platform's secret store, never in fly.toml or a committed file.
---

## Environment

| Variable | Purpose |
|---|---|
| `PUBLIC_URL` | external base URL; the OAuth issuer, passkey domain and base of the Google redirect URI. On Fly it defaults to `https://<app>.fly.dev`, elsewhere to `http://localhost:8080` |
| `ADMIN_PASSWORD` | protects `/setup`; afterwards the owner's fallback sign-in. Without it (and without email) setup is open to the first visitor |
| `OWNER_EMAIL` | if set, only this address can finish `/setup` |
| `GATEWAY_ENCRYPTION_KEY` | seals stored Google and GitHub tokens. Required for Google, the GitHub App and saved GitHub tokens |
| `GATEWAY_ENCRYPTION_KEY_PREVIOUS` | the old key, during rotation |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | your Google OAuth web client ([setup](/docs/google/)) |
| `GITHUB_APP_CLIENT_ID`, `GITHUB_APP_CLIENT_SECRET`, `GITHUB_APP_SLUG` | your GitHub App, so people connect GitHub with a click ([GitHub](/docs/github/)) |
| `GITHUB_TOKEN` | the owner's read-only token, used until they connect their own GitHub; members connect their own |
| `CONTACT_EMAIL` | contact address on `/privacy` and `/terms`, which Google's Branding page asks for. Defaults to `OWNER_EMAIL` |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | mail for sign-in links and invites. 587 = STARTTLS (default), 465 = implicit TLS |
| `DATA_DIR` | SQLite databases and sealed tokens. Default `./data`, `/data` in the container |
| `POLICY_PATH` | default `policy.yaml` |
| `LISTEN_ADDR` | default `:8080` |
| `GATEWAY_THEME`, `GATEWAY_THEME_DIR` | pick a custom look for the web pages; see `docs/themes.md` in the repo |
| `FLY_APP_NAME` | set by Fly itself; `PUBLIC_URL` then defaults to `https://<app>.fly.dev` |

## Data on disk

| File | Holds |
|---|---|
| `gateway.db` | OAuth clients and tokens (hashed) |
| `login.db` | users, passkeys, sessions (hashed) |
| `connections.db` | connected Google accounts and GitHub connections (sealed) |
| `audit.db` | the audit log, append-only (updates and deletes are blocked by triggers) |

Back up the volume and `GATEWAY_ENCRYPTION_KEY` together; one is useless without the
other.

## Rotating the encryption key

```bash
fly secrets set GATEWAY_ENCRYPTION_KEY="$(openssl rand -base64 32)" \
  GATEWAY_ENCRYPTION_KEY_PREVIOUS="<old key>"
```

On start the gateway re-seals every stored token with the new key and logs how many.
Then remove the previous key:

```bash
fly secrets unset GATEWAY_ENCRYPTION_KEY_PREVIOUS
```
