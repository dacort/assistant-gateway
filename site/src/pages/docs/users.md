---
layout: ../../layouts/Doc.astro
title: Users and sign-in
lede: Each person connects their own accounts and sees their own Activity page. The server operator has access to the underlying databases.
---

## The owner

Before you make the server public, set `ADMIN_PASSWORD` or configure both
`OWNER_EMAIL` and SMTP. Otherwise a stranger could claim the gateway.

| Setup | What happens at `/setup` |
|---|---|
| Admin password set | Enter your email and the password. |
| SMTP configured, no password | Follow the link sent to the address entered during setup. |
| Neither | Anyone who can reach the page can claim ownership. Use only for isolated tests. |

`OWNER_EMAIL` restricts which address can be entered. By itself it doesn't verify
that the person entering it owns that mailbox.

## Passkeys

After setup you land on **Passkeys**. Add one per device or password manager. From then
on `/login` signs you in with one tap.

<figure>
  <img src="/screenshots/passkeys.png" alt="Passkeys page listing one passkey named MacBook" width="1200" />
  <figcaption>/account/passkeys</figcaption>
</figure>

Passkeys belong to the gateway's hostname. Moving to a new `PUBLIC_URL` means adding them
again (sign in with an email link or the admin password to do it).

<figure>
  <img src="/screenshots/login.png" alt="Sign-in page with a passkey button and an email link form" width="1200" />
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

## Inviting people

The owner invites people from **People**. An invite is a one-time link valid for seven
days, emailed if SMTP is set up and always shown on the page so you can send it yourself.

<figure>
  <img src="/screenshots/household.png" alt="People page with an invite link ready to copy" width="1200" />
  <figcaption>People, after creating an invite</figcaption>
</figure>

Each member connects their own Google accounts and GitHub, approves their own
assistants, and has their own Activity page. The owner can remove a member, which deletes
their connected accounts and cuts off their assistants, but can't read their calls:
audit rows hold arguments such as mail searches. Give a member a stricter policy with
`user_profiles` (see [Policy](/docs/policy/)).
