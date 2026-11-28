# Connect GitHub with your own GitHub App

The gateway can reach GitHub two ways:

- **A GitHub App (recommended).** Each person clicks **Connect GitHub** on their account
  page, authorizes the app on GitHub, and installs it on the repositories assistants may
  see. Nobody pastes a token, tokens expire after 8 hours and refresh on their own, and
  repos are picked (and changed later) on GitHub's own install screen.
- **A fine-grained personal access token**, pasted on the account page or set as
  `GITHUB_TOKEN` for the owner. This still works, with or without an app.

Each gateway needs its own app, because the app's callback URL points at your gateway.
It takes about five minutes and needs no private key and no webhook.

## 1. Create the app

On GitHub, open **Settings → Developer settings → GitHub Apps → New GitHub App**
([direct link](https://github.com/settings/apps/new)). To create it under an
organization instead, use that organization's settings.

Fill in:

| Field | Value |
|---|---|
| GitHub App name | Anything unique on GitHub, for example `yourname-assistant-gateway`. People see it when they authorize and install |
| Homepage URL | Your gateway's address, for example `https://gateway.example.com` |
| Callback URL | `https://gateway.example.com/account/github/callback` |
| Expire user authorization tokens | **On** (the default) |
| Request user authorization (OAuth) during installation | **Off** |
| Enable Device Flow | Off |
| Setup URL | `https://gateway.example.com/account` |
| Redirect on update | **On**, so people come back to the gateway after changing repos |
| Webhook → Active | **Off** (the gateway doesn't use webhooks) |

**Permissions → Repository permissions**, all **Read-only**:

- Contents
- Issues
- Pull requests
- Metadata (GitHub selects this one for you)

Leave every other repository, organization and account permission at **No access**.
The app's permissions are the ceiling for what the gateway can ever do with it, so
read-only here means read-only for good, whatever the gateway's code does.

**Where can this GitHub App be installed?**

- **Only on this account** if you're the only person using the gateway.
- **Any account** if household members will connect their own GitHub. This doesn't list
  the app anywhere; people still need its link, and only people signed in to your
  gateway can connect it.

Click **Create GitHub App**.

## 2. Collect three values

On the app's settings page (**General**):

- **Client ID**, near the top (it starts with `Iv`). This is not the numeric App ID.
- **Client secrets → Generate a new client secret.** Copy it now; GitHub shows it once.
- The app's **slug**: the last part of its public page, `https://github.com/apps/<slug>`.
  It's the app name in lower case with spaces turned into hyphens.

You don't need to generate a private key.

## 3. Give them to the gateway

On Fly.io:

```bash
fly secrets set \
  GITHUB_APP_CLIENT_ID='Iv23li...' \
  GITHUB_APP_CLIENT_SECRET='...' \
  GITHUB_APP_SLUG='yourname-assistant-gateway'
```

Setting secrets restarts the app. With Docker, add the same three lines to `.env` and run
`docker compose up -d`.

`GATEWAY_ENCRYPTION_KEY` must be set too, because the gateway stores each person's
GitHub token sealed, like Google's.

## 4. Connect

Open **Your account**. The GitHub row now has **Connect GitHub**:

1. The gateway shows what read access covers. Click **Continue to GitHub**.
2. GitHub asks you to authorize the app. Click **Authorize**.
3. If the app isn't installed on your account yet, GitHub opens its install page next.
   Pick your account (or an organization you own) and either **All repositories** or
   **Only select repositories**, then **Install**. GitHub returns you to the gateway.

The account page then lists where the app is installed, with a **Change repos** link
to GitHub's settings for each installation, and **Add account** for installing it on
an organization too.

A connected GitHub App replaces a saved token for that person. `GITHUB_TOKEN`, if set, is
used for the owner only while they haven't connected their own GitHub.

## What assistants can see

A GitHub App's user token reaches a repository only when **both** the person can see
it **and** the app is installed on it. If an assistant asks for a repository the app
isn't installed on, GitHub answers "Not Found", and the gateway adds a note telling the
assistant to ask you to add it under **Change repos**. Public repositories are readable
either way, as on github.com. `github_owners` in `policy.yaml` still narrows all of this.

## Expiry and disconnecting

Access tokens last 8 hours and the gateway refreshes them as needed. The refresh token
lasts 6 months from its last use, so a connection used at least twice a year never
expires. If GitHub stops accepting it (the person revoked the app, or it went unused for
6 months), the account page shows **Reconnect GitHub** and assistants get a message
saying so.

**Disconnect** on the account page deletes the token from the gateway and revokes the
app's authorization at GitHub. The installation stays until you uninstall it under
GitHub **Settings → Applications → Installed GitHub Apps**.

## Writes

The app is read-only, and so are the gateway's GitHub tools. When writes come (for
example commenting on a pull request, with your OK each time), they'll need a new
permission on the app, which each installation approves on GitHub before it applies.
