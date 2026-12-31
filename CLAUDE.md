# assistant-gateway

Privacy-first remote MCP server between cloud AI assistants (Claude, ChatGPT and
others) and the owner's data, plus invited household members' own data. Assistants keep
their own harnesses; the gateway holds every upstream credential, filters results by
policy, and logs every call. User-facing docs are in README.md; this file is for working
on the code.

## Layout

- `main.go`: config from env, wiring, HTTP mux.
- `internal/oauthserver`: built-in OAuth 2.1 AS. DCR (`/register`), auth code + PKCE S256
  (`/authorize`, `/token`), rotating refresh tokens. Consent needs a signed-in session
  (`internal/login`), or `ADMIN_PASSWORD` (approves as the owner).
  Tokens are stored as SHA-256 hashes in `/data/gateway.db`. A client belongs to the first
  user who approves it. Client names are self-chosen, so the consent page shows the redirect
  host and warns unless it's in `assistantHosts` or loopback; malformed requests redirect
  back only for approved clients. On the MCP request `TokenInfo.UserID` is the gateway user and
  `Extra` has `client_id`, `client_name`, `user_email`; tokens of removed users fail.
- `internal/mcphttp`: `/mcp` transport. Requests with `MCP-Protocol-Version` >= 2026-07-28
  go to a stateless handler (go-sdk only serves that protocol statelessly); everything else
  goes to a stateful one, because older clients' elicitation capabilities and the
  `elicitation/complete` GET stream live in the session.
- `internal/policy`: `policy.yaml` loader. Profile by `client_profiles` client ID, then
  `user_profiles` (email), then `client_profiles` client name (self-chosen, so never a
  restriction), then default. Per-profile tool allow list, `max_results`,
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
  shortens long strings, then drops trailing items, and adds a `_gateway` note. Items removed
  by `drop` rules are counted in `_gateway.withheld` (rule → count, no content). Mail results
  carry a Gmail `link` (`authuser=<account>#all/<thread_id>`).
- `internal/skills`: progressive disclosure per the MCP Skills Extension (SEP-2640,
  `io.modelcontextprotocol/skills`). Embedded skills under `files/<name>/` (SKILL.md +
  `references/`) are served as `skill://` resources; `skills/list` and `skills/get` are
  answered by `Catalog.Intercept` in front of the SDK because go-sdk v1.8.0 rejects
  unknown methods before middleware. Server `instructions` also point at the skill URIs
  for hosts without the extension. Long workflow guidance belongs in skills, not tool
  descriptions. Tool-level disclosure (lazy tool schemas) is still a WG topic, not spec.
- `internal/approval`: owner approvals for withheld items, in `/data/approvals.db` (10-minute TTLs,
  so a deploy or an idle stop keeps live requests and grants; expired rows are swept every minute
  with `secure_delete` on and the WAL emptied after; a removed user's rows go with them). Drop rules
  with `approvable: true` leave stubs in lists; reading the item opens a request keyed by
  client + `account:id` and records the user who owns the assistant. `/account/approvals/{id}`
  approves or denies it, for that user only (the owner also decides pre-setup requests).
  Pending requests are listed on `/account`. Approval lifts that
  rule plus approvable redactions for that client and item until it expires (not once: paging
  and client retries are separate reads; `uses` counts them), and only for rules today's policy
  still lifts. Decision hooks stay in memory.
  Delivery in `tools/approval.go`:
  URL-mode elicitation as an input request (protocol >= 2026-07-28), else
  `URLElicitationRequiredError` + `elicitation/complete` on decision, else a result carrying
  `approval.url`. Form-mode elicitation is deliberately not used: the client would answer
  it, so a misbehaving client could approve itself. Each request elicits once; retries while
  pending get the link result.
- `internal/audit`: append-only SQLite (`/data/audit.db`); UPDATE/DELETE blocked by triggers.
  Rows carry `user_id`; `Filter{Users}` scopes reads (nil = everyone, owner gets `[id, ""]`).
  `Filter` also takes `Search`, `Result` (allowed/changed/held/denied, see `ResultOf`) and
  `Since`; `Histogram` feeds the Activity chart. The page itself is `admin/activity.go`
  (filters are GET params shared with `/account/audit/export`, JSONL); policy limits shown
  there come from today's `policy.yaml`, not the policy at call time.
- `internal/login`: users and sign-in, in `/data/login.db`. The first to finish `/setup`
  is the owner (admin password if set, else an email link to `OWNER_EMAIL` if SMTP, else
  open); the owner invites members at `/account/household` (7-day one-time links). Passkeys
  (WebAuthn via go-webauthn, discoverable, per-user handle; the owner keeps the legacy
  handle) and one-time email links to any user (POST to confirm, so mail scanners don't
  burn them; 15 min; 5 sends per 15 min). Sessions are 30-day cookies, hashed.
  `/login/password` trades the admin password (Basic) for an owner session. Passkeys at
  `/account/passkeys`. `OnRemoveUser`/`OnOwnerCreated` hooks are wired in `main.go`.
- `internal/admin`: `Member` and `Owner` middleware (session, or Basic admin password as
  the owner; Origin checked on POST). Pages: `/account` (own assistants, Google accounts,
  GitHub token, pending approvals), `/account/audit`, `/account/google`, and the Google
  callback at `/admin/google/callback` (the only `/admin` path left, because it's
  registered with Google). There is no everyone-view: no user, the owner included, sees
  another's assistants or calls, since audit args hold things like mail searches. The
  owner's only extra page is `/account/household` (members, invites).
- `internal/google`: Gmail + Calendar over REST with `golang.org/x/oauth2`, one `Account` per
  connected Google account (identified by address; name via `openid email profile`, with the
  Gmail profile as fallback for older grants). Without `account`, `search_mail` and
  `list_events` fan out to every account the profile allows (`google_accounts`), split
  `limit`, merge by time, and page with a cursor of base64 JSON per-account page tokens; a
  failing account lands in `account_errors`. `read_thread`/`get_event` without `account` try
  each allowed account, default first (`google.IsNotFound`: 400/404). Disconnect revokes at
  Google. When Google refuses a refresh token (`invalid_grant`: Testing-mode 7-day expiry,
  revoked, password change) the connection is marked `needs_reconnect`, calls fail fast with
  `google.ReconnectError` (a message for the assistant naming `/account`), whoami shows
  `needs_reconnect`, and `/account` offers Reconnect (`/account/google?account=` sets
  `login_hint`). Connecting the account again clears the mark.
  Services (`services.go`): users pick Gmail and/or Calendar on `/account/google` (the
  "google" page) and the gateway asks only for those read scopes, with
  `include_granted_scopes`. Google lets users untick scopes, so `Granted(scopes)` decides
  what an account can serve; `connections.requested` records what was asked, and `/account`
  shows "<Service> not allowed" plus an "Add <Service>" link (`?account=&services=`).
  `Account.Need` fails fast with `ScopeError`; fan-outs skip such accounts and report them in
  `account_errors` as `scope_not_granted`; whoami lists `access`/`not_allowed`.
- `internal/connections`: connected upstream accounts in `/data/connections.db`, per
  `user_id` (Google accounts, GitHub tokens). Secrets are
  sealed by `internal/secrets` (AES-GCM, key from `GATEWAY_ENCRYPTION_KEY` via HKDF, key ID in
  each ciphertext, connection ID as associated data so a secret can't move between rows).
- `internal/github`: read-only REST client. `Accounts` gives each user a client from their
  one GitHub connection: a GitHub App user token (`app.go`; `Scopes = "app"`, `Requested` =
  access level, only `read` so far) or a fine-grained PAT; `GITHUB_TOKEN` is the owner's only.
  The App flow is user-to-server only (client ID + secret + slug; no private key, no
  webhook): `/account/github` explains the level, the callback at `/account/github/callback`
  stores the token and sends users to the App's install page if it isn't installed anywhere.
  Installations decide which repos are visible; `/account` lists them (`GET
  /user/installations`) with GitHub's "Change repos" link. Tokens last 8h and refresh under
  `Accounts.mu` (GitHub rotates refresh tokens); `bad_refresh_token` or a 401 marks
  `needs_reconnect` and calls fail with `github.ReconnectError`. App-token 404s carry a hint
  to add the repo. Disconnect revokes the grant (`DELETE /applications/{client_id}/grant`).
  Self-hosting steps: `docs/github-app.md`.
- `internal/mac`: users' own Macs. The Mac app dials out and holds `POST /mac/v1/connect`
  open; calls go down it as JSON lines and answers come back on `/mac/v1/replies`
  (`docs/mac-protocol.md`). `Hub.Call` picks the user's connected Mac offering the tool.
  A Mac must ack a call before running it, so an unacked call never ran and anything later
  is reported as outcome unknown; never retry one. An assistant sticks to the Mac it used last
  (`Hub.pick`). Error text from a Mac is masked and capped, and its events are limited to `eventKinds`. Paired at `/account/mac` with a one-time
  code; keys and codes are hashed in `/data/macs.db`. Mac tools are defined in
  `tools/mac.go`, never by the Mac. The browser's are in `tools/browser.go` and carry their own
  annotations (`addAnnotated`), because hosts ask before calls that aren't read-only; its rules
  about purchases, password fields and local addresses are enforced on the Mac, by
  `mac/BrowserKit`. An open stream keeps a Fly machine from stopping.
- `internal/web`: renders every HTML page through a theme (see `docs/themes.md`). Templates
  are embedded under `themes/base/`; `views.go` is the typed data contract themes are
  written against (`Page` + one view per page), so add fields there rather than passing maps.
  Themes from `GATEWAY_THEME_DIR` stack on base via `extends`; `consent` and `approval`
  bodies are always base's. Callers set security headers before `Render`. Base is the
  "Gateway Plain" design system (https://claude.ai/artifact/6zSimoKau26GmpG7SWRtVQ): keep its
  tokens and voice rules in step with `themes/base/static/theme.css`.
- `assistant-gateway mcp-probe` (`mcpprobe.go`, `google/mcpprobe.go`): operator spike for the
  move to Google's Workspace MCP servers. Uses each stored Google token against the Gmail and
  Calendar MCP servers and prints tools, argument names and call outcomes, never content.
  Run on the deployment: `fly ssh console -C "/assistant-gateway mcp-probe"`. `/mcp/v1self` (default)
  returns only what needs no approval (Gmail search results come back as `omittedContent`
  `DATA_PROTECTION_POLICY`); `-approve` uses `/mcp/v1`, declares form elicitation and answers
  Google's approval forms at the terminal (`fly ssh console --pty -C ".../mcp-probe -approve"`).
  Google sends JSON-RPC results under 4xx statuses (403 when an MCP API isn't enabled in the
  GCP project, 400 for tool errors).
- `cmd/smoke`: end-to-end client (401 → discovery → DCR → consent → PKCE → MCP calls).
- `e2e/`: Playwright regression suite (see `e2e/README.md`). Per-test gateway + `fakeupstream`
  (Google, GitHub, SMTP) via `FAKE_UPSTREAM_URL`; virtual passkeys. Add a test for any
  user-visible change or bug fix; `lib/flows.ts` has reusable user steps.
- `site/`: landing page and manual (Astro, Cloudflare Workers static assets at
  assistant-gateway.1dot21.com). Screenshots are generated by `e2e/screenshots/` against
  the fake upstreams; rerun `npm run screenshots` in `site/` after a UI change. Docs that
  describe setup, env vars or routes must change with the code; `site/scripts/check-docs.mjs`
  (CI) fails on undocumented env vars or stale routes and warns on PRs that skip `site/`.

## Environment

| Var | Purpose |
|---|---|
| `ADMIN_PASSWORD` | protects `/setup`; afterwards the owner's fallback sign-in. Without it and without email, setup is open to the first visitor |
| `OWNER_EMAIL` | if set, only this address can finish `/setup` |
| `CONTACT_EMAIL` | contact on the public `/privacy` and `/terms` pages (for Google's Branding settings); defaults to `OWNER_EMAIL` |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | mail server for sign-in links (port 587 STARTTLS by default, 465 implicit TLS) |
| `PUBLIC_URL` | external base URL, used as OAuth issuer and resource |
| `GATEWAY_ENCRYPTION_KEY` | seals connected-account tokens (required for Google, and for users to save GitHub tokens) |
| `GATEWAY_ENCRYPTION_KEY_PREVIOUS` | old key during rotation; startup re-seals everything, then remove it |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | Google OAuth web client; redirect `${PUBLIC_URL}/admin/google/callback` |
| `GITHUB_APP_CLIENT_ID` / `GITHUB_APP_CLIENT_SECRET` / `GITHUB_APP_SLUG` | GitHub App for one-click GitHub; callback `${PUBLIC_URL}/account/github/callback`, Setup URL `${PUBLIC_URL}/account` (see `docs/github-app.md`) |
| `GITHUB_TOKEN` | the owner's fine-grained PAT, read-only (users can also save their own) |
| `GATEWAY_THEME`, `GATEWAY_THEME_DIR`, `GATEWAY_THEME_DEV` | UI theme name, folder of user themes, live reload + `?view=json` (see `docs/themes.md`) |
| `DATA_DIR`, `POLICY_PATH`, `LISTEN_ADDR` | defaults `./data`, `policy.yaml`, `:8080` |
| `FLY_APP_NAME` | set by Fly.io; `PUBLIC_URL` then defaults to `https://<app>.fly.dev` |

## Commands

```bash
go test ./...
e2e/run.sh                      # browser end-to-end suite, ~20s
ADMIN_PASSWORD=dev GITHUB_TOKEN=$(gh auth token) go run .
go run ./cmd/smoke -url http://localhost:8080 -password dev \
  -calls '[{"name":"list_prs","args":{"repo":"owner/repo"}}]'
fly deploy                      # or merge to main; CI deploys when FLY_APP is set
```

## Decisions

- One machine + SQLite on a volume. Never scale to 2 machines without moving state.
- Policy is baked into the image (Docker Compose mounts it instead); on Fly, changing it
  is a commit + `fly deploy`, so policy history lives in git.
- Connectors are read-only: no tool writes to Google, GitHub or Notes. Writes are V2 and need
  per-call approval. The one exception is the agent's browser, which can click and type on
  websites (adding to a cart, say) once the user turns it on in the Mac app. Signing in,
  buying, sending, posting, deleting, transferring and booking are the user's, by handoff
  (`mac/BrowserKit` refuses them; telling them apart is best effort).
- The browser could carry private data out in an address or typed text. `tools/browserguard.go`
  asks the user (reusing `internal/approval`) only when an assistant that read something private in
  the last 24 hours writes an address or text for a site outside `knownsites.txt` and the user's own
  list, or opens a link from mail or an invitation. Clicks aren't checked, since the page wrote them.
  Sites that let one visitor collect what another sends don't belong in `knownsites.txt`.
- Audit rows can't be deleted, so arguments that can hold secrets implement `forAudit`
  (`tools.go`): typed text is logged as a length, addresses without query or fragment.
- GitHub `read_file` is named `read_repo_file` so Drive's `read_file` (V2) can keep its name.
- 10 failed admin-password attempts in 15 min locks out password sign-in for everyone
  (single user, so that's a feature, not a bug). Passkeys and email links still work.
- WebAuthn's RP ID is `PUBLIC_URL`'s host, so changing the domain invalidates passkeys.
- Household, not SaaS: one owner (first to set up) and invited members. `user_id = ''` is
  data from before users existed and means the owner; before setup the gateway runs
  single-owner exactly as before, so upgrades don't break connected assistants.
- tools/list is the same for everyone; policy denies per call.

## Next steps

- V2: Drive (`search_files`, `read_file` text export), approval flow for writes (reuse `internal/approval`), daily digest of unusual calls.
- Mac app (`mac/`, in progress): Notes, the agent's browser, then iMessage.
- Open: per-assistant policy profiles (`client_profiles` already supported); Litestream to S3.
