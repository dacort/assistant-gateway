---
layout: ../../layouts/Doc.astro
title: Policy
lede: Use policy.yaml to limit what assistants can read. The default profile allows all tools and applies filters to the results.
---

## Profiles

A profile is a set of rules. Each call picks one, in this order:

1. `client_profiles` by OAuth client ID
2. `user_profiles` by the gateway user's email
3. `client_profiles` by client name
4. `default_profile`

The first match wins. Assistants choose their own names, so use a client ID or
a user email for access restrictions. Profiles don't inherit rules from each other.

## Limit access to one account

Edit the existing `profiles.default` section in `policy.yaml`. Uncomment these two
lines and replace the example values. Keep the `tools`, `drop` and `redact` rules
already in the file.

```yaml
    github_owners: [yourname]
    google_accounts: [you@gmail.com]
```

If you omit these lists, assistants can use all connected Google accounts and
reach any repository the user's credentials allow. The gateway checks permissions
when a tool runs, so a tool can appear in `tools/list` and still be denied.

| Key | Effect |
|---|---|
| `tools.<name>.allow` | the tool may be called |
| `max_results` | caps list sizes, whatever the assistant asks for |
| `max_lookback_days` | mail and events older than this aren't searchable |
| `max_bytes` | per-tool response budget, overriding `max_response_bytes` |
| `github_owners` | GitHub tools only reach repos under these owners |
| `google_accounts` | which connected Google accounts this profile can use |
| `max_response_bytes` | per-call budget (default 24 KB); long text is shortened first, then trailing items dropped, with a note telling the assistant how to page |

## Drop rules

The snippets below illustrate individual rules. Keep the full defaults in your policy.

A drop rule removes whole items (mail threads, events) whose fields match a regex. The
assistant gets a count of what was withheld and why, never the content.

```yaml
    drop:
      - name: password_reset
        fields:
          subject: '(?i)(reset your password|password reset|account recovery)'
      - name: sign_in_code
        approvable: true
        fields:
          subject: '(?i)(verification code|sign[- ]?in code|security code|2fa)'
```

## Redact rules

The gateway checks each string against regular expressions and records matches in
the audit log. A secret in an unexpected format can still get through.

```yaml
    redact:
      - name: one_time_code
        approvable: true
        pattern: '(?i)\b(code|otp|pin|passcode)\b(\s*(is|:))?\s*\d{4,8}\b'
      - name: card_number
        pattern: '\b(?:\d[ -]?){13,19}\b'
        check: luhn                      # only mask numbers that pass the Luhn check
      - name: magic_link
        pattern: '(?i)https?://\S*(token|reset|verify|magic|login|auth)[=/]\S+'
```

## Approvable rules

`approvable: true` turns a hard block into a question. Lists show a stub (account, id,
sender, date) instead of hiding the item. When an assistant tries to read it, the gateway
asks the assistant's owner: through the assistant's own UI if it supports MCP URL
elicitation, otherwise with a link the assistant shows you. Approving releases that one
item to that one assistant for 10 minutes. Non-approvable rules, like magic links and card
numbers, still apply.

## Changing the policy

On Fly the policy is baked into the image: edit `policy.yaml`, commit, `fly deploy`. Your
policy's history is your git history. Elsewhere, point `POLICY_PATH` at the file and
restart.
