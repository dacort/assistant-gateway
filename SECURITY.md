# Security

## Reporting a problem

Please report security issues privately through GitHub: on this repository's
**Security** tab, choose **Report a vulnerability**. Don't open a public issue. I'll
reply as soon as I can; this is a personal project, so there's no fixed timeline.

## What the gateway is meant to protect

The gateway holds long-lived Google and GitHub credentials for a few people and
hands AI assistants a filtered, read-only view of that data. The things it tries to
guarantee:

- **Assistants never see upstream credentials.** They get the gateway's own OAuth
  tokens, stored only as SHA-256 hashes. Google refresh tokens and GitHub tokens are
  sealed with AES-GCM under `GATEWAY_ENCRYPTION_KEY`.
- **Nothing writes upstream.** Every tool is read-only. The gateway asks Google only
  for `gmail.readonly` and `calendar.events.readonly`, and only for the services each
  user picks when connecting an account. The GitHub App, if configured, has read-only
  repository permissions set on GitHub, so its tokens can't write whatever the gateway
  asks.
- **Policy runs before anything leaves.** Results pass through `policy.yaml`: whole
  items can be dropped (password resets, sign-in codes) and strings masked (one-time
  codes, card numbers, tokens, magic links). Tools a profile doesn't list are denied.
- **Every call is logged** in an append-only SQLite table, per user.
- **Users can't see each other's data.** Each user's assistants, connected accounts and
  audit log are theirs alone. The owner can invite and remove members but can't read
  their calls.

## What it doesn't protect against

- Someone with access to the host, the data volume and `GATEWAY_ENCRYPTION_KEY`.
- An assistant you connected and approved. It can read whatever the policy allows, and
  the provider behind it receives those results.
- Redaction misses. The masking rules are regular expressions; they catch common
  formats, not every secret that could be in an email.
- A gateway left without `ADMIN_PASSWORD` or `OWNER_EMAIL`. Then the first person to
  open `/setup` becomes the owner, so finish setup before sharing the URL.
