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
   `message`, masked like a result and cut to 1,000 bytes.

So a call that was never acknowledged never ran, and one that was acknowledged but not
answered is reported to the assistant as "may or may not have finished". The gateway never
sends a call twice.

`read_note` pages by code point. Its result has `text`, plus `before` and `after`: how many
code points at each end of `text` lie outside the page asked for. Send a few hundred of each
where there are any. A `snippet` from `search_notes` can carry the same two counts. The gateway masks the whole text and then trims it, so a page boundary
can't cut a card number in two and hide it from the policy. Keep the page itself within
about 20 KB of JSON: over the tool's budget, the gateway shortens it.

`text` in the results of `list_chats` (under `last_message`), `read_chat` and `search_messages` works the
same way when a long message is cut. Their arguments can include `max_days`, the policy's
`max_lookback_days`; the Mac applies that or the user's own limit, whichever is shorter. The Mac
holds back sign-in codes itself: such a message has `withheld` and no `text`.

With several Macs connected, an assistant stays with the one it used last, for up to two
minutes after that one drops off.

## Events

`/mac/v1/events` with `{"events": [{"id", "time", "kind", "detail": {...}}]}` records things that
happen outside a tool result, such as a page the agent's browser opened, in the user's
Activity. `kind` is one of the `eventKinds` in `internal/mac/http.go`, and anything else is refused
with `400`. `detail` values are strings. Send a unique `id` with each event, so one that's sent
again after a lost answer is logged once. A batch may be up to 64 KB (`413` above that). Leave out query
strings and fragments of URLs, which often hold tokens.

## Unpair

`/mac/v1/unpair` with `{}` removes the Mac whose key it carries, and answers `204`.

Tools are defined in the gateway (`internal/tools/mac.go`), so a Mac can't add tools or change
their descriptions, and its results go through the same policy, size limits and log as any other.
