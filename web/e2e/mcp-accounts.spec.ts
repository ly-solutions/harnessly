import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime } from './runtime';

test('add a second MCP account in settings and call each account on the same endpoint', async ({ page }) => {
  const accounts = new Map([
    ['Bearer fixture-personal', 'personal'],
    ['Bearer fixture-work', 'work'],
  ]);
  const calls: string[] = [];
  const upstream = createServer(async (req, res) => {
    if (req.url !== '/mcp' || req.method !== 'POST') {
      res.writeHead(404).end();
      return;
    }
    const account = accounts.get(req.headers.authorization ?? '');
    if (!account) {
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
        serverInfo: { name: 'Account fixture', version: '1' },
      };
    } else if (rpc.method === 'tools/list') {
      result = { tools: [{ name: 'whoami', inputSchema: { type: 'object' } }] };
    } else if (rpc.method === 'tools/call') {
      calls.push(account);
      result = { content: [{ type: 'text', text: account }] };
    }
    res
      .writeHead(200, { 'Content-Type': 'application/json' })
      .end(JSON.stringify({ jsonrpc: '2.0', id: rpc.id, result }));
  });
  await new Promise<void>((ready) => upstream.listen(0, '127.0.0.1', ready));
  const addr = upstream.address();
  if (!addr || typeof addr === 'string') throw new Error('Expected a TCP address');
  const endpoint = `http://127.0.0.1:${addr.port}/mcp`;
  const rt = await startRuntime({ env: { RUNTIME_WEB_FEATURES: 'unified-connections' } });
  try {
    await page.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
    await page.goto(rt.url);
    const setup = page.getByTestId('setup-form');
    await setup.locator('input[name=password]').fill('correct horse');
    await setup.locator('input[name=confirm]').fill('correct horse');
    await setup.locator('button[type=submit]').click();
    await expect(setup).toBeHidden();

    const api = `${rt.url}/api/platform/mcp`;
    // Seed the already connected account through the real runtime, then add the second one through the UI.
    const seeded = await page.request.post(api, {
      headers: { Origin: rt.url },
      data: { name: 'Personal fixture', url: endpoint, header: { value: 'fixture-personal' } },
    });
    expect(seeded.status()).toBe(200);
    const first = (await seeded.json()).server.id as string;
    const settings = new URL('settings/connections', page.url()).href;
    await page.goto(`${settings}/${first}`);
    await expect(page.getByRole('heading', { name: 'Personal fixture', exact: true })).toBeVisible();
    await page.getByRole('button', { name: 'Connect another account', exact: true }).click();
    await page.getByLabel('Account name', { exact: true }).fill('Work fixture');
    await page.getByLabel('Token', { exact: true }).fill('fixture-work');
    const saved = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname.endsWith('/api/platform/mcp') &&
        response.request().method() === 'POST',
    );
    await page.getByRole('button', { name: 'Connect', exact: true }).click();
    const created = await saved;
    expect(created.status()).toBe(200);
    const second = (await created.json()).server.id as string;
    expect(second).not.toBe(first);
    await expect(page.getByRole('heading', { name: 'Work fixture', exact: true })).toBeVisible();
    await page.goto(settings);
    await expect(page.getByRole('button', { name: /^Personal fixture\b/ })).toBeVisible();
    await page.getByRole('button', { name: /^Work fixture\b/ }).click();
    await expect(page.getByText('Harnessly machine', { exact: true })).toBeVisible();
    await page.screenshot({ path: test.info().outputPath('two-mcp-accounts.png') });

    const token = readFileSync(join(rt.home, '.harnessly', 'cli-token'), 'utf8').trim();
    for (const [id, account] of [
      [first, 'personal'],
      [second, 'work'],
    ]) {
      const answer = await fetch(`${rt.url}/api/cli/mcp-proxy/${id}`, {
        method: 'POST',
        headers: {
          'x-cli-token': token,
          'Content-Type': 'application/json',
          Accept: 'application/json, text/event-stream',
        },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'whoami' } }),
      });
      expect(answer.status).toBe(200);
      expect((await answer.json()).result.content).toEqual([{ type: 'text', text: account }]);
    }
    expect(calls).toEqual(['personal', 'work']);
  } finally {
    await rt.stop();
    await new Promise<void>((closed) => upstream.close(() => closed()));
  }
});
