/// <reference lib="dom" />
import { expect, type Page, test } from '@playwright/test';

import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { type Runtime, startRuntime } from './runtime';

// One runtime, the machines of two organizations: the hub's list of the person's machines is stood in
// for by a route over /api/v2/machines (the real runtime answers every `machine=` of the page, as a standalone one
// does). A chat is in the list of its own machine only, so the first machine's socket says nothing of the chats: the
// one runtime behind both would name the second machine's chat as the first one's too. The person sees both machines
// with their organization, picks the second one for the new chat, and the chat is listed with the machine and the
// organization it is on.

const PASSWORD = 'correct horse';
const reply = (text: string) => `Fake agent reply: ${text}`;

let rt: Runtime;
let page: Page;

test.beforeAll(async ({ browser }) => {
  rt = await startRuntime({ env: { RUNTIME_WEB_FEATURES: 'chats' } });
  page = await browser.newPage();
  await page.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
  await page.routeWebSocket(
    (url) => url.pathname.endsWith('/api/v2/socket') && url.searchParams.get('machine') !== 'machine-two',
    (ws) => {
      const server = ws.connectToServer();
      server.onMessage((raw) => {
        const frame = JSON.parse(String(raw)) as {
          f: string;
          ch?: string;
          data?: { conversations: unknown[] };
        };
        if (frame.ch !== 'convs') return ws.send(raw);
        if (frame.f === 'snapshot' && frame.data)
          ws.send(JSON.stringify({ ...frame, data: { ...frame.data, conversations: [] } }));
      });
    },
  );
  await page.route(/\/api\/v2\/machines(\?|$)/, async (route) => {
    const res = await route.fetch();
    const own = (await res.json()) as Array<Record<string, unknown>>;
    if (!res.ok() || !Array.isArray(own)) return route.fulfill({ response: res });
    const first = { ...own[0], name: 'build', orgName: 'Acme' };
    const second = {
      ...own[0],
      id: 'machine-two',
      name: 'build',
      host: 'build-2.example.com',
      orgName: 'Globex',
    };
    await route.fulfill({ json: [first, second] });
  });
});

test.afterAll(async () => {
  await page?.close();
  await rt?.stop();
});

test('the machines of two organizations are in one runtime; a chat starts on the second one and its row says where it is', async () => {
  await page.goto(`${rt.url}/`);
  const setup = page.getByTestId('setup-form');
  await setup.locator('input[name=password]').fill(PASSWORD);
  await setup.locator('input[name=confirm]').fill(PASSWORD);
  await setup.locator('button[type=submit]').click();
  await expect(page.locator('.hx-composer__input')).toBeVisible();

  // The last row of the model's popover says which machine's account the new chat runs on and opens the list of them.
  await page.locator('.hx-composer .hx-model').first().click();
  const popover = page.locator('.hx-picker');
  const accountRow = popover.locator('[data-pane="main"] .hx-picker__vm').last();
  await accountRow.click();
  // Both machines are there, each under its organization; pick the second one.
  const groups = popover.locator('.hx-pk__grp');
  await expect(groups.filter({ hasText: 'Acme' })).toHaveCount(1);
  await expect(groups.filter({ hasText: 'Globex' })).toHaveCount(1);
  await popover.getByRole('option').filter({ hasText: 'Globex' }).click();
  await expect(accountRow).toContainText('Globex');
  await page.keyboard.press('Escape');

  await page.locator('.hx-composer__input').fill('hello from the second machine');
  const started = page.waitForRequest(/\/cmd\/conversation\.create/);
  await page.locator('.hx-composer__input').press('Enter');
  expect(new URL((await started).url()).searchParams.get('machine')).toBe('machine-two');
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  await expect(page.locator('.hx-feed').getByText(reply('hello from the second machine'))).toBeVisible({
    timeout: 60_000,
  });
  // The row is there under the chat's title (the agent may have named it by now), and its menu says where the chat is.
  const row = page.locator('.hx-sidebar .hx-item').filter({ hasText: /from the second machine/i });
  await expect(row).toHaveCount(1);
  await row.hover();
  await row.getByRole('button', { name: 'Chat actions', exact: true }).click();
  await expect(page.getByRole('menu', { name: 'Chat actions' })).toContainText('Globex');
  await page.screenshot({ path: process.env.FLEET_SHOT ?? 'fleet.png' });
});
