---
layout: ../../layouts/Doc.astro
title: Run it locally
lede: Five minutes on your laptop to see the setup flow, connect an assistant over localhost, and read the audit log. No Google project needed yet.
---

## Requirements

- Go 1.26 or newer
- Optional: Node 22, for the browser test suite and the MCP Inspector

## Start the gateway

```bash
git clone https://github.com/dacort/assistant-gateway
cd assistant-gateway
ADMIN_PASSWORD=dev GATEWAY_ENCRYPTION_KEY=dev-only-key go run .
```

It listens on `:8080` and keeps its data in `./data`. With `GITHUB_TOKEN=$(gh auth token)`
added to that line, the GitHub tools work right away.

## Create the owner account

Open <http://localhost:8080/>. The first visit goes to `/setup`. Enter your email and the
admin password; whoever finishes this first is the owner.

<figure>
  <img src="/screenshots/setup.png" alt="The setup page with email and admin password fields and a Create owner account button" width="960" />
  <figcaption>/setup on a fresh gateway</figcaption>
</figure>

You land on the passkeys page. Add one now; after that, `/login` signs you in with it.

## Make some calls

The repo includes a small client that does what Claude does when it adds a connector:
discovery, client registration, consent, PKCE, then MCP calls.

```bash
go run ./cmd/smoke -url http://localhost:8080 -password dev \
  -calls '[{"name":"whoami"},{"name":"list_prs","args":{"repo":"dacort/assistant-gateway"}}]'
```

Then open **Your audit log** to see the calls it made.

> To poke at the tools by hand, run `npx @modelcontextprotocol/inspector`, pick
> "Streamable HTTP", paste `http://localhost:8080/mcp`, and use **Open Auth Settings →
> Quick OAuth Flow**.

## Run the test suite

```bash
go test ./...
e2e/run.sh
```

The browser suite starts real gateways against a fake Google, GitHub and mail server, so
it runs offline and never touches real accounts. The screenshots on this site come from
the same harness.
