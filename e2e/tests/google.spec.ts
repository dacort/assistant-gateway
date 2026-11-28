import { week } from '../lib/assistant';
import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { setupOwner, connectGoogle } from '../lib/flows';

test('several Google accounts: search all, per-call account, make default, disconnect', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await connectGoogle(page, gw, 'personal@gmail.example');
  await connectGoogle(page, gw, 'work@gmail.example');
  await expect(page.getByRole('row', { name: /personal@gmail\.example default/ })).toBeVisible();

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
  await expect(page.getByRole('row', { name: /work@gmail\.example default/ })).toBeVisible();
  expect((await claude.ok('whoami')).connectors.google.default_account).toBe('work@gmail.example');

  await page.getByRole('row', { name: /work@gmail\.example/ }).getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByRole('row', { name: /work@gmail\.example/ })).toHaveCount(0);
  await expect(page.getByRole('row', { name: /personal@gmail\.example default/ })).toBeVisible();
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

test('an expired Google grant asks to reconnect, and reconnecting fixes it', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await connectGoogle(page, gw, 'personal@gmail.example');
  await connectGoogle(page, gw, 'expiring@gmail.example');
  const claude = new Assistant(gw);
  await claude.connect(page);
  expect((await claude.ok('list_events', { ...week(), account: 'expiring@gmail.example' })).items.length).toBeGreaterThan(0);

  // Google stops accepting the refresh token (a Testing-mode app after 7 days).
  await fetch(gw.fake + '/_google/revoke?email=expiring@gmail.example', { method: 'POST' });

  // The assistant gets a message it can pass on, not a raw oauth2 error.
  const r = await claude.call('list_events', { ...week(), account: 'expiring@gmail.example' });
  expect(r.isError).toBe(true);
  expect(r.text).toContain('expiring@gmail.example needs to be reconnected');
  expect(r.text).toContain(gw.url + '/account');
  expect(r.text).not.toContain('oauth2');

  // Searching every account still answers from the healthy one.
  const all = await claude.ok('list_events', week());
  expect(all.items.every((e: { account: string }) => e.account === 'personal@gmail.example')).toBe(true);
  expect(all.account_errors['expiring@gmail.example']).toContain('needs to be reconnected');
  const me = await claude.ok('whoami');
  expect(me.connectors.google.accounts).toContainEqual(expect.objectContaining({ email: 'expiring@gmail.example', needs_reconnect: true }));

  // The account page says so and offers Reconnect, which preselects the account.
  await page.goto(gw.url + '/account');
  await expect(page.getByText('Reconnect expiring@gmail.example.')).toBeVisible();
  const row = page.getByRole('row', { name: /expiring@gmail\.example/ });
  await expect(row.getByText('needs reconnecting')).toBeVisible();
  await row.getByRole('link', { name: 'Reconnect' }).click();
  await expect(page.getByLabel('Google account')).toHaveValue('expiring@gmail.example');
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page).toHaveURL(/\/account/);
  await expect(page.getByText('needs reconnecting')).toHaveCount(0);
  expect((await claude.ok('list_events', { ...week(), account: 'expiring@gmail.example' })).items.length).toBeGreaterThan(0);
});

test('choosing services, partial grants at Google, and adding a service later', async ({ page, gw }) => {
  await setupOwner(page, gw);
  // Calendar left off in the gateway's chooser: Google is never asked for it.
  await connectGoogle(page, gw, 'personal@gmail.example', { off: ['Calendar'], heading: 'Gmail' });
  const personal = page.getByRole('row', { name: /personal@gmail\.example/ });
  await expect(personal.getByRole('link', { name: 'Add Calendar' })).toBeVisible();
  await expect(personal.getByText('not allowed')).toHaveCount(0);

  // Calendar asked for, but unticked on Google's consent screen.
  await connectGoogle(page, gw, 'work@gmail.example', { untick: ['calendar.events.readonly'], heading: 'Gmail' });
  const work = page.getByRole('row', { name: /work@gmail\.example/ });
  await expect(work.getByText('Calendar not allowed at Google')).toBeVisible();

  const claude = new Assistant(gw);
  await claude.connect(page);
  expect((await claude.ok('search_mail', { query: 'lunch' })).items).toHaveLength(2);
  const none = await claude.call('list_events', week());
  expect(none.isError).toBe(true);
  expect(none.text).toContain('has allowed Calendar access');
  const one = await claude.call('list_events', { ...week(), account: 'work@gmail.example' });
  expect(one.text).toContain("work@gmail.example hasn't given the gateway Calendar access");
  expect(one.text).toContain(gw.url + '/account');
  const me = await claude.ok('whoami');
  expect(me.connectors.google.accounts).toContainEqual(
    expect.objectContaining({ email: 'work@gmail.example', access: ['gmail'], not_allowed: ['calendar'] }));

  // Add Calendar asks Google for just Calendar; Gmail stays granted.
  await page.goto(gw.url + '/account');
  await work.getByRole('link', { name: 'Add Calendar' }).click();
  await expect(page.getByLabel('Google account')).toHaveValue('work@gmail.example');
  await expect(page.getByRole('checkbox')).toHaveCount(1);
  await expect(page.getByLabel('Allow calendar.events.readonly')).toBeChecked();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('cell', { name: /^Gmail and Calendar work@gmail\.example/ })).toBeVisible();
  await expect(work.getByText('not allowed')).toHaveCount(0);

  const evs = await claude.ok('list_events', week());
  expect(evs.items.every((e: { account: string }) => e.account === 'work@gmail.example')).toBe(true);
  expect(evs.account_errors['personal@gmail.example']).toContain('scope_not_granted');
});
