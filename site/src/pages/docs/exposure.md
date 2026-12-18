---
layout: ../../layouts/Doc.astro
title: Other hosting
lede: Run the gateway behind a public HTTPS address. Choose one of the proxy or tunnel options below.
---

Set `ADMIN_PASSWORD` and `GATEWAY_ENCRYPTION_KEY` before exposing the server.
Save both in a password manager. Without setup protection, a visitor could claim
the owner account.

## Requirements for any setup

1. **HTTPS on a public hostname.** Claude and ChatGPT connect from their own servers, so
   the URL must be reachable from the internet. Localhost and tailnet-only addresses
   won't work.
2. **`PUBLIC_URL` is exactly that URL**, scheme and host, no trailing path. It is the OAuth
   issuer, the resource assistants are granted, the passkey domain, and the base of the
   Google redirect URI.
3. **Proxy the whole host.** The gateway handles sign-in. An extra login page in
   front of it can break discovery, consent and callbacks such as
   `/admin/google/callback` and `/account/github/callback`.
4. **Don't buffer responses.** MCP uses streamable HTTP, which can answer with a
   server-sent event stream.
5. **Persist the data directory** (`DATA_DIR`, `/data` in the container). It holds the
   SQLite databases and sealed tokens.

## Run it with Docker Compose

From a clone of the repo:

```bash
cp .env.example .env    # fill in PUBLIC_URL, both secrets, and Google credentials if needed
docker compose up -d
```

`compose.yaml` builds the image, keeps data in a Docker volume, mounts your
`policy.yaml` read-only, and listens on `127.0.0.1:8080` only. One of the options below
provides the public HTTPS front. To upgrade: `git pull && docker compose up -d --build`;
database changes apply at startup.

Without Docker, `go build` and run the binary with the same environment variables; it
keeps data in `./data` unless you set `DATA_DIR`.

## Cloudflare Tunnel

Good for a home server: no open ports, your own domain, free. The domain must be on
Cloudflare.

```bash
cloudflared tunnel login
cloudflared tunnel create assistant-gateway
cloudflared tunnel route dns assistant-gateway gateway.example.com
```

`~/.cloudflared/config.yml`:

```yaml
tunnel: assistant-gateway
credentials-file: /home/you/.cloudflared/<tunnel-id>.json
ingress:
  - hostname: gateway.example.com
    service: http://localhost:8080
  - service: http_status:404
```

```bash
cloudflared tunnel run assistant-gateway      # or: sudo cloudflared service install
```

Set `PUBLIC_URL=https://gateway.example.com`. If you use Cloudflare Access elsewhere on
the domain, make sure no Access application covers this hostname.

## Tailscale Funnel

Good if the machine is already on your tailnet and you don't want to own a domain. The
URL is `https://<machine>.<tailnet>.ts.net`. Funnel must be allowed in your tailnet
policy (the CLI prompts with a link the first time).

```bash
tailscale funnel --bg 8080
tailscale funnel status
```

Set `PUBLIC_URL=https://<machine>.<tailnet>.ts.net`. Use `funnel`, not `serve`: `serve` is
tailnet-only, and the assistants' servers aren't on your tailnet.

## Caddy (VPS with a public IP)

```
gateway.example.com {
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
```

Caddy gets the certificate itself. `flush_interval -1` sends streamed responses
straight through.

## nginx

```nginx
server {
    listen 443 ssl;
    server_name gateway.example.com;
    # ssl_certificate ... (certbot or similar)

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_read_timeout 300s;
    }
}
```

## Check it

From a machine outside your network:

```bash
curl https://gateway.example.com/healthz
curl https://gateway.example.com/.well-known/oauth-authorization-server
```

The second should print JSON whose `issuer` is your `PUBLIC_URL`. If it shows
`http://localhost:8080`, `PUBLIC_URL` isn't set.
