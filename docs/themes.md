# Themes

Every page the gateway shows (sign-in, setup, your account, activity, passkeys,
household, approvals and the assistant consent screen) is rendered through a
theme. You can write your own, from a new color to a completely different
layout, without touching Go code.

## Try the example

```bash
GATEWAY_THEME_DIR=examples/themes GATEWAY_THEME=sidebar GATEWAY_THEME_DEV=1 \
  ADMIN_PASSWORD=dev go run .
```

`examples/themes/` has four themes to start from:

- `sidebar`: a white sidebar with plain panels, its own Home page, and different wording.
- `console`: a dark, monospace terminal look, with number keys to switch tabs.
- `alpine`: a navy sidebar, a mountain backdrop (`static/mountains.svg`) and stat tiles.
- `plain`: extends `alpine`, keeping its pages but replacing the layout and CSS, with a
  tab bar on phones.

To work on a theme without accounts, assistants or a database, preview every page
with sample data. Pages are served at their real paths and reload on every request:

```bash
go run ./cmd/themepreview -dir examples/themes -theme console   # http://localhost:8090/
```

## Settings

| Var | Purpose |
|---|---|
| `GATEWAY_THEME` | theme to use (default `base`) |
| `GATEWAY_THEME_DIR` | folder holding your themes, one subfolder per theme |
| `GATEWAY_THEME_DEV` | re-read templates on every request, and add `?view=json` to any page to see the data it gets |

In Docker, mount your folder and set `GATEWAY_THEME_DIR` to where you mounted it.
A broken theme stops the gateway at startup, with the file and line in the error.

## What a theme is

```
mytheme/
  theme.json          {"extends": "base", "description": "...", "labels": {...}}
  layout.html         {{define}}s shared by all pages (optional)
  pages/account.html  one file per page you want to change (optional)
  static/theme.css    linked on every page, after the themes it extends
  static/...          anything else, served at /theme/mytheme/...
```

Themes stack. The gateway parses `base` first, then each theme in the
`extends` chain, then yours, and a later `{{define "name"}}` replaces an
earlier one. So a theme can be:

- **Only CSS.** `static/theme.css` loads after base's, so it can change the
  CSS variables (`--bg`, `--fg`, `--acc`, `--font`...) or restyle anything.
- **Only wording.** `labels` in `theme.json` change text used through
  `{{label "nav.audit"}}`, such as nav names. Templates also get `date`, `datetime`, `add` and `active`. See base's `theme.json` for the keys.
- **A new layout.** Redefine `app` (signed-in pages) or `card` (sign-in,
  setup, consent) in `layout.html`. Smaller pieces such as `nav` and `head` can be
  replaced on their own.
- **New pages.** `pages/<page>.html` defines `content`, and `page` to choose
  a layout. Start by copying the file from `internal/web/themes/base/pages/`.

## The data contract

Every template gets a `web.Page`: `.Title`, `.Me` (`.Email`, `.IsOwner`),
`.Error`, `.Path`, `.Theme`, and `.Data`, which is the page's own view (for
example `web.AccountView` on `account`). All of them are documented in
[`internal/web/views.go`](../internal/web/views.go). With
`GATEWAY_THEME_DEV=1`, `?view=json` on any page shows the real data.

Forms must post to the same URLs with the same field names as base's
templates do. The passkey pages need the `card-script` helpers, so a theme
that replaces `card` should keep `{{template "card-script" .}}`.

## Limits

- **Consent and approval pages keep base's body.** A theme can restyle them
  through its layout and CSS, but `pages/consent.html` and
  `pages/approval.html` in a theme are ignored. They show what you agree to
  when an assistant asks for access.
- **Themes are trusted code.** Templates are escaped by `html/template`, but
  a theme can add any JavaScript or load anything. Only install themes you'd
  run as part of the gateway itself. Loading fonts or images from other
  sites also tells those sites when someone opens the gateway, so ship
  them in `static/` instead.
