import { test, expect, ADMIN_PASSWORD } from '../lib/gateway';
import { OWNER, setupOwner, addPasskey, signOut, signInWithPasskey } from '../lib/flows';

test.describe('first run', () => {
  test('the first visitor sets up the owner, adds a passkey and signs back in with it', async ({ page, gw }) => {
    await setupOwner(page, gw);
    await addPasskey(page, 'Laptop');
    await signOut(page);

    // Signed out: account pages send you to sign in.
    await page.goto(gw.url + '/account');
    await expect(page).toHaveURL(/\/login\?next=/);

    await signInWithPasskey(page, gw);
    await expect(page.getByRole('heading', { name: 'Your account' })).toBeVisible();
    await expect(page.getByRole('link', { name: 'Household' })).toBeVisible();
  });

  test('setup refuses a wrong admin password and only happens once', async ({ page, gw }) => {
    await page.goto(gw.url + '/setup');
    await page.getByLabel('Your email').fill(OWNER);
    await page.getByLabel('Admin password').fill('wrong');
    await page.getByRole('button', { name: 'Create owner account' }).click();
    await expect(page.getByText('Wrong admin password')).toBeVisible();

    await setupOwner(page, gw);
    await signOut(page);
    await page.goto(gw.url + '/setup');
    await expect(page).toHaveURL(/\/login$/);
  });

  test.describe('with email but no admin password', () => {
    test.use({ gatewayEnv: { ADMIN_PASSWORD: undefined, OWNER_EMAIL: OWNER } });

    test('setup is finished from an emailed link sent only to OWNER_EMAIL', async ({ page, gw }) => {
      await page.goto(gw.url + '/setup');
      await page.getByLabel('Your email').fill('intruder@e2e.test');
      await page.getByRole('button', { name: 'Email me a link to finish' }).click();
      await expect(page.getByText('different owner address')).toBeVisible();

      await page.getByLabel('Your email').fill(OWNER);
      await page.getByRole('button', { name: 'Email me a link to finish' }).click();
      await expect(page.getByRole('heading', { name: 'Check your email' })).toBeVisible();
      await page.goto(await gw.linkFrom(OWNER));
      await page.getByRole('button', { name: 'Sign in' }).click();
      await expect(page).toHaveURL(/\/account\/passkeys$/);
      await expect(page.getByText('Signed in as ' + OWNER)).toBeVisible();
    });
  });

  test.describe('with no admin password and no email', () => {
    test.use({ gatewayEnv: { ADMIN_PASSWORD: undefined, SMTP_HOST: undefined } });

    test('setup needs the one-time code from the server log', async ({ page, gw, browser }) => {
      const line = gw.logs.find((l) => l.includes('"setup_code"'));
      expect(line, 'the gateway logs a setup code').toBeTruthy();
      const code: string = JSON.parse(line!).setup_code;

      await page.goto(gw.url + '/setup');
      await page.getByLabel('Your email').fill(OWNER);
      await page.getByLabel('Setup code').fill('wrong-code');
      await page.getByRole('button', { name: 'Create owner account' }).click();
      await expect(page.getByText('Wrong setup code')).toBeVisible();

      await page.getByLabel('Setup code').fill(code);
      await page.getByRole('button', { name: 'Create owner account' }).click();
      await expect(page).toHaveURL(/\/account\/passkeys$/);

      const other = await browser.newPage();
      await other.goto(gw.url + '/setup');
      await expect(other).toHaveURL(/\/login$/);
      await other.close();
    });
  });
});

test('the admin password still signs the owner in', async ({ page, gw, browser }) => {
  await setupOwner(page, gw);
  const ctx = await browser.newContext({ httpCredentials: { username: 'admin', password: ADMIN_PASSWORD } });
  const p = await ctx.newPage();
  await p.goto(gw.url + '/login/password?next=/account/household');
  await expect(p.getByRole('heading', { name: 'Household' })).toBeVisible();
  await ctx.close();
});
