import { defineConfig } from '@playwright/test';

// Every test gets its own gateway, data directory and fake upstream, so tests
// run in parallel and never see each other's state. See lib/gateway.ts.
export default defineConfig({
  testDir: './tests',
  globalSetup: './lib/build.ts',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  timeout: 60_000,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : [['list']],
  use: {
    browserName: 'chromium',
    headless: !process.env.HEADED,
    trace: 'retain-on-failure',
  },
});
