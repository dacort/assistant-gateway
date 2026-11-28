---
layout: ../../layouts/Doc.astro
title: GitHub
lede: Two ways in. Your own GitHub App lets each person connect with a click and pick repos on GitHub; a fine-grained token still works without one.
---

## Option A: your own GitHub App (recommended)

Nobody pastes a token. Tokens last 8 hours and refresh on their own, repos are picked
(and changed later) on GitHub's install screen, and the app's read-only permissions are a
ceiling GitHub enforces, whatever the gateway's code does. Each gateway needs its own app,
because the callback URL points at your gateway. About five minutes; no private key and
no webhook.

[**New GitHub App**](https://github.com/settings/apps/new) (or the same page under an
organization's settings):

| Field | Value |
|---|---|
| GitHub App name | anything unique, e.g. `yourname-assistant-gateway`. People see it when they authorize |
| Homepage URL | `https://gateway.example.com` |
| Callback URL | `https://gateway.example.com/account/github/callback` |
| Expire user authorization tokens | **On** (the default) |
| Request user authorization (OAuth) during installation | **Off** |
| Enable Device Flow | Off |
| Setup URL | `https://gateway.example.com/account` |
| Redirect on update | **On**, so people come back after changing repos |
| Webhook → Active | **Off** |

**Repository permissions**, all **Read-only**: Contents, Issues, Pull requests, and
Metadata (selected for you). Everything else stays **No access**.

**Where can it be installed?** **Only on this account** if you're the only user; **Any
account** if household members will connect their own GitHub. "Any account" doesn't list
the app anywhere; only people signed in to your gateway can connect it.

### Collect three values

From the app's **General** page:

- **Client ID** (starts with `Iv`; not the numeric App ID)
- **Client secrets → Generate a new client secret** (shown once)
- the **slug**: the last part of `https://github.com/apps/<slug>`

```bash
fly secrets set GITHUB_APP_CLIENT_ID='Iv23li...' \
  GITHUB_APP_CLIENT_SECRET='...' GITHUB_APP_SLUG='yourname-assistant-gateway'
```

With Docker, add the same three to `.env` and `docker compose up -d`.
`GATEWAY_ENCRYPTION_KEY` must be set, since tokens are stored sealed.

### Connect

On **Home**, the GitHub row now offers **Connect GitHub**.

<figure>
  <img src="/screenshots/github-connect.png" alt="Connect GitHub page explaining read-only access, with a Continue to GitHub button" width="1200" />
  <figcaption>Connect GitHub, before GitHub's authorize screen</figcaption>
</figure>

1. **Continue to GitHub**, then **Authorize** on GitHub.
2. If the app isn't installed on your account yet, GitHub shows its install page. Pick
   your account (or an organization), **All repositories** or **Only select
   repositories**, then **Install**. GitHub sends you back.

Home then lists each installation with **Change repos** (GitHub's settings for it) and
**Add account** to install on an organization too.

### What assistants can see

A repo is reachable only when the person can see it **and** the app is installed on it.
For a repo the app isn't on, GitHub answers "Not Found" and the gateway tells the
assistant to ask you to add it under **Change repos**. Public repos are readable either
way. `github_owners` in `policy.yaml` still narrows all of this.

### Expiry and disconnecting

Refresh tokens last six months from their last use. If GitHub stops accepting one
(revoked, or unused for six months), Home shows **Reconnect** and assistants are told
so. **Disconnect** deletes the token and revokes the authorization at GitHub; the
installation stays until you uninstall it under GitHub **Settings → Applications**.

## Option B: a fine-grained token

Open [New fine-grained token](https://github.com/settings/personal-access-tokens/new):
repository access to all or selected repos, and **Read-only** on Contents, Issues, Pull
requests and Metadata. Leave everything else at "No access". When it expires, GitHub
tools fail until you save a new one.

On **Home → Connections**, open **Use a personal access token instead**, paste it and
**Save token**. It's sealed with `GATEWAY_ENCRYPTION_KEY` and never shown again.

The owner can set `GITHUB_TOKEN` instead. That token is the owner's only, used while they
haven't connected their own GitHub; household members never read the owner's repos
through it. A connected app replaces a saved token for that person.

## Limit which owners are visible

```yaml
profiles:
  default:
    github_owners: [yourname, your-org]
```

Every GitHub tool is then restricted to repos under those users or organizations,
whatever the app or token can reach.
