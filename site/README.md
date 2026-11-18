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

## First deploy

The first `wrangler deploy` creates the `assistant-gateway.1dot21.com` DNS record and
certificate in the 1dot21.com zone.
