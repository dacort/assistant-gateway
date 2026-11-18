import { defineConfig } from '@playwright/test';

// Captures the docs site's screenshots from a real gateway with fake upstreams.
// Every shot waits for the text the docs describe, so a UI change that breaks a
// documented step fails here instead of leaving a stale picture on the site.
//   cd e2e && npx playwright test -c screenshots.config.ts
export default defineConfig({
  testDir: './screenshots',
  testMatch: '*.shots.ts',
  globalSetup: './lib/build.ts',
  fullyParallel: true,
  timeout: 60_000,
  reporter: [['list']],
  use: {
    browserName: 'chromium',
    headless: !process.env.HEADED,
    viewport: { width: 1200, height: 760 },
    deviceScaleFactor: 2,
    colorScheme: 'light',
  },
});
