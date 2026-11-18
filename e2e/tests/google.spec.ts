import { week } from '../lib/assistant';
import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { setupOwner, connectGoogle } from '../lib/flows';

test('several Google accounts: search all, per-call account, make default, disconnect', async ({ page, gw }) => {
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
  // No account: every connected account, each result naming its own.
  expect((await subjects({})).sort()).toEqual(['Lunch on Friday (personal@gmail.example)', 'Lunch on Friday (work@gmail.example)']);
  expect(await subjects({ account: 'work@gmail.example' })).toEqual(['Lunch on Friday (work@gmail.example)']);

  // A thread from the non-default account reads without naming the account.
  const thread = await claude.ok('read_thread', { thread_id: 'work-lunch' });
  expect(thread.account).toBe('work@gmail.example');
  expect(thread.subject).toBe('Lunch on Friday (work@gmail.example)');

  await page.goto(gw.url + '/account');
  await page.getByRole('row', { name: /work@gmail\.example/ }).getByRole('button', { name: 'Make default' }).click();
  await expect(page.getByRole('row', { name: /work@gmail\.example \(default\)/ })).toBeVisible();
  expect((await claude.ok('whoami')).connectors.google.default_account).toBe('work@gmail.example');

  await page.getByRole('row', { name: /work@gmail\.example/ }).getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByRole('row', { name: /work@gmail\.example/ })).toHaveCount(0);
  await expect(page.getByRole('row', { name: /personal@gmail\.example \(default\)/ })).toBeVisible();
  const r = await claude.call('search_mail', { query: 'lunch', account: 'work@gmail.example' });
  expect(r.isError).toBe(true);
  expect(await subjects({})).toEqual(['Lunch on Friday (personal@gmail.example)']);
});

test('connected accounts survive a restart (tokens stay sealed on disk)', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await connectGoogle(page, gw, 'personal@gmail.example');
  const claude = new Assistant(gw);
  await claude.connect(page);
  await gw.restart();
  expect((await claude.ok('list_events', week())).items[0].summary).toBe('Standup (personal@gmail.example)');
});
