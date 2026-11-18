import { week } from '../lib/assistant';
import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { setupOwner, connectGoogle } from '../lib/flows';

test('several Google accounts: default, per-call account, make default, disconnect', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await connectGoogle(page, gw, 'personal@gmail.example');
  await connectGoogle(page, gw, 'work@gmail.example');
  await expect(page.getByRole('row', { name: /personal@gmail\.example \(default\)/ })).toBeVisible();

  const claude = new Assistant(gw);
  await claude.connect(page);
  const me = await claude.ok('whoami');
  expect(JSON.stringify(me)).toContain('work@gmail.example');

  const subjects = async (args: object) =>
    (await claude.ok('search_mail', { query: 'lunch', ...args })).items.map((t: { subject: string }) => t.subject);
  expect(await subjects({})).toEqual(['Lunch on Friday (personal@gmail.example)']);
  expect(await subjects({ account: 'work@gmail.example' })).toEqual(['Lunch on Friday (work@gmail.example)']);

  await page.goto(gw.url + '/account');
  await page.getByRole('row', { name: /work@gmail\.example/ }).getByRole('button', { name: 'Make default' }).click();
  await expect(page.getByRole('row', { name: /work@gmail\.example \(default\)/ })).toBeVisible();
  expect(await subjects({})).toEqual(['Lunch on Friday (work@gmail.example)']);

  await page.getByRole('row', { name: /work@gmail\.example/ }).getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByRole('row', { name: /work@gmail\.example/ })).toHaveCount(0);
  await expect(page.getByRole('row', { name: /personal@gmail\.example \(default\)/ })).toBeVisible();
  const r = await claude.call('search_mail', { query: 'lunch', account: 'work@gmail.example' });
  expect(r.isError).toBe(true);
});

test('connected accounts survive a restart (tokens stay sealed on disk)', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await connectGoogle(page, gw, 'personal@gmail.example');
  const claude = new Assistant(gw);
  await claude.connect(page);
  await gw.restart();
  expect((await claude.ok('list_events', week())).items[0].summary).toBe('Standup (personal@gmail.example)');
});
