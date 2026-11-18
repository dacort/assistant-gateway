import path from 'node:path';
import { mkdirSync } from 'node:fs';
import { test, expect, ADMIN_PASSWORD } from '../lib/gateway';
import { Assistant, week } from '../lib/assistant';
import { addPasskey, connectGoogle, invite, signOut } from '../lib/flows';
import { root } from '../lib/build';
import type { Locator, Page } from '@playwright/test';

// Screenshots for the docs site (site/public/screenshots). Each one is taken only
// after the text the docs refer to is on screen. Addresses are the fake upstream's,
// so nothing here is anyone's real data.

const out = path.join(root, 'site', 'public', 'screenshots');
mkdirSync(out, { recursive: true });

const YOU = 'you@example.com';

async function shot(page: Page, name: string, ready: Locator) {
  await expect(ready).toBeVisible();
  await page.screenshot({ path: path.join(out, name + '.png'), fullPage: true });
}

test('first run: setup, passkey, sign in', async ({ page, gw }) => {
  await page.goto(gw.url + '/login');
  await expect(page).toHaveURL(/\/setup$/);
  await page.getByLabel('Your email').fill(YOU);
  await page.getByLabel('Admin password').fill(ADMIN_PASSWORD);
  await shot(page, 'setup', page.getByRole('button', { name: 'Create owner account' }));
  await page.getByRole('button', { name: 'Create owner account' }).click();
  await expect(page).toHaveURL(/\/account\/passkeys$/);
  await addPasskey(page, 'MacBook');
  await shot(page, 'passkeys', page.getByRole('cell', { name: /^MacBook/ }));
  await signOut(page);
  await shot(page, 'login', page.getByRole('button', { name: 'Sign in with a passkey' }));
});

test('connect accounts and assistants, then read the audit log', async ({ page, gw }) => {
  await page.goto(gw.url + '/login');
  await page.getByLabel('Your email').fill(YOU);
  await page.getByLabel('Admin password').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Create owner account' }).click();
  await expect(page).toHaveURL(/\/account\/passkeys$/);

  await connectGoogle(page, gw, 'you@gmail.com');
  await connectGoogle(page, gw, 'you@work.example');

  const claude = new Assistant(gw, 'Claude');
  await claude.register();
  const q = new URLSearchParams({
    response_type: 'code', client_id: claude.clientId, redirect_uri: claude.redirect, state: 's',
    code_challenge: 'x'.repeat(43), code_challenge_method: 'S256', scope: 'mcp',
  });
  await page.goto(gw.url + '/authorize?' + q);
  await shot(page, 'consent', page.getByRole('button', { name: 'Allow' }));
  await claude.connect(page);
  await new Assistant(gw, 'ChatGPT').connect(page);

  await claude.ok('whoami');
  await claude.ok('search_mail', { query: 'receipt' });
  await claude.ok('list_events', week());
  await claude.ok('list_prs', { repo: 'you/project' });

  await page.goto(gw.url + '/account');
  await shot(page, 'account', page.getByRole('cell', { name: 'ChatGPT' }));
  await page.goto(gw.url + '/account/audit');
  await shot(page, 'audit', page.getByText('search_mail').first());

  await invite(page, gw, 'partner@example.com');
  await shot(page, 'household', page.locator('input[readonly]'));
});
