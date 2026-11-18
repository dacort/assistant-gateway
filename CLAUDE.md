# assistant-gateway

Privacy-first remote MCP server between cloud AI assistants (Claude, ChatGPT/Dots,
Meta Muse) and Damon's data. Assistants keep their own harnesses; the gateway holds
every upstream credential, filters results by policy, and logs every call.

Plan doc: https://claude.ai/artifact/WoYqsWQw6JBBcnsXUXseQi

## Layout

- `main.go`: config from env, wiring, HTTP mux.
- `internal/oauthserver`: built-in OAuth 2.1 AS. DCR (`/register`), auth code + PKCE S256
  (`/authorize`, `/token`), rotating refresh tokens. Consent needs a signed-in session
  (`internal/login`), or `ADMIN_PASSWORD` as a fallback.
  Tokens are stored as SHA-256 hashes in `/data/gateway.db`. The client ID becomes the
  `UserID` on the MCP request, which is how audit and policy tell clients apart.
- `internal/policy`: `policy.yaml` loader. Per-profile tool allow list, `max_results`,
  `max_lookback_days`, `github_owners`, `drop` rules (whole objects removed by field
  regex) and `redact` rules (regex masks on every string). Unlisted tools are denied.
- `internal/tools`: MCP tools. One wrapper (`add`) does caller lookup, policy check,
  call, `Profile.Apply`, audit. Tools are grouped by `Connector` (`google.go`,
  `github.go`); each registers its own tools and reports status for `whoami`. A new
  upstream source is a new connector. List results use `{"items": [...]}` so truncation and
  item counts work generically.
- Progressive loading (keeps assistants' context small): list tools page with
  `cursor`/`next_cursor` (Gmail/Calendar page tokens, GitHub page numbers);
  `read_thread` returns 1.5k-char previews unless `message_id` (+`offset`/`next_offset`);
  `read_pr` has no diffs, `read_pr_file` fetches one; `read_repo_file` returns 300-line
  windows (`start_line`/`next_start_line`). Last line of defence is `policy.Fit`: a
  per-call byte budget (`max_response_bytes`, per-tool `max_bytes`, default 24 KB) that
  shortens long strings, then drops trailing items, and adds a `_gateway` note.
- `internal/skills`: progressive disclosure per the MCP Skills Extension (SEP-2640,
  `io.modelcontextprotocol/skills`). Embedded skills under `files/<name>/` (SKILL.md +
  `references/`) are served as `skill://` resources; `skills/list` and `skills/get` are
  answered by `Catalog.Intercept` in front of the SDK because go-sdk v1.8.0 rejects
  unknown methods before middleware. Server `instructions` also point at the skill URIs
  for hosts without the extension. Long workflow guidance belongs in skills, not tool
  descriptions. Tool-level disclosure (lazy tool schemas) is still a WG topic, not spec.
- `internal/approval`: owner approvals for withheld items (in memory, 10-minute TTLs). Drop rules
  with `approvable: true` leave stubs in lists; reading the item opens a request keyed by
  client + `account:id`, and `/admin/approvals/{id}` approves or denies it. Approval lifts that
  rule plus approvable redactions for that client and item. Delivery in `tools/approval.go`:
  URL-mode elicitation as an input request (protocol >= 2026-07-28), else
  `URLElicitationRequiredError` + `elicitation/complete` on decision, else a result carrying
  `approval.url`. Form-mode elicitation is deliberately not used: the client would answer
  it, so a misbehaving client could approve itself. Each request elicits once; retries while
  pending get the link result.
- `internal/audit`: append-only SQLite (`/data/audit.db`); UPDATE/DELETE blocked by triggers.
- `internal/login`: owner sign-in. Passkeys (WebAuthn via go-webauthn, discoverable, one
  owner user handle) and one-time email links over SMTP to `OWNER_EMAIL` (POST to confirm,
  so mail scanners don't burn them; 15 min; 5 sends per 15 min). Sessions are 30-day
  cookies hashed in `/data/login.db`. `/login/password` trades the admin password (Basic)
  for a session, which is how you add the first passkey without email. Manage passkeys at
  `/admin/passkeys`.
- `internal/admin`: pages behind a session or Basic auth (redirects to `/login` once a
  passkey or email sign-in exists): `/admin` (clients, Google accounts, revoke),
  `/admin/audit?client=`, `/admin/google` (connect another account, or reconnect one),
  make-default and disconnect per account.
- `internal/google`: Gmail + Calendar over REST with `golang.org/x/oauth2`, one `Account` per
  connected Google account (identified by address; name via `openid email profile`, with the
  Gmail profile as fallback for older grants). Without `account`, `search_mail` and
  `list_events` fan out to every account the profile allows (`google_accounts`), split
  `limit`, merge by time, and page with a cursor of base64 JSON per-account page tokens; a
  failing account lands in `account_errors`. `read_thread`/`get_event` without `account` try
  each allowed account, default first (`google.IsNotFound`: 400/404). Disconnect revokes at
  Google. Imports at startup: `/data/google-token.enc` (single-account era, on first use)
  and `/data/google/*.enc` (the interim build deployed 2026-11-17), renamed `*.imported`.
- `internal/connections`: connected upstream accounts in `/data/connections.db`. Secrets are
  sealed by `internal/secrets` (AES-GCM, key from `GATEWAY_ENCRYPTION_KEY` via HKDF, key ID in
  each ciphertext, connection ID as associated data so a secret can't move between rows).
- `internal/github`: read-only REST client with a fine-grained PAT (`GITHUB_TOKEN`).
- `cmd/smoke`: end-to-end client (401 → discovery → DCR → consent → PKCE → MCP calls).

## Environment

| Var | Purpose |
|---|---|
| `ADMIN_PASSWORD` | fallback for consent and `/admin`; required unless email sign-in is set up |
| `OWNER_EMAIL` | address that gets sign-in links |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | mail server for sign-in links (port 587 STARTTLS by default, 465 implicit TLS) |
| `PUBLIC_URL` | external base URL, used as OAuth issuer and resource |
| `GATEWAY_ENCRYPTION_KEY` | seals connected-account tokens (required if Google set) |
| `GATEWAY_ENCRYPTION_KEY_PREVIOUS` | old key during rotation; startup re-seals everything, then remove it |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | Google OAuth web client; redirect `${PUBLIC_URL}/admin/google/callback` |
| `GITHUB_TOKEN` | fine-grained PAT, read-only |
| `DATA_DIR`, `POLICY_PATH`, `LISTEN_ADDR` | defaults `./data`, `policy.yaml`, `:8080` |

## Commands

```bash
go test ./...
ADMIN_PASSWORD=dev GITHUB_TOKEN=$(gh auth token) go run .
go run ./cmd/smoke -url http://localhost:8080 -password dev \
  -calls '[{"name":"list_prs","args":{"repo":"dacort/claude-os"}}]'
fly deploy
```

## Decisions

- Single Fly machine + SQLite on a volume. Never scale to 2 machines without moving state.
- Policy is baked into the image; changing it is a commit + `fly deploy`, so policy
  history lives in git.
- Read-only only. No tool writes upstream. Writes are V2 and need per-call approval.
- GitHub `read_file` is named `read_repo_file` so Drive's `read_file` (V2) can keep its name.
- 10 failed admin-password attempts in 15 min locks out password sign-in for everyone
  (single user, so that's a feature, not a bug). Passkeys and email links still work.
- WebAuthn's RP ID is `PUBLIC_URL`'s host, so changing the domain invalidates passkeys.

## Next steps

- V1 remaining: deploy, connect Google, add as connector in Claude and ChatGPT, watch audit.
- V2: Drive (`search_files`, `read_file` text export), browser adapter (LinkedIn,
  read-only, allowlisted), approval flow for writes (reuse `internal/approval`), daily digest of unusual calls.
- V3/V4: local agent on goat reached by outbound tunnel.
- Self-host and multi-user plan: https://claude.ai/artifact/SDiGziqAqhQyJSgzzUuLzi. Phase 1
  (connectors, connected accounts, multiple Gmail accounts) is done, plus passkey and
  email sign-in; GitHub App instead of the PAT is still open.
- Open: per-assistant policy profiles (`client_profiles` already supported); Litestream to S3.
