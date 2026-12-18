---
layout: ../../layouts/Doc.astro
title: Policy
lede: policy.yaml decides what every assistant may call and what it never sees. It runs on every result before anything leaves the gateway.
---

## Profiles

A profile is a set of rules. Each call picks one, in this order:

1. `client_profiles` by OAuth client ID
2. `user_profiles` by the gateway user's email (`partner@example.com: household`)
3. `client_profiles` by client name (`"ChatGPT": strict`)
4. `default_profile`

Client names are chosen by the assistant when it registers, so a name match can loosen
nothing a user profile restricts. Use client IDs (shown on the consent page, and in Activity
links) for anything that matters.

Tools a profile doesn't list are denied. `tools/list` is the same for everyone; the
check happens per call.

```yaml
default_profile: default

client_profiles:
  "ChatGPT": strict

profiles:
  default:
    tools:
      whoami:      { allow: true }
      search_mail: { allow: true, max_results: 25, max_lookback_days: 365 }
      read_thread: { allow: true }
      list_events: { allow: true, max_results: 100, max_lookback_days: 365 }
      list_prs:    { allow: true, max_results: 50 }
    github_owners: [yourname]
    google_accounts: [you@gmail.com]     # omit for every connected account
    max_response_bytes: 24000
```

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

Redactions mask matches in every string of every result, and are recorded in the audit
log.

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
