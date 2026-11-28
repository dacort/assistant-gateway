# Site

Landing page and manual for assistant-gateway, served at
https://assistant-gateway.1dot21.com. Astro, fully static, deployed the same way as
1dot21.com and oontz: Cloudflare Workers static assets with a custom domain.

```bash
cd site
npm install
npm run dev                 # http://localhost:4321
npm run screenshots         # regenerate public/screenshots from a real gateway
npm run deploy              # astro build && wrangler deploy
```

Chapters are Markdown in `src/pages/docs/`; their order, numbers and next/previous links
come from `src/chapters.ts`.

## Screenshots

`public/screenshots/*.png` are generated, not hand-made. `e2e/screenshots/docs.shots.ts`
drives a real gateway built from this checkout against the e2e fake Google, GitHub and
mail server, with a seeded owner (`you@example.com`) and fake accounts. Each shot waits
for the text the docs refer to before capturing, so if a UI change breaks a documented
step, the run fails. CI runs it on every PR. After a UI change, run
`npm run screenshots` and commit the new images.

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

The first `wrangler deploy` creates the `assistant-gateway.1dot21.com` DNS record and
certificate in the 1dot21.com zone.
