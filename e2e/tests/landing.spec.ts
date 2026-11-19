import { test, expect } from '../lib/gateway';
import { OWNER, setupOwner, addPasskey, signOut } from '../lib/flows';

test('the front page shows the MCP URL and leads to setup, sign-in, then Home', async ({ page, gw }) => {
  await page.goto(gw.url + '/');
  await expect(page.getByLabel('MCP server URL')).toHaveValue(gw.url + '/mcp');
  await page.getByRole('link', { name: 'Set up this gateway' }).click();
  await expect(page).toHaveURL(/\/setup$/);

  await setupOwner(page, gw);
  await addPasskey(page, 'Laptop');
  await page.goto(gw.url + '/');
  await expect(page.getByText('Signed in as ' + OWNER)).toBeVisible();
  await page.getByRole('link', { name: 'Go to Home' }).click();
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();

  await signOut(page);
  await page.goto(gw.url + '/');
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click();
  await expect(page).toHaveURL(/\/account$/);
});

test('the copy button copies the MCP URL', async ({ page, gw, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.goto(gw.url + '/');
  await page.getByRole('button', { name: 'Copy' }).click();
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(gw.url + '/mcp');
});

test('clients that do not ask for HTML get plain text', async ({ request, gw }) => {
  const r = await request.get(gw.url + '/', { headers: { Accept: '*/*' } });
  expect(r.headers()['content-type']).toContain('text/plain');
  expect(await r.text()).toContain(gw.url + '/mcp');
});
