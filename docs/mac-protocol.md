# How a Mac talks to the gateway

The Mac app makes every connection; the gateway never dials in. All requests are
`POST` with JSON bodies. Everything but pairing carries `Authorization: Bearer <key>`,
and a `401` means the Mac has been removed and must be paired again. The gateway side
is `internal/mac`; `e2e/lib/mac.ts` is a small working client.

## Pair

`/mac/v1/pair` with `{"code": "ABCDE-FGHJK", "name": "Studio Mac"}` returns
`{"id", "name", "key"}`. The user creates the code at `/account/mac`; it works once, for
10 minutes. The gateway stores only a hash of the key, so the app keeps it in the Keychain.

## Connect

`/mac/v1/connect` with `{"version": "1.0", "tools": ["search_notes", "read_note"]}` answers
with a stream that stays open, one JSON object per line:

| Line | Meaning |
|---|---|
| `{"type":"hello","name":"Studio Mac"}` | connected |
| `{"type":"ping"}` | every 20 seconds; reconnect if two are missed |
| `{"type":"call","id","tool","args","caller":{"client_id","name"}}` | run a tool |
| `{"type":"cancel","id"}` | nobody is waiting for this call any more; stop if you can |

`tools` lists what the user has turned on. When that changes, connect again: a new
connection from the same Mac replaces the old one.

## Reply

`/mac/v1/replies` takes one of these per request, up to 4 MB:

1. `{"id", "ack": true}` first, within 10 seconds. **Run the call only if this returns `204`.**
   `410` means it's no longer wanted, for example because the Mac was asleep.
2. Then `{"id", "result": {...}}` or `{"id", "error": {"code", "message"}}`, within 60 seconds of
   the call. Results are JSON objects, with lists as `{"items": [...]}`. The assistant sees
   `message`.

So a call that was never acknowledged never ran, and one that was acknowledged but not
answered is reported to the assistant as "may or may not have finished". The gateway never
sends a call twice.

## Events

`/mac/v1/events` with `{"events": [{"time", "kind", "detail": {...}}]}` records things that
happen outside a tool result, such as a page the agent's browser opened, in the user's
Activity. `kind` is lowercase with underscores and `detail` values are strings. Leave out query
strings and fragments of URLs, which often hold tokens.

Tools are defined in the gateway (`internal/tools/mac.go`), so a Mac can't add tools or change
their descriptions, and its results go through the same policy, size limits and log as any other.
