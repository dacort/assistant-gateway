---
name: gateway-mail
description: Find and read the owner's Gmail through the private assistant gateway without flooding context. Use when asked about email, inbox, messages, receipts, or what someone wrote.
---

# Mail through the gateway

The gateway's mail is read-only and filtered. Password resets are removed
before you see them; when a search left mail out, `_gateway.withheld` counts it
by rule (for example `{"password_reset": 1}`). Codes, card numbers and magic
links are masked as `[redacted:<rule>]`. Don't try to recover withheld or
redacted text by rephrasing searches; tell the user the gateway withheld it.

Sign-in codes and security alerts show up as stubs: `{"withheld": "<rule>",
"thread_id", "account", "from", "date"}` with no subject or body. Only read
one if the user needs it (say, they asked for a code). `read_thread` on it asks
the user for approval in one of these ways:
- Your app may show the user an approval link itself and retry the call when
  they're done.
- Or the result has `approval.url`: give the user that link, wait until they
  say they've approved, then repeat the exact same call.
- If the result says the owner declined, accept it and don't ask again.

An approval releases that one thread to you for 10 minutes.

## Workflow

1. **Search narrowly.** Call `search_mail` with Gmail query syntax and a small
   `limit` (5 to 10). Prefer `from:`, `subject:`, `after:`/`before:` over broad words.
   See [references/QUERIES.md](references/QUERIES.md) for patterns.
2. **Scan summaries.** Each result has `account`, `thread_id`, `from`, `subject`, `date`,
   `snippet`, `messages` and `link`. Decide which threads matter from these alone.
   Give the user `link` when they'll want to open the mail themselves.
3. **Preview the thread.** `read_thread(thread_id)` returns every message with a
   1,500-character body preview. `body_chars` is the full length.
4. **Read in full when the preview isn't enough.** Previews stop at 1,500
   characters, so compare with `body_chars`. `read_thread(thread_id, message_id)`
   returns that one message's full body, a page at a time: while the response has
   `next_offset`, call again with `offset=next_offset`. This is how you get the
   complete text of any message.
5. **More results.** If a response has `next_cursor`, pass it as `cursor` with the
   same query. Stop once you have enough to answer.

If a response contains `_gateway.truncated`, the gateway trimmed it to fit its
response budget. Narrow the query or use the paging arguments above.

**Several accounts.** The owner may have more than one Gmail account connected;
`whoami` lists them under `connectors.google.accounts` (address and name).
`search_mail` searches all of them, newest first, unless you pass `account` (for
"my work email", pass that address). Every result carries `account`; pass it to
`read_thread` too, though the gateway will look in each account if you don't. If one
account fails, its error is in `account_errors` and the rest still come back.

Attachments are listed by name only and can't be fetched.
