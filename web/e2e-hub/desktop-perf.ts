import { execFile, spawn } from 'node:child_process';
import { mkdirSync, readFileSync } from 'node:fs';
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

export async function measureChrome(root: string, address: string, authenticated: BrowserContext) {
  const profile = join(root, 'stock-chrome-profile');
  mkdirSync(profile);
  const launched = performance.now();
  const process = spawn(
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
  if (!process.pid) throw new Error('Could not launch Google Chrome');
  try {
    const firstWindowMs = await visibleWindow(process.pid, launched);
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
      await expect(
        page.getByText('Fake agent reply: Desktop journey chat', { exact: false }).first(),
      ).toBeVisible();
      await page.addScriptTag({ path: fixture });
      const frames = await page.evaluate(`window.harnesslyPerformanceFixture.run(
        document.querySelector('.hx-feed'),
        () => document.querySelector('button.hx-header__tools').click()
      )`);
      await page.evaluate(
        "window.harnesslyPerformanceFixture.input(document.querySelector('.hx-composer__input')); true",
      );
      await page.keyboard.type('latency baseline', { delay: 32 });
      const keyToNextFrameMs = await page.evaluate(
        'new Promise(resolve => requestAnimationFrame(() => resolve(window.harnesslyInputFrameMs)))',
      );
      const webGpu = await page.evaluate('window.harnesslyPerformanceFixture.gpu()');
      const idle = await idleCpu(process.pid);
      const cdp = await browser.newBrowserCDPSession();
      const chromeGpu = await cdp.send('SystemInfo.getInfo');
      return { firstWindowMs, frames, keyToNextFrameMs, webGpu, idle, chromeGpu };
    } finally {
      await browser.close();
    }
  } finally {
    process.kill();
  }
}
