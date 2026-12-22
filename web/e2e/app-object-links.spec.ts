import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { agreeApp } from './deck-rig';
import { startRuntime } from './runtime';

const host = 'work.example.test';
const boards = `https://${host}/boards/board-1`;
const docs = `https://${host}/notes/doc-1?display=web#section`;
const catalog = [
  { id: 'example.boards', name: 'Example boards', prefix: 'boards' },
  { id: 'example.notes', name: 'Example notes', prefix: 'notes' },
  { id: 'example.waiting', name: 'Waiting for consent', prefix: 'waiting' },
];

test('pasted and newly published app objects open without enabling the app in the chat', async ({
  page,
}, info) => {
  const rt = await startRuntime({
    env: { RUNTIME_WEB_FEATURES: 'chats', RUNTIME_APPS_PERMISSIONS: 'on' },
  });
  try {
    for (const { id, name, prefix } of catalog) {
      const dir = join(rt.root, id);
      mkdirSync(join(dir, 'harnessly'), { recursive: true });
      writeFileSync(
        join(dir, 'harnessly', 'app.json'),
        JSON.stringify({
          id,
          name,
          description: `Test ${name}`,
          version: '1.0.0',
          harnessly: '>=0.17',
          trust: 'sandboxed',
          activation: { on: ['manual'] },
          targets: ['pane', 'chat'],
          permissions: prefix === 'waiting' ? ['files.read:src/**'] : [],
          network: { frames: [host] },
          views: [
            {
              id: 'object',
              title: name,
              targets: ['pane'],
              entry: `https://${host}/viewer/{object}`,
              objectLinks: [`https://${host}/${prefix}/{object}`],
            },
            { id: 'card', targets: ['chat'], entry: `https://${host}/viewer/card` },
          ],
          chat: { cards: ['card'], links: [{ match: `https://${host}/${prefix}/*`, card: 'card' }] },
        }),
      );
      execFileSync(join(rt.home, 'bin', 'harnessly'), ['app', 'install', dir], {
        env: {
          ...process.env,
          HOME: rt.home,
          HARNESSLY_DATA_DIR: join(rt.home, '.harnessly'),
          RUNTIME_APPS_PERMISSIONS: 'on',
        },
      });
    }
    const opened: string[] = [];
    await page.route(`https://${host}/**`, async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path.startsWith('/viewer/')) opened.push(path);
      await route.fulfill({ contentType: 'text/html', body: `<h1>${path}</h1>` });
    });
    type Chat = { id: string; apps?: string[] };
    const chats = new Map<string, Chat>();
    await page.routeWebSocket(/\/socket(?:\?|$)/, (ws) => {
      const server = ws.connectToServer();
      server.onMessage((raw) => {
        const frame = JSON.parse(String(raw)) as {
          f: string;
          ch?: string;
          data?: { conversations?: Chat[] };
          e?: { type: string; conv?: Chat };
        };
        if (frame.f === 'snapshot' && frame.ch === 'convs')
          for (const conv of frame.data?.conversations ?? []) chats.set(conv.id, conv);
        if (frame.e?.type === 'conversation_upsert' && frame.e.conv) chats.set(frame.e.conv.id, frame.e.conv);
        ws.send(raw);
      });
    });
    await page.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
    await page.goto(rt.url);
    const setup = page.getByTestId('setup-form');
    await setup.locator('input[name=password]').fill('correct horse');
    await setup.locator('input[name=confirm]').fill('correct horse');
    await setup.locator('button[type=submit]').click();
    await expect(page.locator('.hx-composer__input')).toBeVisible();
    for (const { id, prefix } of catalog) if (prefix !== 'waiting') await agreeApp(page, id);

    const send = async (text: string) => {
      const input = page.locator('.hx-composer__input');
      await input.fill(text);
      await input.press('Enter');
      await expect(
        page.locator('.hx-feed').getByText(`Fake agent reply: ${text}`, { exact: false }).last(),
      ).toBeVisible();
    };
    const pane = page.locator('.hx-pane');
    const frame = (name: string, slug: string) =>
      page
        .frameLocator(`iframe[title="${name}"]`)
        .getByRole('heading', { name: `/viewer/${slug}`, exact: true });
    const pasted = page.locator('.hx-msg-user');
    const boardAction = pasted.getByRole('button', { name: /Open in the pane.*Example boards/ });
    const docAction = pasted.getByRole('button', { name: /Open in the pane.*Example notes/ });
    await send(boards);
    await expect(boardAction).toBeVisible();
    await expect(pane).toHaveCount(0);
    expect(opened).toEqual([]);
    await boardAction.click();
    await expect(frame('Example boards', 'board-1')).toBeVisible();
    await send(docs);
    await expect(docAction).toBeVisible();
    await expect(pasted.locator(`a[href="${docs}"]`)).toBeVisible();
    expect(opened).not.toContain('/viewer/doc-1');
    await docAction.click();
    await expect(frame('Example notes', 'doc-1')).toBeVisible();
    await page.screenshot({ path: info.outputPath('opened-note.png') });
    const chatURL = page.url();
    const conv = new URL(chatURL).pathname.split('/').at(-1) ?? '';
    await expect.poll(() => chats.has(conv)).toBe(true);
    expect(chats.get(conv)?.apps ?? []).toEqual([]);

    const published = new Map<string, string>();
    page.on('response', async (res) => {
      if (!res.ok() || res.request().method() !== 'GET' || !res.url().includes('/pane-intents?')) return;
      const body = (await res.json().catch(() => null)) as {
        intents?: { id: string; command: { tab?: string; target?: string } }[];
      } | null;
      for (const { id, command } of body?.intents ?? [])
        if (command.tab === 'app-object' && command.target) published.set(command.target, id);
    });
    const waitForPublish = async (address: string) => {
      await expect.poll(() => published.get(address)).toBeTruthy();
      await expect
        .poll(() =>
          page.evaluate(
            (id) =>
              Object.keys(localStorage).some(
                (key) =>
                  key.startsWith('hx:pane-intents-seen:') &&
                  (JSON.parse(localStorage.getItem(key) ?? '[]') as string[]).includes(id),
              ),
            published.get(address)!,
          ),
        )
        .toBe(true);
    };
    await send('publish fixture board');
    await waitForPublish(`https://${host}/boards/published-board`);
    const tab = (name: string) => pane.locator('.hx-tab').filter({ hasText: name });
    await tab('Example boards').click();
    await expect(frame('Example boards', 'published-board')).toBeVisible();
    await page.getByRole('button', { name: 'user Settings', exact: true }).click();
    // The first visit to Settings offers its tour; the switch is on the Interface page.
    await page.getByRole('dialog').getByRole('button', { name: 'Not now', exact: true }).click();
    await page
      .getByRole('navigation', { name: 'Settings sections' })
      .getByRole('button', { name: 'Interface', exact: true })
      .click();
    const autoOpen = page.getByRole('switch', { name: 'Documents and boards', exact: true });
    await expect(autoOpen).toBeVisible();
    await autoOpen.click();
    await expect(autoOpen).not.toBeChecked();
    await page.goto(chatURL);
    await send('publish fixture note');
    await waitForPublish(`https://${host}/notes/published-note`);
    await tab('Example notes').click();
    await expect(frame('Example notes', 'doc-1')).toBeVisible();
    expect(opened).not.toContain('/viewer/published-note');
    expect(chats.get(conv)?.apps ?? []).toEqual([]);

    const waiting = `https://${host}/waiting/consent-required`;
    await send(waiting);
    await expect(pasted.last().locator(`a[href="${waiting}"]`)).toBeVisible();
    await expect(pasted.last().getByRole('button', { name: /Open in the pane/ })).toHaveCount(0);
    expect(opened).not.toContain('/viewer/consent-required');

    await send('https://unrelated.example.test/elsewhere');
    await expect(pasted.last().getByRole('button', { name: /Open in the pane/ })).toHaveCount(0);
  } finally {
    await rt.stop();
  }
});
