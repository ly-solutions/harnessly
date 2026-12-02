import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime, type Runtime } from './runtime';

// The consent flow does not use push. Headless Chromium lacks the worker's BadgeService binder.
test.use({ serviceWorkers: 'block', reducedMotion: 'reduce' });

test('an app write waits for a new confirmation after the selected account signs in again', async ({
  page,
}) => {
  const writes: string[] = [];
  const upstream = createServer(async (req, res) => {
    const login =
      req.headers.authorization === 'Bearer fixture-original'
        ? 'original'
        : req.headers.authorization === 'Bearer fixture-renewed'
          ? 'renewed'
          : '';
    if (!login) {
      res.writeHead(401, { 'WWW-Authenticate': 'Bearer realm="fixture"' }).end();
      return;
    }
    let body = '';
    for await (const chunk of req) body += String(chunk);
    const rpc = JSON.parse(body) as { id?: number; method: string };
    if (rpc.id === undefined) {
      res.writeHead(202).end();
      return;
    }
    let result: object = {};
    if (rpc.method === 'initialize') {
      result = {
        protocolVersion: '2025-03-26',
        capabilities: { tools: {} },
        serverInfo: { name: 'Write fixture', version: '1' },
      };
    } else if (rpc.method === 'tools/list') {
      result = { tools: [{ name: 'save_example', inputSchema: { type: 'object' } }] };
    } else if (rpc.method === 'tools/call') {
      writes.push(login);
      result = { content: [{ type: 'text', text: login }] };
    }
    res
      .writeHead(200, { 'Content-Type': 'application/json' })
      .end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, result }));
  });
  await new Promise<void>((ready) => upstream.listen(0, '127.0.0.1', ready));
  let rt: Runtime | undefined;
  try {
    const addr = upstream.address();
    if (!addr || typeof addr === 'string') throw new Error('Expected a TCP address');
    rt = await startRuntime({
      env: { RUNTIME_WEB_FEATURES: 'unified-connections', RUNTIME_APPS_PERMISSIONS: 'on' },
    });
    await page.addInitScript((seen) => {
      if (window === window.top) localStorage.setItem('hx:whats-new', seen);
    }, SEEN_ALL);
    await page.goto(rt.url);
    const setup = page.getByTestId('setup-form');
    await setup.locator('input[name=password]').fill('correct horse');
    await setup.locator('input[name=confirm]').fill('correct horse');
    await setup.locator('button[type=submit]').click();
    await expect(setup).toBeHidden();

    const api = `${rt.url}/api/platform/mcp`;
    const headers = { Origin: rt.url };
    const seeded = await page.request.post(api, {
      headers,
      data: {
        name: 'Work account',
        catalogId: 'linear',
        url: `http://127.0.0.1:${addr.port}/mcp`,
        header: { value: 'fixture-original' },
      },
    });
    expect(seeded.status()).toBe(200);
    const account = (await seeded.json()).server.id as string;
    const dir = join(rt.root, 'write-app');
    mkdirSync(join(dir, 'harnessly'), { recursive: true });
    mkdirSync(join(dir, 'ui'), { recursive: true });
    writeFileSync(
      join(dir, 'harnessly', 'app.json'),
      JSON.stringify({
        id: 'example.write',
        name: 'Write fixture',
        description: 'Saves an example via the selected account',
        version: '0.1.0',
        harnessly: '>=0.16.0',
        trust: 'sandboxed',
        targets: ['app'],
        permissions: ['connections.read', 'connections.act'],
        connections: [{ id: 'linear', access: 'all', reason: 'Save the example' }],
        views: [{ id: 'main', title: 'Main', entry: 'ui/index.html', targets: ['app'] }],
      }),
    );
    writeFileSync(
      join(dir, 'ui', 'index.html'),
      `<!doctype html>
      <button id="allow" disabled>Grant app access</button><button id="write" disabled>Save example</button>
      <p role="status">Starting</p><script src="/__hl/app-sdk.js"></script><script src="main.js"></script>`,
    );
    writeFileSync(
      join(dir, 'ui', 'main.js'),
      `void (async () => {
      const hl = await harnessly.connect();
      const c = (await hl.connections.list()).find((item) => item.id === 'linear').account;
      const allow = document.querySelector('#allow');
      const write = document.querySelector('#write');
      const status = document.querySelector('[role=status]');
      allow.disabled = false;
      allow.onclick = async () => {
        const allowed = await hl.connections.request(c, {access:'all'});
        write.disabled = !allowed.granted;
      };
      write.onclick = async () => {
        try {
          const answer = await hl.connections.call(c, 'save_example', {summary:'An example'});
          status.textContent = 'Saved as ' + answer.content[0].text;
        } catch (e) { status.textContent = e.message; }
      };
    })();`,
    );
    execFileSync(join(rt.home, 'bin', 'harnessly'), ['app', 'install', dir], {
      env: {
        HOME: rt.home,
        PATH: process.env.PATH,
        HARNESSLY_DATA_DIR: join(rt.home, '.harnessly'),
        RUNTIME_APPS_PERMISSIONS: 'on',
      },
    });
    const base = new URL(page.url()).pathname.startsWith('/agents') ? '/agents' : '';
    await page.evaluate((path) => {
      window.history.pushState({}, '', path);
      window.dispatchEvent(new PopStateEvent('popstate'));
    }, `${base}/apps/example.write`);
    const allow = page.getByRole('button', { name: /^Allow/ }).first();
    await expect(allow).toBeVisible({ timeout: 15_000 });
    await allow.click();
    const frame = page.frameLocator('iframe').first();
    const modal = page.locator('.hx-appconfirm');
    const yes = modal.getByRole('button', { name: 'OK', exact: true });
    await frame.getByRole('button', { name: 'Grant app access' }).click();
    await yes.click();
    const save = frame.getByRole('button', { name: 'Save example' });
    await save.click();
    await expect(modal).toContainText('tool save_example');
    await expect(modal).toContainText('Work account');
    expect(writes).toEqual([]);
    const rotated = await page.request.put(`${api}/${account}/header`, {
      headers,
      data: { value: 'fixture-renewed' },
    });
    expect(rotated.status()).toBe(200);
    await yes.click();
    const status = frame.getByRole('status');
    await expect(status).toContainText('the connection or its sign-in changed');
    expect(writes).toEqual([]);
    await page.screenshot({ path: test.info().outputPath('app-write-needs-new-confirmation.png') });
    await save.click();
    await expect(modal).toContainText('tool save_example');
    await yes.click();
    await expect(status).toHaveText('Saved as renewed');
    expect(writes).toEqual(['renewed']);
  } finally {
    await rt?.stop();
    await new Promise<void>((closed) => upstream.close(() => closed()));
  }
});
