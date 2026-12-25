---
layout: ../../layouts/Doc.astro
title: Configuration
lede: Set these environment variables on the server. Keep passwords, tokens and encryption keys out of Git.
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
| `macs.db` | paired Macs and pairing codes (keys and codes hashed), and sites you allowed in the agent's browser |
| `audit.db` | the audit log, append-only (updates and deletes are blocked by triggers) |
| `approvals.db` | approval requests and grants, deleted when they expire (about 10 minutes) |

Back up the volume. Store the encryption key separately in a password manager.
You need both to restore connected accounts. Treat the backup as sensitive even
without the key. The audit log can include email search terms.

## Rotating the encryption key

Save the new key in your password manager before deploying it. Keep the old key
for older backups. In Bash, enter the keys at the prompts.

```bash
read -rsp 'New key: ' new && echo
read -rsp 'Previous key: ' old && echo
fly secrets set GATEWAY_ENCRYPTION_KEY="${new:?missing new key}" \
  GATEWAY_ENCRYPTION_KEY_PREVIOUS="${old:?missing old key}"
unset new old
```

Check the startup logs for errors and confirm your accounts still work.
Then remove the previous key:

```bash
fly secrets unset GATEWAY_ENCRYPTION_KEY_PREVIOUS
```
