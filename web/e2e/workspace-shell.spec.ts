import { expect, test } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { createServer, type ServerResponse } from 'node:http';
import { once } from 'node:events';

const scope = '/agents/';
const shellKey = `${scope}_workspace-shell`;
const first = '1111111111111111';
const second = '2222222222222222';
const incompatible = '3333333333333333';
const asset = (build: string) => `assets/main-${build}.js`;

// Run the actual Service Worker with a controllable network so a regression to network-first cannot pass by speed.
test('workspace shell revalidates behind navigation, stages deploys, and forgets a signed-out shell', async ({
  page,
  context,
}) => {
  const source = await readFile(new URL('../public/sw.js', import.meta.url), 'utf8');
  const documents: { tag: string; path: string; protocol: string }[] = [];
  const assets: string[] = [];
  let supported = '2';
  let build = first;
  let hold = false;
  let forceFull = false;
  const held: (() => void)[] = [];
  const reply = (res: ServerResponse, type: string, body: string) =>
    res.writeHead(200, { 'Content-Type': type, 'Cache-Control': 'private, no-cache' }).end(body);
  const server = createServer((req, res) => {
    const path = new URL(req.url ?? '/', 'http://localhost').pathname;
    if (path === '/signin') return reply(res, 'text/html', '<h1>Sign in</h1>');
    if (path === '/logout') {
      return res.writeHead(204, { 'Set-Cookie': 'session=; Path=/; Max-Age=0' }).end();
    }
    if (path === `${scope}sw.js`) {
      const manifest = { version: build, core: [asset(build)], files: [asset(build)] };
      return reply(
        res,
        'application/javascript',
        source.replace('/* offline manifest */ null', JSON.stringify(manifest)),
      );
    }
    if (path === `${scope}${asset(build)}`)
      return reply(res, 'text/javascript', 'export const present = true;');
    if (path.startsWith(`${scope}assets/`)) return res.writeHead(404).end();
    if (!req.headers.cookie?.includes('session=test'))
      return res.writeHead(302, { Location: '/signin' }).end();
    const requestedBuild = build;
    const tag = req.headers['if-none-match'] ?? '';
    const protocol = String(req.headers['x-harnessly-shell-protocol'] ?? '');
    documents.push({ path, tag, protocol });
    if (protocol && protocol !== supported) {
      return res
        .writeHead(426, { 'Content-Type': 'text/html', 'X-Harnessly-Shell-Upgrade': '1' })
        .end('<h1>Update required</h1>');
    }
    const headers = {
      'X-Harnessly-Workspace-Build': requestedBuild,
      'X-Harnessly-Shell-Protocols': supported,
      ETag: `"${requestedBuild}"`,
    };
    const respond = () => {
      if (tag === headers.ETag && !forceFull) return res.writeHead(304, headers).end();
      res
        .writeHead(200, { ...headers, 'Cache-Control': 'private, no-cache', 'Content-Type': 'text/html' })
        .end(
          `<h1>${requestedBuild}</h1><input aria-label="Draft"><script type="module" src="${scope}${asset(requestedBuild)}"></script>`,
        );
    };
    if (hold) held.push(respond);
    else respond();
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('test server has no port');
  const origin = `http://127.0.0.1:${address.port}`;
  try {
    await context.addCookies([{ name: 'session', value: 'test', url: origin }]);
    await page.goto(`${origin}${scope}`);
    await page.evaluate(async () => {
      await navigator.serviceWorker.register('/agents/sw.js?workspace=1', { scope: '/agents/' });
      await navigator.serviceWorker.ready;
    });
    await expect.poll(() => page.evaluate(() => !!navigator.serviceWorker.controller)).toBe(true);
    const coreAndShell = (version: string) =>
      page.evaluate(
        async ({ scope, shellKey, version, file }) => {
          const name = 'hx-app:' + encodeURIComponent(scope) + ':' + version;
          if (!(await caches.has(name))) return false;
          const cache = await caches.open(name);
          return !!(await cache.match(shellKey)) && !!(await cache.match(scope + file));
        },
        { scope, shellKey, version, file: asset(version) },
      );
    await expect.poll(() => coreAndShell(first)).toBe(true);
    await page.goto(`${origin}${scope}`);
    const routing = await page.evaluate(() => {
      const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming & {
        workerMatchedSourceType?: string;
      };
      return nav.workerMatchedSourceType;
    });
    if (routing !== undefined) expect(routing).toBe('race-network-and-fetch-handler');
    await context.setOffline(true);
    await page.goto(`${origin}${scope}`);
    await expect(page.getByRole('heading', { name: first })).toBeVisible();
    await context.setOffline(false);

    hold = true;
    const openChat = `${origin}${scope}chats/42`;
    await page.goto(openChat, { timeout: 5000 });
    await expect(page.getByRole('heading', { name: first })).toBeVisible();
    await expect.poll(() => documents.find(({ path }) => path.endsWith('/42'))?.tag).toBe(`"${first}"`);
    await page.getByRole('textbox', { name: 'Draft' }).fill('unsent message');
    hold = false;
    held.splice(0).forEach((respond) => respond());

    build = second;
    const otherTab = await context.newPage();
    await otherTab.goto(`${origin}${scope}chats/43`);
    await expect(otherTab.getByRole('heading', { name: first })).toBeVisible();
    await expect.poll(() => coreAndShell(second)).toBe(true);
    await expect(page.getByRole('textbox', { name: 'Draft' })).toHaveValue('unsent message');
    expect(await page.evaluate(async (file) => (await fetch(`/agents/${file}`)).status, asset(first))).toBe(
      200,
    );
    await otherTab.goto(`${origin}${scope}chats/44`);
    await expect(otherTab.getByRole('heading', { name: second })).toBeVisible();

    hold = true;
    forceFull = true;
    await otherTab.goto(`${origin}${scope}chats/45`, { timeout: 5000 });
    await expect.poll(() => documents.find(({ path }) => path.endsWith('/45'))?.tag).toBe(`"${second}"`);
    await page.evaluate(async () => {
      await fetch('/logout', { method: 'POST' });
      await new Promise<void>((resolve) => {
        const channel = new MessageChannel();
        channel.port1.onmessage = () => resolve();
        navigator.serviceWorker.controller!.postMessage({ type: 'hx-forget-page' }, [channel.port2]);
      });
    });
    hold = false;
    held.splice(0).forEach((respond) => respond());
    await expect.poll(() => coreAndShell(second)).toBe(false);
    await otherTab.goto(openChat);
    await expect(otherTab.getByRole('heading', { name: 'Sign in' })).toBeVisible();
    await context.addCookies([{ name: 'session', value: 'test', url: origin }]);
    await otherTab.goto(openChat);
    await expect(otherTab.getByRole('heading', { name: second })).toBeVisible();

    await otherTab.evaluate(() =>
      navigator.serviceWorker
        .register('/agents/sw.js?workspace=1&shell=2', { scope: '/agents/' })
        .then(() => undefined),
    );
    await expect
      .poll(() => otherTab.evaluate(() => navigator.serviceWorker.controller?.scriptURL))
      .toContain('&shell=2');
    build = incompatible;
    supported = '3';
    await otherTab.goto(`${origin}${scope}chats/46`);
    await expect.poll(() => documents.find(({ path }) => path.endsWith('/46'))?.protocol).toBe('2');
    await expect.poll(() => coreAndShell(incompatible)).toBe(false);
    await otherTab.setExtraHTTPHeaders({ 'X-Harnessly-Shell-Protocol': '2' });
    const blocked = await otherTab.goto(`${origin}${scope}chats/47?probe=shell`);
    expect(blocked?.status()).toBe(426);
    await expect(otherTab.getByRole('heading', { name: 'Update required' })).toBeVisible();
    expect(assets).not.toContain(incompatible);
  } finally {
    server.closeAllConnections();
    await new Promise<void>((resolve) => server.close(() => resolve()));
  }
});
