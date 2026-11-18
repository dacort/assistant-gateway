import { test, expect } from '../lib/gateway';
import { Assistant } from '../lib/assistant';
import { setupOwner } from '../lib/flows';

// Times are stored in UTC and shown in the viewer's own zone.
test.use({ timezoneId: 'America/Los_Angeles', locale: 'en-US' });

test('Home and Activity show times in the viewer\'s time zone', async ({ page, gw }) => {
  await setupOwner(page, gw);
  const claude = new Assistant(gw, 'Claude');
  await claude.connect(page);
  await claude.ok('whoami');

  await page.goto(gw.url + '/account');
  const row = page.getByRole('row', { name: /Claude/ });
  await expect(row).toContainText('1 calls · last just now');

  await page.goto(gw.url + '/account/audit');
  const when = page.getByRole('row', { name: /whoami/ }).locator('time');
  const expected = await when.evaluate(el => new Intl.DateTimeFormat('en-US', {
    timeZone: 'America/Los_Angeles', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit',
  }).format(new Date(el.getAttribute('datetime')!)));
  await expect(when).toHaveText(expected);
  await expect(when).not.toContainText('UTC');
});
