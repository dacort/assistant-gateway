import { expect, type Page } from '@playwright/test';
import { ADMIN_PASSWORD, addAuthenticator, type Gateway } from './gateway';

// Steps a person takes in the browser, shared by the specs.

export const OWNER = 'owner@e2e.test';
export const PARTNER = 'partner@e2e.test';

/** First visit: /login sends you to /setup; the admin password makes you owner. */
export async function setupOwner(page: Page, gw: Gateway, email = OWNER) {
  await page.goto(gw.url + '/login');
  await expect(page).toHaveURL(/\/setup$/);
  await page.getByLabel('Your email').fill(email);
  await page.getByLabel('Admin password').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Create owner account' }).click();
  await expect(page).toHaveURL(/\/account\/passkeys$/);
  await expect(page.getByText('Signed in as ' + email)).toBeVisible();
}

/** Adds a passkey from the passkeys page using a virtual authenticator. */
export async function addPasskey(page: Page, name: string) {
  await addAuthenticator(page);
  await page.goto(new URL('/account/passkeys', page.url()).toString());
  await page.getByLabel('Name').fill(name);
  await page.getByRole('button', { name: 'Add a passkey' }).click();
  await expect(page.getByRole('cell', { name: new RegExp('^' + name) })).toBeVisible();
}

export async function signOut(page: Page) {
  await page.getByRole('button', { name: 'Sign out' }).first().click();
  await expect(page).toHaveURL(/\/login/);
}

export async function signInWithPasskey(page: Page, gw: Gateway) {
  await page.goto(gw.url + '/login');
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click();
  await expect(page).toHaveURL(/\/account$/);
}

/** Asks for an email link and follows it, as from the mail app. */
export async function signInWithEmail(page: Page, gw: Gateway, email: string) {
  const before = (await gw.mail(email)).length;
  await page.goto(gw.url + '/login');
  await page.getByLabel('Or email me a sign-in link').fill(email);
  await page.getByRole('button', { name: 'Send link' }).click();
  await expect(page.getByRole('heading', { name: 'Check your email' })).toBeVisible();
  const link = await gw.linkFrom(email, before);
  await page.goto(link);
  await page.getByRole('button', { name: 'Sign in' }).click();
  return link;
}

/** Owner invites someone; returns the invite link shown on the page. */
export async function invite(page: Page, gw: Gateway, email: string): Promise<string> {
  await page.goto(gw.url + '/account/household');
  await page.getByLabel('Invite someone by email').fill(email);
  await page.getByRole('button', { name: 'Create invite' }).click();
  const link = await page.locator('input[readonly]').inputValue();
  expect(link).toContain('/invite?token=');
  return link;
}

export async function acceptInvite(page: Page, link: string, email: string) {
  await page.goto(link);
  await expect(page.getByText(`You've been invited as ${email}`)).toBeVisible();
  await page.getByRole('button', { name: 'Create my account' }).click();
  await expect(page).toHaveURL(/\/account\/passkeys$/);
  await expect(page.getByText('Signed in as ' + email)).toBeVisible();
}

/**
 * Connects a Google account through the gateway's chooser and the (fake)
 * Google consent screen. By default it picks every service and allows every
 * scope; `off` turns services off in the chooser and `untick` unticks scopes
 * (short names, e.g. 'calendar.events.readonly') on Google's screen.
 */
export async function connectGoogle(page: Page, gw: Gateway, account: string,
  opts: { off?: string[]; untick?: string[]; heading?: string } = {}) {
  await page.goto(gw.url + '/account');
  await page.getByRole('link', { name: 'Connect Google' }).click();
  for (const service of opts.off ?? []) {
    await page.getByRole('group', { name: service }).getByText('Off').click();
  }
  await page.getByRole('button', { name: 'Continue to Google' }).click();
  await page.getByLabel('Google account').fill(account);
  for (const scope of opts.untick ?? []) await page.getByLabel('Allow ' + scope).uncheck();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page).toHaveURL(/\/account/);
  const heading = opts.heading ?? 'Gmail and Calendar';
  await expect(page.getByRole('cell', { name: new RegExp('^' + heading + ' ' + account.replace('.', '\\.')) })).toBeVisible();
}

/**
 * Connects GitHub through the gateway's GitHub App: the connect page, the
 * (fake) GitHub authorize screen, and, when the App isn't installed for that
 * login yet, GitHub's install page, on all repos or only `repo`.
 */
export async function connectGitHubApp(page: Page, gw: Gateway, login: string, opts: { repo?: string; reconnect?: boolean } = {}) {
  await page.goto(gw.url + '/account');
  await page.getByRole('link', { name: opts.reconnect ? 'Reconnect' : 'Connect GitHub' }).first().click();
  await expect(page.getByRole('heading', { name: opts.reconnect ? 'Reconnect GitHub' : 'Connect GitHub' })).toBeVisible();
  await page.getByRole('button', { name: 'Continue to GitHub' }).click();
  await page.getByLabel('GitHub login').fill(login);
  await page.getByRole('button', { name: 'Authorize' }).click();
  if (!opts.reconnect) {
    await expect(page.getByRole('heading', { name: 'Install e2e-gateway' })).toBeVisible();
    await page.getByLabel('Install on login').fill(login);
    if (opts.repo) await page.getByLabel('Only this repo').fill(opts.repo);
    await page.getByRole('button', { name: 'Install' }).click();
    await expect(page.getByRole('heading', { name: 'Installed' })).toBeVisible();
    // GitHub then opens the App's Setup URL, the account page.
    await page.goto(gw.url + '/account');
  }
  await expect(page).toHaveURL(/\/account$/);
  await expect(page.getByText(`Connected as ${login}, read only.`)).toBeVisible();
}
