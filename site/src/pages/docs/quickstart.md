---
layout: ../../layouts/Doc.astro
title: Run it locally
lede: Run a test client on your laptop and find its first call in Activity. You can leave Google and GitHub disconnected.
---

## Requirements

- Go 1.26 or newer
- Optional: Node 22, for the browser test suite and the MCP Inspector

## Start the gateway

```bash
git clone https://github.com/dacort/assistant-gateway
cd assistant-gateway
LISTEN_ADDR=127.0.0.1:8080 ADMIN_PASSWORD=dev go run .
```

Leave this terminal running. This example listens only on your computer and saves
state in `./data`. Use `dev` only for this local test.

## Create the owner account

Open <http://localhost:8080/>. The first visit goes to `/setup`. Enter your email and the
admin password; whoever finishes this first is the owner.

<figure>
  <img src="/screenshots/setup.png" alt="The setup page with email and admin password fields and a Create owner account button" width="1200" />
  <figcaption>/setup on a fresh gateway</figcaption>
</figure>

You land on the passkeys page. Add one now; after that, `/login` signs you in with it.

## Check the connection

In a second terminal, change to the same repository directory and run the bundled
test client. It registers as `smoke-test` and calls `whoami`.

```bash
go run ./cmd/smoke -url http://localhost:8080 -password dev
```

Look for `whoami` with `[ok]` in the output. A final `PASS` alone can still mean a
tool returned an error. In the browser, open **Activity** and find the `whoami`
entry. You can now disconnect `smoke-test` under **Home → Assistants**.

Claude and ChatGPT need a public HTTPS address. To use either, [deploy on Fly](/docs/deploy/)
or [choose another host](/docs/exposure/). Set a fresh password and encryption key there.

> To poke at the tools by hand, run `npx @modelcontextprotocol/inspector`, pick
> "Streamable HTTP", paste `http://localhost:8080/mcp`, and use **Open Auth Settings →
> Quick OAuth Flow**.

## Run the test suite

```bash
go test ./...
e2e/run.sh
```

The browser suite starts real gateways against a fake Google, GitHub and mail server, so
it uses test accounts. The first run downloads dependencies and Chromium. The screenshots on this site come from
the same harness.
