---
layout: ../../layouts/Doc.astro
title: Connect assistants
lede: Each assistant adds the gateway as a custom connector, registers itself, and asks you to approve it on the gateway's own consent page.
---

Your connector URL is `PUBLIC_URL` followed by `/mcp`, for example
`https://yourname-assistant-gateway.fly.dev/mcp`.

## The consent page

Whatever the assistant, the last step is the same: a page from your gateway asking
whether to let it in. If you aren't signed in, it asks you to sign in first and then
comes back here.

<figure>
  <img src="/screenshots/consent.png" alt="Consent page titled Connect Claude, with Allow and Deny buttons" width="960" />
  <figcaption>/authorize, as Claude sees it</figcaption>
</figure>

The assistant belongs to whoever approves it. It gets that person's accounts and policy
profile, and its calls appear in that person's audit log only.

## Claude

**Settings → Connectors → Add custom connector**. Paste the URL, then **Connect**, and
approve on the consent page. Claude on the web, desktop and mobile share the connector.

## ChatGPT

**Settings → Apps & Connectors → Advanced settings** and turn on **Developer mode**. Then
**Create**: give it a name, paste the URL, choose **OAuth** for authentication, and
**Create**. Approve on the consent page.

## Anything else that speaks MCP

Any client that supports remote MCP servers over streamable HTTP with OAuth (dynamic
client registration, PKCE) will work: give it the URL. Some assistants can be asked in
chat to connect to an MCP URL.

## Disconnecting

**Your account → Your assistants → Disconnect** revokes every token that assistant holds.
It has to be added and approved again to come back.

<figure>
  <img src="/screenshots/audit.png" alt="Audit log listing whoami, search_mail, list_events and list_prs calls from Claude" width="960" />
  <figcaption>/account/audit after a few calls</figcaption>
</figure>
