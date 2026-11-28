---
layout: ../../layouts/Doc.astro
title: Google Cloud setup
lede: The gateway reads Gmail and Calendar with an OAuth client that belongs to you, in your own Google Cloud project. Google only lets you script half of this; the other half is a few pages of clicks.
---

Like rclone's "make your own client ID", the point is that no third party's app ever
holds a grant to your mail. The client you create here is used only by your gateway.

You need: your gateway's public URL (`PUBLIC_URL`), and about 10 minutes.

## Create the project and enable the APIs (scriptable)

With the [gcloud CLI](https://cloud.google.com/sdk/docs/install):

```bash
gcloud auth login
PROJECT=assistant-gateway-$RANDOM          # must be globally unique
gcloud projects create "$PROJECT" --name="Assistant Gateway"
gcloud config set project "$PROJECT"
gcloud services enable gmail.googleapis.com calendar-json.googleapis.com
echo "https://console.cloud.google.com/auth/overview?project=$PROJECT"
```

No billing account is needed; both APIs are free at personal volumes.

Prefer clicking? [Create a project](https://console.cloud.google.com/projectcreate), then
enable the [Gmail API](https://console.cloud.google.com/apis/library/gmail.googleapis.com)
and the [Google Calendar API](https://console.cloud.google.com/apis/library/calendar-json.googleapis.com)
with that project selected.

## Configure the consent screen (console only)

Google doesn't offer a supported CLI or API for this part. Open the link the script
printed (or [Google Auth Platform](https://console.cloud.google.com/auth/overview)) and
click **Get started**.

1. **App information:** name it something you'll recognize on Google's consent page,
   such as "My assistant gateway". Support email: yours.
2. **Audience:** **External**. (Internal only exists for Google Workspace organizations,
   and only covers accounts in that organization.)
3. **Contact information:** your email. Agree to the policy and **Create**.

Then:

4. [**Data access**](https://console.cloud.google.com/auth/scopes) → **Add or remove
   scopes**. Paste these into "Manually add scopes" and save:

   ```
   https://www.googleapis.com/auth/gmail.readonly
   https://www.googleapis.com/auth/calendar.events.readonly
   ```

   (`openid`, `email` and `profile` are added automatically; the gateway uses them to
   learn which address it connected.) These are the most the gateway will ever ask for.
   Each person picks Gmail, Calendar or both when connecting, and the gateway requests
   only those.

5. [**Audience**](https://console.cloud.google.com/auth/audience) → **Test users** → add
   every Google address you'll connect.
6. [**Branding**](https://console.cloud.google.com/auth/branding): Google wants a home
   page, privacy policy and terms before you can publish (see the seven-day catch below). The
   gateway serves the last two itself:

   | Field | Value |
   |---|---|
   | Application home page | `https://gateway.example.com/` |
   | Privacy policy link | `https://gateway.example.com/privacy` |
   | Terms of service link | `https://gateway.example.com/terms` |
   | Authorized domains | your gateway's domain (`gateway.example.com`, or `<app-name>.fly.dev` without a custom domain) |

   Leave the logo empty: a logo needs Google's verification before it shows. The contact
   address on those pages is `CONTACT_EMAIL`, or `OWNER_EMAIL` if that's unset.

## Create the OAuth client (console only)

[**Clients**](https://console.cloud.google.com/auth/clients) → **Create client**:

- Application type: **Web application**
- Name: anything
- **Authorized redirect URIs**: exactly your `PUBLIC_URL` followed by
  `/admin/google/callback`. For example:

```
https://yourname-assistant-gateway.fly.dev/admin/google/callback
```

No trailing slash, `https`, and the same host assistants use. For local testing, add
`http://localhost:8080/admin/google/callback` as a second URI.

Copy the **Client ID** and **Client secret** (newer projects only show the secret once;
download the JSON if offered).

## Give them to the gateway

```bash
fly secrets set GOOGLE_CLIENT_ID=1234-abc.apps.googleusercontent.com GOOGLE_CLIENT_SECRET=GOCSPX-...
```

Or as environment variables anywhere else. `GATEWAY_ENCRYPTION_KEY` must also be set, since
the refresh tokens are stored sealed.

## Connect your accounts

Sign in, and on **Home** click **Connect Google** in the Connections panel. Pick what
assistants may read: Gmail, Calendar or both.

<figure>
  <img src="/screenshots/google-connect.png" alt="Connect Google page with Off and Read toggles for Gmail and Calendar" width="1200" />
  <figcaption>Connect Google: choose services before Google's consent screen</figcaption>
</figure>

**Continue to Google**. Google will warn that the app isn't verified: that's expected for
an app only you use. Choose **Continue** and approve. Google lets you untick a scope here;
if you do, Home shows "Calendar not allowed" (or Gmail) with an **Add Calendar** link to
grant it later. Repeat for each address; the first becomes the default.

<figure>
  <img src="/screenshots/account.png" alt="Home page with two assistants, two connected Google accounts and the GitHub token form" width="1200" />
  <figcaption>Home, with two Google accounts and two assistants</figcaption>
</figure>

## The seven-day catch

While the app's publishing status is **Testing**, Google expires refresh tokens after
seven days. When that happens (or you revoke access, or change your Google password),
Home flags the account with **Reconnect**, and assistants are told to send you there
instead of failing silently. To stop the weekly expiry, go to
[**Audience**](https://console.cloud.google.com/auth/audience) and click **Publish app**
(it needs the Branding fields above).

`gmail.readonly` is a restricted scope, so a published app would normally need Google's
verification. You don't need it for personal use: an unverified app works for its
owner's accounts, shows the "unverified" warning on the consent page, and is capped at
100 users. Reconnect each account once after publishing.

## Troubleshooting

| Error | Fix |
|---|---|
| `redirect_uri_mismatch` | The redirect URI on the client must match `PUBLIC_URL` + `/admin/google/callback` character for character. Changes can take a few minutes to apply. |
| `access_denied` / "has not completed the Google verification process" | Add the address under **Audience → Test users**, or publish the app. |
| `Gmail API has not been used in project … or it is disabled` | Enable the API in the same project the client belongs to. |
| Account shows **Reconnect** after a week | Still in Testing. Publish the app, then click **Reconnect**. |
| "Calendar not allowed" on Home | The scope was unticked on Google's screen. Click **Add Calendar**. |
| Can't publish: Branding incomplete | Fill in home page, `/privacy`, `/terms` and the authorized domain, with no logo. |

## Optional: Google's Workspace MCP servers

Google runs its own MCP servers for Gmail and Calendar. The gateway doesn't use them for
assistants yet, but the owner can try them with the tokens already stored, using
`assistant-gateway mcp-probe`, which prints tools and call outcomes, never content.
Enable the two APIs in the same project first:

```bash
gcloud services enable gmailmcp.googleapis.com calendarmcp.googleapis.com
fly ssh console -C "/assistant-gateway mcp-probe"
```

A 403 from the probe usually means these APIs aren't enabled in the project that owns
your OAuth client.
