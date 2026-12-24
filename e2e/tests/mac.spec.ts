import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { FakeMac } from '../lib/mac';
import { PARTNER, setupOwner, invite, acceptInvite } from '../lib/flows';

const note = { id: 'n1', title: 'Garden plan', folder: 'Notes', modified: '2026-12-01T10:00:00Z' };

function notesMac(gw: any, name = 'Studio Mac') {
  return new FakeMac(gw, name, {
    search_notes: (a, caller) => ({ items: [{ ...note, snippet: `${a.query} for ${caller.name}, limit ${a.limit}` }] }),
    read_note: (a) => ({ ...note, id: a.id, text: 'Tomatoes, beans. Shed code is 4821.' }),
  });
}

test('a Mac: pair, search and read notes, go offline, remove', async ({ page, gw }) => {
  await setupOwner(page, gw);
  const claude = new Assistant(gw);
  await claude.connect(page);
  expect((await claude.call('search_notes', { query: 'garden' })).text).toContain('/account/mac');

  const mac = notesMac(gw);
  const code = await mac.pair(page);
  // The code is spent.
  expect((await mac.post('/mac/v1/pair', { code, name: 'x' })).status).toBe(403);
  expect((await claude.call('search_notes', { query: 'garden' })).text).toContain("isn't connected");

  await mac.connect();
  await page.goto(gw.url + '/account');
  await expect(page.getByText('Connected, offering Notes.')).toBeVisible();

  // The profile's limit applies whatever the assistant asks for.
  const found = await claude.ok('search_notes', { query: 'garden', limit: 500 });
  expect(found.items).toEqual([{ ...note, snippet: 'garden for Claude, limit 25' }]);
  // Results from the Mac go through the same policy as everything else.
  const read = await claude.ok('read_note', { id: 'n1' });
  expect(read.text).toContain('Tomatoes');
  expect(read.text).not.toContain('4821');
  expect((await claude.ok('whoami')).connectors.mac.macs[0]).toMatchObject({ name: 'Studio Mac', connected: true });

  // Things the Mac does by itself show in Activity too, as do the calls.
  const events = [{ time: new Date().toISOString(), kind: 'browser_visit', detail: { url: 'https://shop.example/' } }];
  expect((await mac.post('/mac/v1/events', { events })).status).toBe(204);
  await page.goto(gw.url + '/account/audit');
  await expect(page.getByText('https://shop.example/').first()).toBeVisible();
  await expect(page.getByText('search_notes').first()).toBeVisible();

  mac.disconnect();
  await expect.poll(async () => (await claude.call('read_note', { id: 'n1' })).text).toContain("isn't connected");

  // It reconnects after the gateway restarts, with the same key.
  await gw.restart();
  await mac.connect();
  expect(await claude.status()).toBe(200); // a new MCP session
  expect((await claude.ok('read_note', { id: 'n1' })).title).toBe('Garden plan');

  await page.goto(gw.url + '/account');
  await page.getByRole('button', { name: 'Remove Studio Mac' }).click();
  await expect(page.getByText('Studio Mac')).toHaveCount(0);
  await mac.closed; // the gateway hung up
  expect((await mac.post('/mac/v1/connect', { tools: [] })).status).toBe(401);
  expect((await claude.call('read_note', { id: 'n1' })).text).toContain('no Mac is paired');
});

test("a household member's Mac is theirs alone", async ({ page, gw, browser }) => {
  await setupOwner(page, gw);
  const claude = new Assistant(gw);
  await claude.connect(page);
  const member = await browser.newPage();
  await acceptInvite(member, await invite(page, gw, PARTNER), PARTNER);
  const mac = notesMac(gw, 'Partner Mac');
  await mac.pair(member);
  await mac.connect();

  expect((await claude.call('search_notes', { query: 'x' })).text).toContain('no Mac is paired');
  await page.goto(gw.url + '/account');
  await expect(page.getByText('Partner Mac')).toHaveCount(0);

  // Removing the person cuts off their Mac.
  await page.goto(gw.url + '/account/household');
  await page.getByRole('row', { name: new RegExp(PARTNER) }).getByRole('button', { name: 'Remove' }).click();
  await mac.closed;
  expect((await mac.post('/mac/v1/connect', { tools: [] })).status).toBe(401);
});
