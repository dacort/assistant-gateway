import { test, expect } from '../lib/gateway';
import { setupOwner, addPasskey, signOut } from '../lib/flows';

test('/ goes to setup, then sign-in, then Home at /account', async ({ page, gw }) => {
  await page.goto(gw.url + '/');
  await expect(page).toHaveURL(/\/setup\?next=%2Faccount$/);

  await setupOwner(page, gw);
  await addPasskey(page, 'Laptop');
  await page.goto(gw.url + '/');
  await expect(page).toHaveURL(gw.url + '/account');
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();

  await signOut(page);
  await page.goto(gw.url + '/');
  await expect(page).toHaveURL(/\/login\?next=%2Faccount$/);
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click();
  await expect(page).toHaveURL(gw.url + '/account');
});

test('Home shows the MCP URL to connect an assistant, with a copy button', async ({ page, gw, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await setupOwner(page, gw);
  await page.goto(gw.url + '/account');
  await expect(page.getByLabel(/To connect an assistant/)).toHaveValue(gw.url + '/mcp');
  await page.getByRole('button', { name: 'Copy' }).click();
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(gw.url + '/mcp');
});

test('clients that do not ask for HTML get plain text at /', async ({ request, gw }) => {
  const r = await request.get(gw.url + '/', { headers: { Accept: '*/*' } });
  expect(r.headers()['content-type']).toContain('text/plain');
  expect(await r.text()).toContain(gw.url + '/mcp');
});

test('privacy policy and terms are public, linked from sign-in', async ({ page, gw }) => {
  await page.goto(gw.url + '/privacy');
  await expect(page.getByRole('heading', { name: 'Privacy policy' })).toBeVisible();
  await expect(page.getByText('Limited Use requirements')).toBeVisible();
  await expect(page.getByRole('link', { name: 'owner@e2e.test' })).toHaveCount(0);
  await page.getByRole('link', { name: 'Terms of service' }).click();
  await expect(page.getByRole('heading', { name: 'Terms of service' })).toBeVisible();

  await page.goto(gw.url + '/');
  await page.getByRole('link', { name: 'Privacy' }).click();
  await expect(page).toHaveURL(gw.url + '/privacy');
});

test.describe('with a contact address', () => {
  test.use({ gatewayEnv: { CONTACT_EMAIL: 'help@e2e.test' } });
  test('the privacy policy names it', async ({ page, gw }) => {
    await page.goto(gw.url + '/privacy');
    await expect(page.getByRole('link', { name: 'help@e2e.test' })).toHaveAttribute('href', 'mailto:help@e2e.test');
  });
});
