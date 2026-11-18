import { test, expect } from '../lib/gateway';
import { OWNER, setupOwner, signOut, signInWithEmail } from '../lib/flows';

test('an emailed sign-in link works once', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await signOut(page);

  const link = await signInWithEmail(page, gw, OWNER);
  await expect(page).toHaveURL(/\/account$/);
  await signOut(page);

  await page.goto(link);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Link expired' })).toBeVisible();
});

test("the sign-in form doesn't reveal who has an account", async ({ page, gw }) => {
  await setupOwner(page, gw);
  await signOut(page);
  await page.getByLabel('Or email me a sign-in link').fill('stranger@e2e.test');
  await page.getByRole('button', { name: 'Send link' }).click();
  await expect(page.getByRole('heading', { name: 'Check your email' })).toBeVisible();
  expect(await gw.mail('stranger@e2e.test')).toHaveLength(0);
});

test('signing in from a protected page returns you to it', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await signOut(page);
  await page.goto(gw.url + '/account/audit');
  await expect(page).toHaveURL(/\/login\?next=%2Faccount%2Faudit/);
  const before = (await gw.mail(OWNER)).length;
  await page.getByLabel('Or email me a sign-in link').fill(OWNER);
  await page.getByRole('button', { name: 'Send link' }).click();
  await page.goto(await gw.linkFrom(OWNER, before));
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page).toHaveURL(/\/account\/audit$/);
});

test('sessions survive a restart (deploy)', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await gw.restart();
  await page.goto(gw.url + '/account');
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
});
