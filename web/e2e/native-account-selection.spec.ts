import { createServer } from 'node:http';
import { expect, test } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime, type Runtime } from './runtime';

test.use({ reducedMotion: 'reduce' });

test('a chat link chooses a tracker account without guessing and retains that choice on refusal', async ({
  page,
}) => {
  const calls: string[] = [];
  let workRevoked = false;
  const tracker = createServer((req, res) => {
    const path = new URL(req.url ?? '/', 'http://localhost').pathname;
    const account =
      req.headers.authorization === 'Bearer fixture-work'
        ? 'Work'
        : req.headers.authorization === 'Bearer fixture-personal'
          ? 'Personal'
          : '';
    if (!account) {
      res.writeHead(401).end();
      return;
    }
    const json = (body: object) =>
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
    if (path === '/api/users/me') {
      json({ id: account, login: account.toLowerCase(), fullName: account });
    } else if (path === '/api/issues/DEMO-12') {
      calls.push(account);
      if (account === 'Work' && workRevoked) res.writeHead(403).end();
      else json({ id: 'fixture-12', idReadable: 'DEMO-12', summary: `${account} task` });
    } else {
      res.writeHead(404).end();
    }
  });
  await new Promise<void>((ready) => tracker.listen(0, '127.0.0.1', ready));
  let rt: Runtime | undefined;
  try {
    const addr = tracker.address();
    if (!addr || typeof addr === 'string') throw new Error('Expected a TCP address');
    const baseUrl = `http://127.0.0.1:${addr.port}`;
    rt = await startRuntime({ env: { RUNTIME_WEB_FEATURES: 'chats,unified-connections' } });
    await page.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
    await page.goto(rt.url);
    const setup = page.getByTestId('setup-form');
    await setup.locator('input[name=password]').fill('correct horse');
    await setup.locator('input[name=confirm]').fill('correct horse');
    await setup.locator('button[type=submit]').click();
    await expect(setup).toBeHidden();

    const api = `${rt.url}/api/platform`;
    const accountIDs = new Map<string, string>();
    for (const name of ['Personal', 'Work']) {
      const created = await page.request.post(`${api}/connections`, {
        headers: { Origin: rt.url },
        data: {
          name,
          detection: {
            kind: 'youtrack',
            baseUrl,
            deployment: 'server',
            methods: [{ id: 'pat', fields: [{ id: 'token', secret: true }] }],
            capabilities: ['issues'],
          },
          method: 'pat',
          credentials: { token: `fixture-${name.toLowerCase()}` },
        },
      });
      expect(created.status()).toBe(200);
      accountIDs.set(name, (await created.json()).connection.id);
    }
    expect(accountIDs.get('Personal')).not.toBe(accountIDs.get('Work'));
    const bare = await page.request.get(`${api}/task?key=DEMO-12`);
    expect(bare.status()).toBe(409);
    expect(await bare.json()).toMatchObject({ error: 'account-required' });
    expect(calls).toEqual([]);

    // Refresh the page's list of connection hosts before sending the fake agent a link to this instance.
    await page.goto(rt.url);
    await page
      .getByRole('button', { name: /new chat/i })
      .first()
      .click();
    const input = page.locator('.hx-composer__input');
    await input.fill(`See [Task fixture](${baseUrl}/issue/DEMO-12).`);
    await input.press('Enter');
    const answer = page.locator('.hx-feed p').filter({ hasText: 'Fake agent reply: See' }).first();
    await answer.getByText('Task fixture', { exact: true }).click();
    const pane = page.locator('.hx-pane');
    await expect(pane.getByRole('heading', { name: 'Choose an account' })).toBeVisible();
    await expect(pane.getByText('Harnessly machine', { exact: true })).toBeVisible();
    await expect(pane.locator('iframe')).toHaveCount(0);
    expect(calls).toEqual([]);
    await page.screenshot({ path: test.info().outputPath('choose-native-account.png') });

    // An exact choice makes the first request to the selected account, even without a deployment tracker.
    const selected = page.waitForResponse((response) => {
      const url = new URL(response.url());
      return (
        url.pathname.endsWith('/api/platform/task') && url.searchParams.get('conn') === accountIDs.get('Work')
      );
    });
    await pane.getByRole('button', { name: /^Work ·/ }).click();
    expect((await selected).status()).toBe(200);
    await expect(pane.getByRole('heading', { name: 'Work task' })).toBeVisible();
    expect(calls).toEqual(['Work']);

    // A restored task tab must keep the account it was opened with, and must not show stale data.
    workRevoked = true;
    await page.reload();
    await expect(
      pane.getByText('This machine has no access to the tracker, so the card cannot be shown.'),
    ).toBeVisible();
    await expect(pane.getByRole('heading', { name: 'Work task' })).toHaveCount(0);
    expect(calls).toEqual(['Work', 'Work']);
    await page.screenshot({ path: test.info().outputPath('native-account-refused.png') });
  } finally {
    await rt?.stop();
    await new Promise<void>((closed) => tracker.close(() => closed()));
  }
});
