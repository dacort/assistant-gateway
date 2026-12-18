# Site

The landing page and manual are a static Astro site. From the repository root,
use Node 24 and run these commands.

```bash
cd site
npm ci
npm run check
npm run build
npm run dev                 # http://localhost:4321
```

Chapters are Markdown in `src/pages/docs/`; their order, numbers and next/previous links
come from `src/chapters.ts`.

## Screenshots

`public/screenshots/*.png` are generated, not hand-made. `e2e/screenshots/docs.shots.ts`
drives a real gateway built from this checkout against the e2e fake Google, GitHub and
mail server, with a seeded owner (`you@example.com`) and fake accounts. Each shot waits
for the text the docs refer to before capturing, so if a UI change breaks a documented
step, the run fails. CI runs it on every PR. After a UI change, run
these commands from `site/` and review the images before committing them.

```bash
(cd ../e2e && npm ci && npx playwright install chromium)
npm run screenshots
```

## Keeping the docs current

Three checks run in CI:

- **Screenshots** (`e2e/screenshots/`): every documented flow is driven in a real browser
  and each capture waits for the text the docs cite. A renamed button fails the build.
- **`scripts/check-docs.mjs`**: every environment variable the gateway reads must be on the
  Configuration page, and every gateway path a page mentions must exist in the code.
- **Drift warning**: on a pull request that touches user-facing code (themes, Google
  scopes, `policy.yaml`, `.env.example`, `compose.yaml`, `fly.toml`, `docs/`, the README,
  `main.go`) without touching `site/`, the docs job leaves a warning on the PR.

Run them locally with `npm run check` and `npm run screenshots`.

## First deploy

Run `npm run deploy` from `site/` with access to the Cloudflare account.
The first `wrangler deploy` creates the `assistant-gateway.1dot21.com` DNS record and
certificate in the 1dot21.com zone.

## Social preview

`public/og.png` (1200x630) is the link preview for every page. Its source is
`scripts/og-card.html`: open it in a browser at 1200x630 and screenshot it after
changing the copy.
