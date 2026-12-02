import { createServer } from 'node:http';
import { expect, test } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime, type Runtime } from './runtime';

test.use({ reducedMotion: 'reduce', viewport: { width: 390, height: 844 } });

// The unified Connections screen on a phone: two accounts of one tracker stay separate rows, search narrows
// them, the catalog opens on its own, and «Connect in chat» only prepares a draft: no chat is sent, no record is made.
test('the unified connections screen works on a phone and connects through an unsent draft', async ({
  page,
}) => {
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
    if (path === '/api/users/me') {
      res
        .writeHead(200, { 'Content-Type': 'application/json' })
        .end(JSON.stringify({ id: account, login: account.toLowerCase(), fullName: account }));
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

    for (const name of ['Personal', 'Work']) {
      const created = await page.request.post(`${rt.url}/api/platform/connections`, {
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
    }

    // Records and chats the page could make on its way to the draft.
    const writes: string[] = [];
    page.on('request', (request) => {
      const path = new URL(request.url()).pathname;
      if (request.method() !== 'GET' && /\/api\/(platform|chats?|sessions?)\b/.test(path)) {
        writes.push(`${request.method()} ${path}`);
      }
    });

    await page.goto(new URL('settings/connections', page.url()).href);
    const screen = page.locator('section.hx-ca');
    const row = (name: string) =>
      screen.locator('.hx-ca-row', { has: page.locator('strong', { hasText: name }) });
    await expect(row('Personal')).toBeVisible();
    await expect(row('Work')).toBeVisible();
    // The screen fits the phone: no row runs past its edge.
    for (const name of ['Personal', 'Work']) {
      const box = await row(name).boundingBox();
      expect(box && box.x >= 0 && box.x + box.width <= 390).toBe(true);
    }

    await screen.getByRole('searchbox', { name: 'Search connections' }).fill('work');
    await expect(row('Work')).toBeVisible();
    await expect(row('Personal')).toHaveCount(0);

    await row('Work').click();
    await expect(screen.getByText('Agent route', { exact: true })).toBeVisible();
    await page.screenshot({ path: test.info().outputPath('connections-phone-account.png') });

    await screen.getByRole('navigation').getByRole('button', { name: 'Catalog', exact: true }).click();
    await expect(page.getByPlaceholder('Search services or paste a link…')).toBeVisible();
    await page.screenshot({ path: test.info().outputPath('connections-phone-catalog.png') });

    await screen.getByRole('button', { name: 'Connect in chat', exact: true }).click();
    const input = page.locator('.hx-stage .hx-composer__input');
    await expect(input).toHaveValue(/^Connect a service or account to Harnessly:/);
    await page.screenshot({ path: test.info().outputPath('connections-phone-draft.png') });
    // The draft is only a draft: the page sent nothing and changed nothing on its way to the composer.
    expect(writes).toEqual([]);
    await expect(page.locator('.hx-feed p')).toHaveCount(0);
    const listed = await page.request.get(`${rt.url}/api/platform/connections`);
    expect((await listed.json()).connections).toHaveLength(2);
  } finally {
    await rt?.stop();
    await new Promise<void>((closed) => tracker.close(() => closed()));
  }
});
