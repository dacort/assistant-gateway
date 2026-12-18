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

## Pick a name

The app name is globally unique on Fly and becomes your address:
`https://<app-name>.fly.dev`. On Fly, `PUBLIC_URL` defaults to that, so there's nothing to
edit in `fly.toml` unless you use your own domain (see below).

Optionally, uncomment `github_owners` in `policy.yaml` and set it to your GitHub login, so
GitHub tools only reach your own repos. The policy is baked into the image, so policy
changes are a commit and a deploy, and their history lives in git.

## Create the app, volume and secrets

```bash
fly launch --no-deploy --copy-config --name yourname-assistant-gateway
fly volumes create gateway_data --size 1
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

Setting secrets restarts the machine. Then **Home → Connections → Connect Google**.
For GitHub, set up your own GitHub App or paste a token ([GitHub](/docs/github/)).

## Deploy on every push (optional)

The repo's CI can deploy to Fly after the tests pass on `main`. Create a deploy token and
name the app in your fork or copy:

```bash
fly tokens create deploy -a yourname-assistant-gateway | gh secret set FLY_API_TOKEN
gh variable set FLY_APP --body yourname-assistant-gateway
```

The deploy job is skipped while `FLY_APP` is unset, and never runs for pull requests.

## Use your own domain (optional)

```bash
fly certs add gateway.example.com
```

Point a `CNAME` for `gateway.example.com` at `yourname-assistant-gateway.fly.dev` (if the
domain is on Cloudflare, set the record to **DNS only**, grey cloud, so Fly can issue the
certificate). Then add `PUBLIC_URL = "https://gateway.example.com"` under `[env]` in `fly.toml`, update
the redirect URI on your Google OAuth client, and `fly deploy`. Assistants connected under
the old URL need to be added again.

## Check it end to end

```bash
go run ./cmd/smoke -url https://yourname-assistant-gateway.fly.dev -password '<admin password>'
```

This registers a throwaway client, approves it with the admin password and calls
`whoami`. It shows up on **Activity** like any other assistant; disconnect it from
**Home** afterwards.
