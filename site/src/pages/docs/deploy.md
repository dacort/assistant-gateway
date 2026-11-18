---
layout: ../../layouts/Doc.astro
title: Deploy on Fly
lede: The main path. One small machine, one 1 GB volume, HTTPS included, and it sleeps when nobody is calling it.
---

## Before you start

- A [Fly.io](https://fly.io) account and `flyctl` (`brew install flyctl`, then `fly auth login`).
- The repo cloned locally.
- Decide on the final hostname now. Passkeys are bound to it, and Google's redirect URI
  includes it, so changing it later means re-adding both.

## Name the app

Edit `fly.toml` and change two lines: the app name (globally unique on Fly) and
`PUBLIC_URL`, which must be the exact URL assistants will use.

```toml
app = "yourname-assistant-gateway"
primary_region = "sjc"

[env]
  PUBLIC_URL = "https://yourname-assistant-gateway.fly.dev"
```

Then set `github_owners` in `policy.yaml` to your GitHub login (or remove it to allow
every repo your token can read). The policy is baked into the image, so policy changes
are a commit and a deploy, and their history lives in git.

## Create the app, volume and secrets

```bash
fly launch --no-deploy --copy-config --name yourname-assistant-gateway
fly volumes create gateway_data --size 1 --region sjc
fly secrets set ADMIN_PASSWORD="$(openssl rand -base64 24)" \
  GATEWAY_ENCRYPTION_KEY="$(openssl rand -base64 32)"
```

Save both values in your password manager before you move on; `fly secrets` never shows
them again. `GATEWAY_ENCRYPTION_KEY` seals every stored Google and GitHub token, so
losing it means reconnecting every account.

## Deploy

```bash
fly deploy
curl https://yourname-assistant-gateway.fly.dev/healthz
```

Open the app's URL and finish `/setup` right away (the admin password makes you the
owner), then add a passkey.

> **Never scale past one machine.** State is SQLite on the volume. `fly.toml` already
> sets `auto_stop_machines = "stop"` and `min_machines_running = 0`; the first call after
> idle pays a one to two second cold start.

## Add Google and GitHub

Follow [Google Cloud setup](/docs/google/), then:

```bash
fly secrets set GOOGLE_CLIENT_ID=... GOOGLE_CLIENT_SECRET=...
```

Setting secrets restarts the machine. Then **Your account → Connect a Google account**.
For GitHub, paste a token on the same page ([GitHub token](/docs/github/)).

## Use your own domain (optional)

```bash
fly certs add gateway.example.com
```

Point a `CNAME` for `gateway.example.com` at `yourname-assistant-gateway.fly.dev` (if the
domain is on Cloudflare, set the record to **DNS only**, grey cloud, so Fly can issue the
certificate). Then set `PUBLIC_URL = "https://gateway.example.com"` in `fly.toml`, update
the redirect URI on your Google OAuth client, and `fly deploy`. Assistants connected under
the old URL need to be added again.

## Check it end to end

```bash
go run ./cmd/smoke -url https://yourname-assistant-gateway.fly.dev -password '<admin password>'
```

This registers a throwaway client, approves it with the admin password and calls
`whoami`. It shows up in your audit log like any other assistant; disconnect it from
**Your account** afterwards.
