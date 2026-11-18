---
layout: ../../layouts/Doc.astro
title: Users and sign-in
lede: One owner, optional household members, and sign-in by passkey or emailed link. Nobody sees anyone else's data, the owner included.
---

## The owner

The first person to finish `/setup` becomes the owner. What setup asks for depends on
configuration:

| Configured | Setup asks for |
|---|---|
| `ADMIN_PASSWORD` | the admin password |
| `OWNER_EMAIL` and SMTP, no password | a link emailed to that address |
| neither | nothing: the first visitor wins, so finish setup before sharing the URL |

## Passkeys

After setup you land on **Passkeys**. Add one per device or password manager. From then
on `/login` signs you in with one tap.

<figure>
  <img src="/screenshots/passkeys.png" alt="Passkeys page listing one passkey named MacBook" width="960" />
  <figcaption>/account/passkeys</figcaption>
</figure>

Passkeys belong to the gateway's hostname. Moving to a new `PUBLIC_URL` means adding them
again (sign in with an email link or the admin password to do it).

<figure>
  <img src="/screenshots/login.png" alt="Sign-in page with a passkey button and an email link form" width="960" />
  <figcaption>/login</figcaption>
</figure>

## Email links

With SMTP configured, `/login` can email any user a one-time link (15 minutes, single
use, confirmed with a click so mail scanners can't spend it). Any provider works:

```bash
fly secrets set OWNER_EMAIL=you@example.com \
  SMTP_HOST=smtp.fastmail.com SMTP_PORT=465 \
  SMTP_USERNAME=you@example.com SMTP_PASSWORD=app-password \
  SMTP_FROM=gateway@example.com
```

Port 587 uses STARTTLS (the default), 465 uses implicit TLS. A Gmail app password,
Resend or Postmark work too.

## The admin password

`ADMIN_PASSWORD` stays valid for the owner as a fallback and for scripts (HTTP Basic).
Ten wrong attempts in 15 minutes lock password sign-in for everyone for a while;
passkeys and email links keep working.

## Household members

The owner invites people from **Household**. An invite is a one-time link valid for seven
days, emailed if SMTP is set up and always shown on the page so you can send it yourself.

<figure>
  <img src="/screenshots/household.png" alt="Household page with an invite link ready to copy" width="960" />
  <figcaption>/account/household after creating an invite</figcaption>
</figure>

Each member connects their own Google accounts and GitHub token, approves their own
assistants, and has their own audit log. The owner can remove a member, which deletes
their connected accounts and cuts off their assistants, but can't read their calls:
audit rows hold arguments such as mail searches. Give a member a stricter policy with
`user_profiles` (see [Policy](/docs/policy/)).
