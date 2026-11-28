import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { setupOwner, connectGitHubApp } from '../lib/flows';

test.use({
  gatewayEnv: {
    GITHUB_APP_CLIENT_ID: 'e2e-github-app',
    GITHUB_APP_CLIENT_SECRET: 'e2e-github-secret',
    GITHUB_APP_SLUG: 'e2e-gateway',
    GITHUB_TOKEN: undefined,
  },
});

test('GitHub App: authorize, install on one repo, read it, disconnect', async ({ page, gw }) => {
  await setupOwner(page, gw);
  const claude = new Assistant(gw);
  await claude.connect(page);
  expect((await claude.call('list_prs', { repo: 'octo/demo' })).text).toContain('no GitHub account');

  await connectGitHubApp(page, gw, 'octo', { repo: 'demo' });
  await expect(page.getByText('Installed on octo, 1 repo')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Change repos' })).toHaveAttribute('href', /settings\/installations\/42/);

  expect((await claude.ok('list_prs', { repo: 'octo/demo' })).items[0].title).toBe('PR seen by octo');
  // A repo the App isn't installed on looks missing; the error says how to fix it.
  const other = await claude.call('list_prs', { repo: 'octo/other' });
  expect(other.isError).toBe(true);
  expect(other.text).toContain('Change repos');

  const gh = (await claude.ok('whoami')).connectors.github;
  expect(gh).toMatchObject({ configured: true, login: 'octo', via: 'github_app', access: 'read' });
  expect(gh.installed_on[0]).toMatchObject({ account: 'octo', all_repos: false, repos: 1 });

  await page.getByRole('button', { name: 'Disconnect' }).last().click();
  await expect(page.getByText('Not connected.')).toBeVisible();
  expect((await claude.call('list_prs', { repo: 'octo/demo' })).text).toContain('no GitHub account');
});

test('GitHub App: tokens refresh, a revoked one asks to reconnect, reconnecting fixes it', async ({ page, gw }) => {
  await setupOwner(page, gw);
  // expiring* logins get access tokens that are stale at once, so every call refreshes.
  await connectGitHubApp(page, gw, 'expiring-octo');
  await expect(page.getByText('Installed on expiring-octo, all repos')).toBeVisible();
  const claude = new Assistant(gw);
  await claude.connect(page);
  // The connection survives a restart, and the stale token refreshes on use.
  await gw.restart();
  expect((await claude.ok('list_prs', { repo: 'expiring-octo/demo' })).items[0].title).toBe('PR seen by expiring-octo');
  expect((await claude.ok('list_prs', { repo: 'expiring-octo/demo' })).items.length).toBe(1);

  // The user revokes the App on GitHub.
  await fetch(gw.fake + '/_github/revoke?login=expiring-octo', { method: 'POST' });
  const r = await claude.call('list_prs', { repo: 'expiring-octo/demo' });
  expect(r.isError).toBe(true);
  expect(r.text).toContain('needs to be reconnected');
  expect((await claude.ok('whoami')).connectors.github.needs_reconnect).toBe(true);

  await page.goto(gw.url + '/account');
  await expect(page.getByText('Reconnect GitHub.')).toBeVisible();
  await connectGitHubApp(page, gw, 'expiring-octo', { reconnect: true });
  await expect(page.getByText('Reconnect GitHub.')).toHaveCount(0);
  expect((await claude.ok('list_prs', { repo: 'expiring-octo/demo' })).items[0].title).toBe('PR seen by expiring-octo');
});

test('GitHub App: a token still works instead', async ({ page, gw }) => {
  await setupOwner(page, gw);
  await page.goto(gw.url + '/account');
  await page.getByText('Use a personal access token instead').click();
  await page.getByPlaceholder('github_pat_...').fill('ghp_e2e_octo');
  await page.getByRole('button', { name: 'Save token' }).click();
  await expect(page.getByText('Connected as octo.')).toBeVisible();
  // Connecting through the App replaces the token.
  await connectGitHubApp(page, gw, 'octo');
  await expect(page.getByText('Connected as octo.')).toHaveCount(0);
});
