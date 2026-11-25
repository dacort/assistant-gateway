# End-to-end tests

Regression tests from a user's point of view. Each test starts a real gateway, built
from your working tree, with its own data directory. It talks to a real Chromium,
with a virtual passkey authenticator, and to `fakeupstream`, a stand-in for Google,
GitHub and a mail server. Nothing touches real accounts, and the suite runs offline.

```bash
e2e/run.sh                              # all tests (first run installs Playwright + Chromium)
e2e/run.sh tests/household.spec.ts      # one file
e2e/run.sh -g "passkey"                 # tests whose title matches
HEADED=1 e2e/run.sh -g "invited"        # watch it in a browser window
cd e2e && npx playwright show-trace test-results/<test>/trace.zip   # step through a failure
```

You need Go and Node 22. A failing test attaches the gateway's log and a Playwright
trace. CI (`.github/workflows/test.yml`) runs `go test` and this suite on every PR.

## What's covered

| File | Flows |
|---|---|
| `setup.spec.ts` | first visit goes to `/setup`; owner by admin password, by emailed link to `OWNER_EMAIL`, or first-come when neither is set; setup happens once; passkey added, sign out, sign back in; admin password still signs the owner in |
| `signin.spec.ts` | email links work once; the form doesn't reveal who has an account; sign-in returns you to the page you wanted; sessions survive a restart |
| `assistant.spec.ts` | an assistant registers, the user approves in the browser, PKCE token, MCP calls; signed-out consent goes through sign-in and back; refresh tokens rotate; disconnecting cuts the assistant off; cross-site approval refused; policy drops sign-in-code mail (and says how many it withheld) and redacts card numbers and PINs, with redactions in the audit log; Gmail links; reading a long message whole by paging; owner's GitHub token versus their own saved token |
| `google.spec.ts` | several Google accounts: searching all of them, per-call `account`, reading a thread without naming its account, make default, disconnect; connected accounts survive a restart; an expired grant (`invalid_grant`) gives assistants a reconnect message, flags the account on `/account`, and Reconnect fixes it |
| `household.spec.ts` | invite by email, join, own passkey; members get 403 on the household page; members have their own Google data, policy profile (`user_profiles`), GitHub token and audit log, and the owner can't see a member's calls or assistants; nobody can approve an assistant someone else connected; removing a member signs them out and revokes their assistants; the owner can't be removed |
| `upgrade.spec.ts` | assistants approved before user accounts existed keep working through setup and become the owner's; approving a new assistant before setup goes through setup and back |

## How it fits together

- `lib/build.ts` builds `.bin/gateway` and `.bin/fakeupstream` once per run.
- `lib/gateway.ts` has the `gw` fixture: a fresh gateway and fake upstream per test,
  with `gw.mail(to)`, `gw.linkFrom(to)` for emailed links, and `gw.restart()`. Use
  `test.use({ gatewayEnv: { ADMIN_PASSWORD: undefined } })` to change configuration.
- `lib/assistant.ts` acts like Claude or ChatGPT adding the connector: `connect(page)`
  approves in the user's browser, then `ok('tool', args)` and `call(...)` make MCP calls.
- `lib/flows.ts` holds the steps a person takes: `setupOwner`, `addPasskey`,
  `signInWithEmail`, `invite`, `acceptInvite`, `connectGoogle`, and so on.
- `fakeupstream/` serves a few threads, events and PRs per account. Names in the data
  say which account or token answered, so tests can check routing. Google's consent page
  asks which address to sign in as (prefilled from `login_hint`). Access tokens for
  `expiring*` addresses are always stale, and `POST /_google/revoke?email=` makes Google
  refuse that address's refresh token until it's connected again. A GitHub token `ghp_e2e_<login>` belongs to `<login>`.
- The gateway reaches the fake through `FAKE_UPSTREAM_URL`, a test-only variable it logs
  a warning about. `policy.yaml` here is the test policy.

## Adding a test

Write it as the user would do it: go to a page, click by visible text, and check what's
on screen or what an assistant gets back. Put new steps in `lib/flows.ts` so other
tests can reuse them. If a change needs new upstream data, add it to `fakeupstream`.
When you fix a bug that a user could hit, add a test that would have caught it.
