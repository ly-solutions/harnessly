import { execFile, spawn } from 'node:child_process';
import { lstatSync, mkdirSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { chromium, expect, type BrowserContext } from '@playwright/test';

const execute = promisify(execFile);
const fixture = resolve('../tools/desktop-bench/host-ui-perf.js');

export async function visibleWindow(pid: number, launched: number) {
  const tool = process.env.HARNESSLY_TEST_MAC_WINDOW_PROBE;
  if (!tool) throw new Error('Missing macOS window probe');
  await execute(tool, [String(pid)]);
  return performance.now() - launched;
}

export async function idleCpu(pid: number): Promise<unknown> {
  const { stdout } = await execute('python3', [
    resolve('../tools/desktop-bench/gpu-diagnostic.py'),
    '--idle',
    String(pid),
  ]);
  return JSON.parse(stdout);
}

// Keep the signed-in test workspace intact. Evict one family of caches at a
// time so shader/code cache warmup is distinguishable from HTTP traffic.
const removeTestCaches = (path: string, names: ReadonlySet<string>, depth = 0) => {
  for (const entry of readdirSync(path, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    const directory = join(path, entry.name);
    if (names.has(entry.name)) rmSync(directory, { recursive: true });
    else if (depth < 3) removeTestCaches(directory, names, depth + 1);
  }
};

const profileLocks = (root: string) =>
  [
    root,
    ...readdirSync(root)
      .filter((name) => name.startsWith('DataStore-'))
      .map((name) => join(root, name)),
  ].flatMap((path) =>
    ['SingletonLock', 'SingletonSocket', 'SingletonCookie'].flatMap((name) =>
      lstatSync(join(path, name), { throwIfNoEntry: false }) ? [name] : [],
    ),
  );

export async function measureStartup(binary: string, root: string, profile: string) {
  const cache = join(profile, 'cef');
  const results = [];
  for (const { temperature, clear } of [
    { temperature: 'first warm launch', clear: [] },
    { temperature: 'cold HTTP cache', clear: ['Cache', 'Code Cache'] },
    { temperature: 'warm HTTP cache', clear: [] },
    { temperature: 'cold GPU cache', clear: ['GPUCache', 'DawnWebGPUCache', 'GrShaderCache', 'ShaderCache'] },
    { temperature: 'second warm launch', clear: [] },
  ]) {
    if (clear.length) removeTestCaches(cache, new Set(clear));
    const locksBeforeStart = profileLocks(cache);
    const proof = join(root, 'desktop-startup-proof');
    rmSync(proof, { force: true });
    const requested = performance.now();
    const desktop = spawn(binary, [], {
      env: { ...process.env, HARNESSLY_CEF_HOME: profile, HARNESSLY_CEF_STARTUP_PROOF: proof },
      stdio: ['ignore', 'ignore', 'pipe'],
    });
    try {
      if (!desktop.pid) throw new Error('Could not relaunch the signed app');
      const firstWindow = visibleWindow(desktop.pid, requested).catch((error: unknown) => ({
        error: String(error),
      }));
      const phases: Record<string, number> = {};
      let interactiveMs: number | null = null;
      let partial = '';
      desktop.stderr.setEncoding('utf8');
      desktop.stderr.on('data', (data: string) => {
        process.stderr.write(data);
        const lines = (partial + data).split('\n');
        partial = lines.pop() ?? '';
        for (const line of lines) {
          const marker = /^desktop-startup (\w+) (\d+\.\d+)$/.exec(line);
          if (!marker) continue;
          phases[marker[1]] = Number(marker[2]);
          if (marker[1] === 'hub_interactive') interactiveMs = performance.now() - requested;
        }
      });
      const status = await new Promise<number | null>((done, fail) => {
        desktop.once('error', fail);
        desktop.once('close', done);
      });
      const windowMs = await firstWindow;
      expect(status).toBe(0);
      expect(interactiveMs).not.toBeNull();
      results.push({
        temperature,
        locksBeforeStart,
        windowMs,
        interactiveMs,
        phases,
        ...JSON.parse(readFileSync(proof, 'utf8')),
      });
    } finally {
      desktop.kill();
    }
  }
  return results;
}

export async function measureChrome(root: string, address: string, authenticated: BrowserContext) {
  const profile = join(root, 'stock-chrome-profile');
  mkdirSync(profile);
  const launched = performance.now();
  const chrome = spawn(
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    [
      '--remote-debugging-port=0',
      `--user-data-dir=${profile}`,
      '--no-first-run',
      '--window-size=1200,800',
      'about:blank',
    ],
    { stdio: 'ignore' },
  );
  if (!chrome.pid) throw new Error('Could not launch Google Chrome');
  try {
    const firstWindowMs = await visibleWindow(chrome.pid, launched);
    let port = '';
    await expect
      .poll(() => {
        try {
          port = readFileSync(join(profile, 'DevToolsActivePort'), 'utf8').split('\n')[0];
        } catch {
          /* starting */
        }
        return port;
      })
      .toMatch(/^\d+$/);
    const browser = await chromium.connectOverCDP(`http://127.0.0.1:${port}`);
    try {
      const context = browser.contexts()[0];
      await context.addCookies(await authenticated.cookies(address));
      const page = context.pages()[0] ?? (await context.newPage());
      await page.goto(address);
      const windowProbe = process.env.HARNESSLY_TEST_MAC_WINDOW_PROBE!;
      await execute(windowProbe, [String(chrome.pid), 'activate']);
      await page.bringToFront();
      await page.waitForFunction('!document.hidden && document.hasFocus()');
      await expect(
        page.getByText('Fake agent reply: Desktop journey chat', { exact: false }).first(),
      ).toBeVisible();
      await page.addScriptTag({ path: fixture });
      const frames = await page.evaluate(`window.harnesslyPerformanceFixture.run(
        document.querySelector('.hx-feed'),
        window.harnesslyPerformanceFixture.toggleHubPanel
      )`);
      await page.evaluate(
        "window.harnesslyPerformanceFixture.input(document.querySelector('.hx-composer__input')); true",
      );
      await page.keyboard.type('latency baseline', { delay: 32 });
      const keyToNextFrameMs = await page.evaluate(
        'new Promise(resolve => requestAnimationFrame(() => resolve(window.harnesslyInputFrameMs)))',
      );
      const point = await page.evaluate<{ x: number; y: number }>(
        'window.harnesslyPerformanceFixture.observeFileDrop()',
      );
      const pageCdp = await context.newCDPSession(page);
      const data = { items: [], files: [join(root, 'perf-50mib.bin')], dragOperationsMask: 1 };
      await pageCdp.send('Input.dispatchDragEvent', { type: 'dragEnter', ...point, data });
      for (let i = 0; i < 32; ++i) {
        await pageCdp.send('Input.dispatchDragEvent', {
          type: 'dragOver',
          x: point.x + (i % 10),
          y: point.y,
          data,
        });
        await new Promise((resolve) => setTimeout(resolve, 16));
      }
      await pageCdp.send('Input.dispatchDragEvent', { type: 'drop', ...point, data });
      const drop = await page.waitForFunction('window.harnesslyFileDrop()');
      const fileDrop = await drop.jsonValue();
      expect(fileDrop).toMatchObject({ bytes: 50 * 1024 * 1024 });
      await page.waitForFunction("!document.querySelector('.hx-attach[data-status=uploading]')");
      const webGpu = await page.evaluate('window.harnesslyPerformanceFixture.gpu()');
      const idle = await idleCpu(chrome.pid);
      const cdp = await browser.newBrowserCDPSession();
      const chromeGpu = await cdp.send('SystemInfo.getInfo');
      return { firstWindowMs, frames, keyToNextFrameMs, fileDrop, webGpu, idle, chromeGpu };
    } finally {
      await browser.close();
    }
  } finally {
    chrome.kill();
  }
}
