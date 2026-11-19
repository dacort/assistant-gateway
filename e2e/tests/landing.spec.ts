import { test, expect } from '../lib/gateway';
import { setupOwner, addPasskey, signOut } from '../lib/flows';

test('the front page is setup, then sign-in, then Home without leaving /', async ({ page, gw }) => {
  await page.goto(gw.url + '/');
  await expect(page).toHaveURL(/\/setup\?next=%2F$/);

  await setupOwner(page, gw);
  await addPasskey(page, 'Laptop');
  await page.goto(gw.url + '/');
  await expect(page).toHaveURL(gw.url + '/');
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Home' })).toHaveAttribute('aria-current', 'page');

  await signOut(page);
  await page.goto(gw.url + '/');
  await expect(page.getByLabel('MCP URL')).toHaveCount(0);
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click();
  await expect(page).toHaveURL(gw.url + '/');
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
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
