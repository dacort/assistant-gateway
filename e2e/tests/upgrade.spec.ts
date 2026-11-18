import { week } from '../lib/assistant';
import { test, expect, ADMIN_PASSWORD } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { OWNER, setupOwner, connectGoogle } from '../lib/flows';

// A gateway deployed before users existed has assistants approved with the
// admin password and no owner account. Upgrading must not break them.
test('assistants approved before setup keep working and become the owner\'s', async ({ page, gw }) => {
  const claude = new Assistant(gw, 'Old Claude');
  await claude.connectWithPassword(ADMIN_PASSWORD);
  expect((await claude.ok('whoami')).client_name).toBe('Old Claude');
  // Pre-setup, the owner's GITHUB_TOKEN applies.
  expect((await claude.ok('list_prs', { repo: 'someone/demo' })).items[0].title).toBe('PR seen by owner-env-token');

  await gw.restart();
  await setupOwner(page, gw);
  expect(await claude.status()).toBe(200);
  expect((await claude.ok('whoami')).user).not.toBe('');

  await page.goto(gw.url + '/account');
  await expect(page.getByRole('link', { name: 'Old Claude', exact: true })).toBeVisible();
  await page.goto(gw.url + '/account/audit');
  await expect(page.getByRole('link', { name: 'Old Claude' }).first()).toBeVisible();

  // And new data still lands on the owner.
  await connectGoogle(page, gw, 'owner@gmail.example');
  expect((await claude.ok('list_events', week())).items[0].summary).toBe('Standup (owner@gmail.example)');
});

test('a new assistant before setup sends you through setup and back to approve it', async ({ page, gw }) => {
  const claude = new Assistant(gw, 'Claude');
  await claude.register();
  const q = new URLSearchParams({ response_type: 'code', client_id: claude.clientId, redirect_uri: claude.redirect,
    state: 'st8', code_challenge: 'x'.repeat(43), code_challenge_method: 'S256' });
  await page.goto(gw.url + '/authorize?' + q);
  await expect(page).toHaveURL(/\/setup\?next=/);
  await page.getByLabel('Your email').fill(OWNER);
  await page.getByLabel('Admin password').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Create owner account' }).click();
  await expect(page.getByRole('heading', { name: 'Connect “Claude”?' })).toBeVisible();
  await claude.connect(page);
  expect((await claude.ok('whoami')).client_name).toBe('Claude');
});
