---
layout: ../../layouts/Doc.astro
title: Deploy on Fly
lede: Run one Fly Machine with a 1 GB volume. Fly stops the machine when idle and starts it on the next request.
---

## Before you start

- A [Fly.io](https://fly.io) account and `flyctl` (`brew install flyctl`, then `fly auth login`).
- Run `git clone https://github.com/dacort/assistant-gateway` and `cd assistant-gateway`.
- Replace `yourname-assistant-gateway` throughout this page with your app name.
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
```

Generate two different secrets in your password manager and save them there.
Use at least 32 random characters for each. You’ll need the admin password at
`/setup` and the encryption key to recover stored connections from a backup.

In Bash, paste each saved value at its prompt. Input stays hidden.

```bash
read -rsp 'Admin password: ' admin && echo
read -rsp 'Encryption key: ' key && echo
fly secrets set ADMIN_PASSWORD="${admin:?missing password}" \
  GATEWAY_ENCRYPTION_KEY="${key:?missing key}"
unset admin key
```

## Deploy

```bash
fly deploy
curl https://yourname-assistant-gateway.fly.dev/healthz
```

Once `/healthz` prints `ok`, open the app's URL and finish `/setup` right away (the admin password makes you the
owner), then add a passkey.

> **Never scale past one machine.** State is SQLite on the volume. `fly.toml` already
> sets `auto_stop_machines = "stop"` and `min_machines_running = 0`; the first call after
> idle pays a one to two second cold start.

## Add Google and GitHub

Choose [Google](/docs/google/), [GitHub](/docs/github/) or both. Each guide ends
with the account connection on **Home**. Then [connect an assistant](/docs/connect/).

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
read -rsp 'Admin password: ' admin && echo
ADMIN_PASSWORD="$admin" go run ./cmd/smoke -url https://yourname-assistant-gateway.fly.dev
unset admin
```

This registers a throwaway client, approves it with the admin password and calls
`whoami`. Check for `[ok]` on that line. It shows up on **Activity** like any other assistant; disconnect it from
**Home** afterwards.
