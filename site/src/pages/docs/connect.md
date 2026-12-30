---
layout: ../../layouts/Doc.astro
title: Connect assistants
lede: Copy the MCP URL from Home → Assistants, then add it to Claude or ChatGPT.
---

The URL should look like `https://yourname-assistant-gateway.fly.dev/mcp`.
Paste it into the connector settings in your assistant. A cloud assistant can't
reach a gateway running only on your laptop.

## Review the connection

Sign in to your gateway when prompted. Check **Sends access to** before choosing
**Allow**: Claude uses `claude.ai` and ChatGPT uses `chatgpt.com`. An app on your own
computer shows `localhost` or `127.0.0.1`. The page warns about any other site, because
an assistant chooses its own name. If you didn't start the connection, choose **Deny**.

<figure>
  <img src="/screenshots/consent.png" alt="Consent page titled Connect Claude, with Allow and Deny buttons" width="1200" />
  <figcaption>/authorize, as Claude sees it</figcaption>
</figure>

The assistant belongs to whoever approves it. It gets that person's accounts and policy
profile, and its calls appear on that person's **Activity** page only.

## Claude

**Settings → Connectors → Add custom connector**. Paste the URL, then **Connect**, and
approve on the consent page. Claude on the web, desktop and mobile share the connector.

## ChatGPT

1. In ChatGPT, open **Plugins** and choose **+ → Add custom MCP server**.
2. Give it a name and description. Paste the full HTTPS URL ending in `/mcp`
   and choose **OAuth**.
3. Review the warning. Choose **Create as a plugin**, review the tools and
   install it. Approve the connection on your gateway when prompted.
4. In a new chat, type `@` and select the plugin.

If the option is missing, check your account and workspace permissions.
[OpenAI’s setup guide](https://developers.openai.com/plugins/deploy/connect-chatgpt)
covers the current steps.

## Anything else that speaks MCP

Look for Streamable HTTP, OAuth with dynamic client registration and PKCE in
your client's settings or documentation. Use the same MCP URL.

## Test the connection

Ask “Use the gateway’s `whoami` tool. Which accounts can you access?”
Check the answer against **Home** and look for `whoami` in **Activity**.
If an unexpected account appears, disconnect the assistant and [review your policy](/docs/policy/).

## Disconnecting

**Home → Assistants → Disconnect** revokes every token that assistant holds.
It has to be added and approved again to come back.

## Activity

Every call lands on **Activity**: when, which assistant, the tool and its arguments, and
what policy did (allowed, masked, withheld or denied), with a chart of calls over time.
Filter by assistant, result, time range or text, and **Export JSONL** to download the
filtered rows. Each person sees only their own assistants' calls.

<figure>
  <img src="/screenshots/audit.png" alt="Activity page listing whoami, search_mail, list_events and list_prs calls from Claude" width="1200" />
  <figcaption>Activity, after a few calls</figcaption>
</figure>
