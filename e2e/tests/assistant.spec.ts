import { week } from '../lib/assistant';
import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { OWNER, setupOwner, signOut, connectGoogle } from '../lib/flows';

test.describe('connecting an assistant', () => {
  test('a signed-in user approves an assistant, which can then use the tools', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw, 'Claude');
    await claude.connect(page);

    const me = await claude.ok('whoami');
    expect(me.client_name).toBe('Claude');
    expect(me.profile).toBe('default');
    expect(await claude.tools()).toContain('search_mail');

    // Shows up on the account page.
    await page.goto(gw.url + '/account');
    await expect(page.getByRole('link', { name: 'Claude', exact: true })).toBeVisible();
  });

  test('approving while signed out goes through sign-in and back to the consent page', async ({ page, gw }) => {
    await setupOwner(page, gw);
    await signOut(page);
    const chatgpt = new Assistant(gw, 'ChatGPT');
    await chatgpt.register();
    // Start the flow signed out; the consent page offers sign-in.
    const p = new URLSearchParams({ response_type: 'code', client_id: chatgpt.clientId, redirect_uri: chatgpt.redirect,
      code_challenge: 'x'.repeat(43), code_challenge_method: 'S256' });
    await page.goto(gw.url + '/authorize?' + p);
    await expect(page).toHaveURL(/\/login\?next=%2Fauthorize/);
    // Once signed in, the real flow completes.
    const before = (await gw.mail(OWNER)).length;
    await page.getByLabel('Or email me a sign-in link').fill(OWNER);
    await page.getByRole('button', { name: 'Send link' }).click();
    await page.goto(await gw.linkFrom(OWNER, before));
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Connect “ChatGPT”?' })).toBeVisible();
    await chatgpt.connect(page);
    expect((await chatgpt.ok('whoami')).client_name).toBe('ChatGPT');
  });

  test('the consent page warns when access would go to a site it does not know', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const consent = async (redirect: string) => {
      const a = new Assistant(gw, 'Claude');
      await a.register(redirect);
      await page.goto(gw.url + '/authorize?' + new URLSearchParams({ response_type: 'code', client_id: a.clientId,
        redirect_uri: a.redirect, code_challenge: 'x'.repeat(43), code_challenge_method: 'S256' }));
      await expect(page.getByRole('heading', { name: 'Connect “Claude”?' })).toBeVisible();
    };
    const warning = page.getByText("The gateway doesn't recognize");
    await consent('https://claude.ai/api/mcp/auth_callback');
    await expect(page.getByText('claude.ai', { exact: true })).toBeVisible();
    await expect(warning).toHaveCount(0);
    await consent('https://claude.ai.evil.example/cb');
    await expect(warning).toContainText('claude.ai.evil.example');
    await page.screenshot({ path: test.info().outputPath('unknown-host.png') });
  });

  test('assistants on the sessionless 2026-07-28 protocol and older ones both connect', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const chatgpt = new Assistant(gw, 'ChatGPT', '2026-07-28');
    await chatgpt.connect(page);
    const claude = new Assistant(gw, 'Claude');
    await claude.connect(page);

    const discover = await chatgpt.rpc('server/discover');
    expect(discover.status, JSON.stringify(discover.msg)).toBe(200);
    expect(await chatgpt.tools()).toEqual(await claude.tools());

    // Capabilities come from each request's _meta, not from a session.
    const modern = await chatgpt.ok('whoami');
    expect(modern.protocol_version).toBe('2026-07-28');
    expect(modern.elicitation).toEqual(['url']);
    const legacy = await claude.ok('whoami');
    expect(legacy.protocol_version).toBe('2025-06-18');

    for (const a of [chatgpt, claude]) a.accessToken = 'not-a-token';
    expect(await chatgpt.status()).toBe(401);
    expect(await claude.status()).toBe(401);
  });

  test('refresh tokens rotate, and disconnecting an assistant cuts it off', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw);
    await claude.connect(page);
    const oldRefresh = claude.refreshToken;
    await claude.refresh();
    expect(claude.refreshToken).not.toBe(oldRefresh);
    expect(await claude.status()).toBe(200);

    await page.goto(gw.url + '/account');
    await page.getByRole('row', { name: /Claude/ }).getByRole('button', { name: 'Disconnect' }).click();
    await expect(page.getByText('No assistants connected yet')).toBeVisible();
    expect(await claude.status()).toBe(401);
  });

  test('a cross-site approval is refused', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw);
    await claude.register();
    const r = await page.request.post(gw.url + '/authorize', {
      headers: { Origin: 'https://evil.example' },
      form: { client_id: claude.clientId, redirect_uri: claude.redirect, code_challenge: 'x'.repeat(43), decision: 'allow' },
      maxRedirects: 0,
    });
    expect(r.status()).toBe(403);
  });
});

test.describe('what an assistant sees', () => {
  test('mail is filtered by policy: sign-in codes dropped, card numbers redacted', async ({ page, gw }) => {
    await setupOwner(page, gw);
    await connectGoogle(page, gw, 'owner@gmail.example');
    const claude = new Assistant(gw);
    await claude.connect(page);

    const res = await claude.ok('search_mail', { query: '' });
    const subjects = res.items.map((t: { subject: string }) => t.subject);
    expect(subjects).toContain('Lunch on Friday (owner@gmail.example)');
    expect(subjects).not.toContain('Your verification code');
    // The assistant is told something was left out, and why, but not what.
    expect(res._gateway.withheld).toEqual({ sign_in_code: 1 });
    expect(res._gateway.note).toContain('1 result(s) withheld by gateway policy (sign_in_code)');
    expect(JSON.stringify(res)).not.toContain('482913');

    const receipt = await claude.ok('read_thread', { thread_id: 'owner-receipt' });
    const body = JSON.stringify(receipt);
    expect(body).not.toContain('4111 1111 1111 1111');
    expect(body).not.toMatch(/PIN: 1234/);

    const events = await claude.ok('list_events', week());
    expect(events.items[0].summary).toBe('Standup (owner@gmail.example)');

    // Every call is in the audit log, with what was redacted.
    await page.goto(gw.url + '/account/audit');
    const search = page.getByRole('row', { name: /search_mail/ });
    await expect(search).toContainText('removed');
    const read = page.getByRole('row', { name: /read_thread/ });
    await expect(read).toContainText('masked');
    // Opening the row shows the request, the policy applied and the response.
    await read.getByRole('button', { name: 'read_thread' }).click();
    await expect(read.getByRole('button', { name: 'read_thread' })).toHaveAttribute('aria-expanded', 'true');
    const details = page.locator('tr.detail:not([hidden])');
    await expect(details).toContainText('thread_id: owner-receipt');
    await expect(details).toContainText(/Masked: card_number ×\d/);
    await expect(details).toContainText('of 24 KB limit');
  });

  test('activity can be searched, filtered and exported', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw, 'Claude');
    await claude.connect(page);
    await claude.ok('whoami');
    await claude.ok('list_prs', { repo: 'someone/demo' });
    await claude.call('no_such_tool');

    await page.goto(gw.url + '/account/audit');
    await expect(page.getByText('1–2 of 2')).toBeVisible();
    await expect(page.getByRole('region', { name: /Calls per/ })).toBeVisible();

    await page.getByLabel('Search tool or arguments').fill('someone/demo');
    await page.getByLabel('Search tool or arguments').press('Enter');
    await expect(page).toHaveURL(/q=someone%2Fdemo/);
    await expect(page.getByRole('row', { name: /list_prs/ })).toBeVisible();
    await expect(page.getByRole('row', { name: /whoami/ })).toHaveCount(0);

    await page.getByLabel('Search tool or arguments').fill('');
    await page.getByLabel('Result').selectOption({ label: 'Allowed' });
    await expect(page).toHaveURL(/result=allowed/);
    await expect(page.getByText('1–2 of 2')).toBeVisible();

    const download = page.waitForEvent('download');
    await page.getByRole('link', { name: 'Export JSONL' }).click();
    const file = await (await download).path();
    const lines = require('fs').readFileSync(file, 'utf8').trim().split('\n').map((l: string) => JSON.parse(l));
    expect(lines.map((l: { tool: string }) => l.tool).sort()).toEqual(['list_prs', 'whoami']);
    expect(lines[0].assistant).toBe('Claude');
  });

  test('each thread links to Gmail, and whole messages can be read by paging', async ({ page, gw }) => {
    await setupOwner(page, gw);
    await connectGoogle(page, gw, 'owner@gmail.example');
    const claude = new Assistant(gw);
    await claude.connect(page);

    const res = await claude.ok('search_mail', { query: 'letter' });
    expect(res.items[0].link).toBe('https://mail.google.com/mail/?authuser=owner%40gmail.example#all/owner-essay');

    // The thread view is a preview; the full body comes a page at a time.
    const thread = await claude.ok('read_thread', { thread_id: 'owner-essay' });
    expect(thread.link).toBe(res.items[0].link);
    const msg = thread.messages[0];
    expect(msg.body.length).toBeLessThan(msg.body_chars);
    let body = '';
    let offset = 0;
    for (let i = 0; i < 20; i++) {
      const page = await claude.ok('read_thread', { thread_id: 'owner-essay', message_id: msg.id, offset });
      body += page.messages[0].body;
      if (!page.messages[0].next_offset) break;
      offset = page.messages[0].next_offset;
    }
    expect(body.length).toBe(msg.body_chars);
    expect(body.endsWith('THE END.')).toBe(true);

    // Starting inside a card number doesn't get the rest of it unmasked.
    const receipt = (await claude.ok('read_thread', { thread_id: 'owner-receipt' })).messages[0];
    const cut = await claude.ok('read_thread', { thread_id: 'owner-receipt', message_id: receipt.id, offset: 'Paid with card 4111'.length });
    expect(cut.messages[0].body).toMatch(/^\[redacted:card_number\]/);
    expect(cut.messages[0].body).not.toContain('1111');
  });

  test('GitHub uses GITHUB_TOKEN for the owner until they save their own token', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw);
    await claude.connect(page);
    let prs = await claude.ok('list_prs', { repo: 'someone/demo' });
    expect(prs.items[0].title).toBe('PR seen by owner-env-token');

    await page.goto(gw.url + '/account');
    await expect(page.getByText("Using the gateway's GITHUB_TOKEN")).toBeVisible();
    await page.getByPlaceholder('github_pat_...').fill('not-a-real-token');
    await page.getByRole('button', { name: 'Save token' }).click();
    await expect(page.getByText("GitHub didn't accept that token")).toBeVisible();
    await page.getByPlaceholder('github_pat_...').fill('ghp_e2e_owner-own');
    await page.getByRole('button', { name: 'Save token' }).click();
    await expect(page.getByText('Connected as owner-own.')).toBeVisible();
    prs = await claude.ok('list_prs', { repo: 'someone/demo' });
    expect(prs.items[0].title).toBe('PR seen by owner-own');
  });

  test('an unknown tool is refused', async ({ page, gw }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw);
    await claude.connect(page);
    const r = await claude.call('no_such_tool');
    expect(r.isError).toBe(true);
  });
});
