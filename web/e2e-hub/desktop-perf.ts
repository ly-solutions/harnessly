import { execFile, spawn } from 'node:child_process';
import { cpSync, lstatSync, mkdirSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { basename, join, resolve } from 'node:path';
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

export async function measureStartup(binary: string, root: string, profile: string, workspaceShell: boolean) {
  const cache = join(profile, 'cef');
  const results = [];
  const coldHTTP = ['Cache', 'Code Cache', 'CacheStorage'];
  type Launch = {
    temperature: string;
    initialLoad: string;
    clear: string[];
    navMode?: 'http' | 'preload';
    prime?: boolean;
  };
  const samples: Launch[] = [
    { temperature: 'warm', initialLoad: 'deferred', clear: [] },
    { temperature: 'warm', initialLoad: 'direct', clear: [] },
    { temperature: 'warm', initialLoad: 'direct', clear: [] },
    { temperature: 'warm', initialLoad: 'deferred', clear: [] },
    { temperature: 'warm', initialLoad: 'deferred', clear: [] },
    { temperature: 'warm', initialLoad: 'direct', clear: [] },
    { temperature: 'cold HTTP cache', initialLoad: 'deferred', clear: coldHTTP },
    { temperature: 'cold HTTP cache', initialLoad: 'direct', clear: coldHTTP },
  ];
  const profiling = process.env.HARNESSLY_TEST_MAC_STARTUP_PROFILE === '1';
  const frontend = process.env.HARNESSLY_TEST_MAC_STARTUP_FRONTEND_AB === '1';
  const nativeTrace = process.env.HARNESSLY_TEST_MAC_STARTUP_NATIVE_TRACE === '1';
  const netLogDir =
    process.env.HARNESSLY_TEST_MAC_STARTUP_NETLOG === '1' ? process.env.E2E_LOGS_DIR : undefined;
  const chromiumTraceDir =
    process.env.HARNESSLY_TEST_MAC_STARTUP_CHROMIUM_TRACE === '1' ? process.env.E2E_LOGS_DIR : undefined;
  if (netLogDir) mkdirSync(netLogDir, { recursive: true });
  if (chromiumTraceDir) mkdirSync(chromiumTraceDir, { recursive: true });
  let launches = samples;
  const benchProfiles = new Map<string, string>();
  if (chromiumTraceDir) {
    expect(workspaceShell, 'the authenticated fixture registered its workspace worker').toBe(true);
    const http = { ...samples[1], temperature: 'warm HTTP cache', navMode: 'http' } as const;
    const preload = { ...samples[1], temperature: 'warm navigation preload', navMode: 'preload' } as const;
    for (const { navMode } of [http, preload]) {
      const target = join(root, `nav-profile-${navMode}`);
      cpSync(profile, target, {
        recursive: true,
        filter: (path) => !['SingletonLock', 'SingletonCookie', 'SingletonSocket'].includes(basename(path)),
      });
      benchProfiles.set(navMode, target);
    }
    launches = [
      { ...http, prime: true },
      { ...preload, prime: true },
      ...Array.from({ length: 5 }, (_, i) => (i % 2 ? [preload, http] : [http, preload])).flat(),
    ];
  } else if (netLogDir) launches = Array.from({ length: 5 }, () => samples[1]);
  else if (nativeTrace) {
    launches = Array.from({ length: 5 }, (_, i) =>
      i % 2 === 0 ? [samples[0], samples[1]] : [samples[1], samples[0]],
    ).flat();
  } else if (frontend) launches = Array.from({ length: 5 }, () => samples[0]);
  else if (profiling) launches = samples.slice(0, 6);
  for (const { temperature, initialLoad, clear, navMode, prime } of launches) {
    if (clear.length) removeTestCaches(cache, new Set(clear));
    const selectedProfile = navMode ? benchProfiles.get(navMode)! : profile;
    const locksBeforeStart = profileLocks(join(selectedProfile, 'cef'));
    const proof = join(root, 'desktop-startup-proof');
    const netLogPath =
      netLogDir && !prime ? join(netLogDir, `startup-${results.length + 1}.netlog.json`) : undefined;
    const chromiumTracePath =
      chromiumTraceDir && !prime
        ? join(chromiumTraceDir, `startup-${results.length + 1}.chromium.json`)
        : undefined;
    rmSync(proof, { force: true });
    const requested = performance.now();
    const requestedEpoch = performance.timeOrigin + requested;
    const execMonotonicNs = process.hrtime.bigint().toString();
    const desktop = spawn(binary, [], {
      env: {
        ...process.env,
        HARNESSLY_CEF_HOME: selectedProfile,
        HARNESSLY_CEF_STARTUP_PROOF: proof,
        HARNESSLY_CEF_BENCH_EXEC_NS: execMonotonicNs,
        HARNESSLY_CEF_BENCH_NETLOG: netLogPath,
        HARNESSLY_CEF_BENCH_CHROMIUM_TRACE: chromiumTracePath,
        HARNESSLY_CEF_BENCH_NAV_MODE: navMode,
        HARNESSLY_CEF_BENCH_PRIME_NAV: prime ? '1' : undefined,
        HARNESSLY_CEF_BENCH_DEFERRED_HUB: initialLoad === 'deferred' ? '1' : undefined,
        HARNESSLY_CEF_BENCH_PROFILE: profiling ? '1' : undefined,
      },
      stdio: ['ignore', 'ignore', 'pipe'],
    });
    try {
      if (!desktop.pid) throw new Error('Could not relaunch the signed app');
      const firstWindow = visibleWindow(desktop.pid, requested).catch((error: unknown) => ({
        error: String(error),
      }));
      const phases: Record<string, number> = {};
      let interactiveMs: number | null = null;
      let overlayRemovedMs: number | null = null;
      let partial = '';
      desktop.stderr.setEncoding('utf8');
      desktop.stderr.on('data', (data: string) => {
        process.stderr.write(data);
        const lines = (partial + data).split('\n');
        partial = lines.pop() ?? '';
        for (const line of lines) {
          const marker = /^desktop-startup (\w+) (\d+\.\d+)$/.exec(line);
          if (!marker) continue;
          phases[marker[1]] ??= Number(marker[2]);
          if (marker[1] === 'hub_interactive') interactiveMs = performance.now() - requested;
          if (marker[1] === 'startup_overlay_removed') overlayRemovedMs = performance.now() - requested;
        }
      });
      const status = await new Promise<number | null>((done, fail) => {
        desktop.once('error', fail);
        desktop.once('close', done);
      });
      const windowMs = await firstWindow;
      expect(status).toBe(0);
      expect(interactiveMs).not.toBeNull();
      if (netLogPath) expect(JSON.parse(readFileSync(netLogPath, 'utf8')).events.length).toBeGreaterThan(0);
      if (nativeTrace) {
        for (const phase of [
          'main_enter',
          'cef_initialize_enter',
          'cef_initialize_return',
          'cef_browser_create_enter',
          'cef_browser_create_return',
          'hub_navigation_requested',
          'hub_document_committed',
        ]) {
          expect(phases[phase], phase).toBeGreaterThanOrEqual(0);
        }
      }
      const report = JSON.parse(readFileSync(proof, 'utf8'));
      if (prime) continue;
      if (chromiumTracePath) {
        const trace = JSON.parse(readFileSync(chromiumTracePath, 'utf8'));
        expect(trace.traceEvents.length).toBeGreaterThan(0);
        const nav = trace.traceEvents.find(
          (e: { name: string; args?: { page_load?: { url?: string } } }) =>
            e.name === 'NavigationStartToNavigationCommitSent' &&
            /^https?:/.test(e.args?.page_load?.url ?? ''),
        );
        const address = new URL(nav.args.page_load.url);
        expect(address.pathname, temperature).toBe('/agents/');
        expect(address.searchParams.get('bench-shell'), temperature).toBe(navMode);
        expect(report.workspaceShellReady, temperature).toBe(true);
      }
      const browserInteractiveMs = report.navigationEpochMs + report.documentReadyMs - requestedEpoch;
      results.push({
        temperature,
        initialLoad,
        locksBeforeStart,
        windowMs,
        interactiveMs,
        browserInteractiveMs,
        overlayRemovedMs,
        visibleInteractiveMs:
          overlayRemovedMs === null ? null : Math.max(browserInteractiveMs, overlayRemovedMs),
        monotonicInteractiveMs: Math.max(phases.hub_interactive, phases.startup_overlay_removed ?? 0),
        phases,
        ...report,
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
      const webGpu = await page.evaluate('window.harnesslyPerformanceFixture.gpu()');
      const idle = await idleCpu(process.pid);
      const cdp = await browser.newBrowserCDPSession();
      const chromeGpu = await cdp.send('SystemInfo.getInfo');
      return { firstWindowMs, frames, keyToNextFrameMs, fileDrop, webGpu, idle, chromeGpu };
    } finally {
      await browser.close();
    }
  } finally {
    process.kill();
  }
}
