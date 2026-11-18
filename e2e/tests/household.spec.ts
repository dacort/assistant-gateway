import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { OWNER, PARTNER, setupOwner, invite, acceptInvite, addPasskey, signOut, signInWithPasskey, connectGoogle } from '../lib/flows';

test.describe('a household member', () => {
  test('is invited by email, joins, and signs in with their own passkey', async ({ page, gw, browser }) => {
    await setupOwner(page, gw);
    const link = await invite(page, gw, PARTNER);
    const mailed = await gw.linkFrom(PARTNER);
    expect(mailed).toBe(link);

    const member = await browser.newPage();
    await acceptInvite(member, link, PARTNER);
    await addPasskey(member, 'Phone');
    await signOut(member);
    await signInWithPasskey(member, gw);
    await expect(member.getByText(PARTNER)).toBeVisible();

    // The invite was used up.
    await member.goto(link);
    await expect(member.getByRole('heading', { name: 'Invite expired' })).toBeVisible();

    await page.goto(gw.url + '/admin/users');
    await expect(page.getByRole('cell', { name: new RegExp(PARTNER + '.*member') })).toBeVisible();
  });

  test('cannot reach the admin pages', async ({ page, gw, browser }) => {
    await setupOwner(page, gw);
    const member = await browser.newPage();
    await acceptInvite(member, await invite(page, gw, PARTNER), PARTNER);
    await member.goto(gw.url + '/account');
    await expect(member.getByRole('link', { name: 'Admin' })).toHaveCount(0);
    for (const path of ['/admin', '/admin/users', '/admin/audit']) {
      const r = await member.goto(gw.url + path);
      expect(r?.status(), path).toBe(403);
    }
    const r = await member.request.post(gw.url + '/admin/users/invite', { form: { email: 'x@e2e.test' } });
    expect(r.status()).toBe(403);
  });

  test('has their own data, profile, GitHub token and audit log', async ({ page, gw, browser }) => {
    await setupOwner(page, gw);
    await connectGoogle(page, gw, 'owner@gmail.example');
    const ownerClaude = new Assistant(gw, 'Owner Claude');
    await ownerClaude.connect(page);
    await ownerClaude.ok('search_mail', { query: 'lunch' });

    const member = await browser.newPage();
    member.on('dialog', (d) => d.accept());
    await acceptInvite(member, await invite(page, gw, PARTNER), PARTNER);
    await member.goto(gw.url + '/account');
    await expect(member.getByText('No accounts connected.')).toBeVisible();
    await expect(member.getByText('No assistants connected yet')).toBeVisible();
    await connectGoogle(member, gw, 'partner@gmail.example');

    const memberClaude = new Assistant(gw, 'Partner Claude');
    await memberClaude.connect(member);
    const me = await memberClaude.ok('whoami');
    expect(me.profile).toBe('household'); // user_profiles in e2e/policy.yaml
    const denied = await memberClaude.call('search_code', { query: 'x' });
    expect(denied.isError).toBe(true);

    const subjects = (await memberClaude.ok('search_mail', { query: 'lunch' })).items.map((t: { subject: string }) => t.subject);
    expect(subjects).toEqual(['Lunch on Friday (partner@gmail.example)']);
    expect((await memberClaude.call('search_mail', { query: 'lunch', account: 'owner@gmail.example' })).isError).toBe(true);

    // GITHUB_TOKEN is the owner's: a member needs their own.
    const noToken = await memberClaude.call('list_prs', { repo: 'someone/demo' });
    expect(noToken.isError).toBe(true);
    expect(noToken.text).toContain('no GitHub token');
    await member.goto(gw.url + '/account');
    await expect(member.getByText("Using the gateway's GITHUB_TOKEN")).toHaveCount(0);
    await member.getByPlaceholder('github_pat_...').fill('ghp_e2e_partner');
    await member.getByRole('button', { name: 'Save token' }).click();
    await expect(member.getByText('Connected as partner.')).toBeVisible();
    expect((await memberClaude.ok('list_prs', { repo: 'someone/demo' })).items[0].title).toBe('PR seen by partner');
    expect((await ownerClaude.ok('list_prs', { repo: 'someone/demo' })).items[0].title).toBe('PR seen by owner-env-token');

    // Each user sees only their own calls; the owner sees everyone's in admin.
    await member.goto(gw.url + '/account/audit');
    await expect(member.getByRole('link', { name: 'Partner Claude' }).first()).toBeVisible();
    await expect(member.getByRole('link', { name: 'Owner Claude' })).toHaveCount(0);
    await page.goto(gw.url + '/account/audit');
    await expect(page.getByRole('link', { name: 'Partner Claude' })).toHaveCount(0);
    await page.goto(gw.url + '/admin/audit');
    await expect(page.getByRole('link', { name: 'Partner Claude' }).first()).toBeVisible();
    await expect(page.getByRole('link', { name: 'Owner Claude' }).first()).toBeVisible();
    await page.goto(gw.url + '/admin');
    await expect(page.getByRole('row', { name: new RegExp(PARTNER + '.*Partner Claude') })).toBeVisible();
  });

  test("can't approve an assistant someone else already connected", async ({ page, gw, browser }) => {
    await setupOwner(page, gw);
    const claude = new Assistant(gw);
    await claude.connect(page);

    const member = await browser.newPage();
    await acceptInvite(member, await invite(page, gw, PARTNER), PARTNER);
    const p = new URLSearchParams({ response_type: 'code', client_id: claude.clientId, redirect_uri: claude.redirect,
      code_challenge: 'x'.repeat(43), code_challenge_method: 'S256' });
    await member.goto(gw.url + '/authorize?' + p);
    await member.getByRole('button', { name: 'Allow' }).click();
    await expect(member.getByText('set up by another user')).toBeVisible();
  });

  test('removing a member signs them out and cuts off their assistants', async ({ page, gw, browser }) => {
    await setupOwner(page, gw);
    const member = await browser.newPage();
    await acceptInvite(member, await invite(page, gw, PARTNER), PARTNER);
    await connectGoogle(member, gw, 'partner@gmail.example');
    const memberClaude = new Assistant(gw, 'Partner Claude');
    await memberClaude.connect(member);
    expect(await memberClaude.status()).toBe(200);

    await page.goto(gw.url + '/admin/users');
    await page.getByRole('row', { name: new RegExp(PARTNER) }).getByRole('button', { name: 'Remove' }).click();
    await expect(page.getByRole('cell', { name: new RegExp(PARTNER) })).toHaveCount(0);

    expect(await memberClaude.status()).toBe(401);
    await member.goto(gw.url + '/account');
    await expect(member).toHaveURL(/\/login/);

    // Inviting them again starts from scratch.
    const again = await browser.newPage();
    await acceptInvite(again, await invite(page, gw, PARTNER), PARTNER);
    await again.goto(gw.url + '/account');
    await expect(again.getByText('No accounts connected.')).toBeVisible();
  });
});

test('the owner cannot be removed', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await page.goto(gw.url + '/admin/users');
  await expect(page.getByRole('row', { name: new RegExp(OWNER) }).getByRole('button', { name: 'Remove' })).toHaveCount(0);
});
