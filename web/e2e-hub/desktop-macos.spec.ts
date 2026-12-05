import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  truncateSync,
  writeFileSync,
} from 'node:fs';
import { createServer } from 'node:http';
import { homedir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { expect, test, type Browser, type Page } from '@playwright/test';
import { startStack, type Stack } from './stack';
import { idleCpu, measureChrome, measureStartup, visibleWindow } from './desktop-perf';

const app = process.env.HARNESSLY_TEST_MAC_APP;
test.skip(process.platform !== 'darwin' || !app, 'Requires the signed macOS CI test bundle');
test.use({ actionTimeout: 15_000, navigationTimeout: 35_000 });

async function approveDesktop(browser: Browser, authorize: string, stack: Stack, email: string) {
  let page = await browser.newPage();
  expect(new URL(authorize).origin).toBe(stack.hub);
  try {
    await page.goto(authorize);
  } catch (error) {
    // Retry an idempotent navigation when Chromium's initial loopback socket disconnects.
    if (!(error instanceof Error) || !error.message.includes('net::ERR_SOCKET_NOT_CONNECTED')) throw error;
    await page.close();
    page = await browser.newPage();
    await page.goto(authorize);
  }
  await expect(page).toHaveURL(/\/signin/);
  await page.locator('input[type=email]').fill(email);
  await page.getByRole('button', { name: 'Получить код' }).click();
  await page.locator('.hxa__otp').waitFor();
  await expect
    .poll(() => {
      try {
        return stack.emailCode(email);
      } catch {
        return undefined;
      }
    })
    .toMatch(/^\d+$/);
  const consent = page.waitForResponse(
    (response) => response.url() === authorize && response.request().isNavigationRequest(),
  );
  await page.locator('input').first().fill(stack.emailCode(email));
  expect((await consent).status()).toBe(200);
  await expect(page).toHaveURL(authorize);
  return page;
}

async function returnToDesktop(page: Page, activate: boolean, nativeClick: boolean, pidFile?: string) {
  await page.getByRole('button', { name: /^(Continue|Продолжить)$/ }).click();
  await expect(page).toHaveURL(/\/callback\?/, { timeout: 30_000 });
  const returnLink = page.getByRole('link', { name: 'Вернуться в Harnessly' });
  await expect(returnLink).toHaveAttribute('href', 'harnessly://return-to-sign-in');
  const activateWindow = nativeClick ? process.env.HARNESSLY_TEST_MAC_NATIVE_CLICK : undefined;
  if (activateWindow) {
    clickDesktopWindow(activateWindow, pidFile);
  } else if (activate) {
    // A headless browser cannot present the OS's confirmation for an external protocol.
    const address = await returnLink.getAttribute('href');
    execFileSync('/usr/bin/open', ['-a', resolve(app!), address!], { timeout: 10_000 });
  }
}

function clickDesktopWindow(
  activateWindow: string,
  pidFile?: string,
  menu?: { screenshot: string; point: [number, number]; ready: string },
) {
  if (!pidFile) throw new Error('The installed app did not create its process ID file');
  const appPid = readFileSync(pidFile, 'utf8').trim();
  expect(appPid).toMatch(/^\d+$/);
  const args = menu
    ? [appPid, '--workspace-menu', menu.screenshot, ...menu.point.map(String), menu.ready]
    : [appPid];
  execFileSync(activateWindow, args, { stdio: 'inherit', timeout: menu ? 58_000 : 50_000 });
}

function expectNoComputerGrant(installedApp: string, workspaceId: string) {
  expect(workspaceId).toMatch(/^[a-f0-9-]{36}$/);
  const agent = join(installedApp, 'Contents', 'MacOS', 'Harnessly Agent');
  const input =
    [
      { id: 1, method: 'initialize', params: { protocolVersion: '2025-11-25' } },
      { method: 'notifications/initialized' },
      { id: 2, method: 'tools/list' },
      {
        id: 3,
        method: 'tools/call',
        params: { name: 'computer_snapshot', arguments: { app: 'com.apple.finder', mode: 'ax' } },
      },
    ]
      .map((request) => JSON.stringify({ jsonrpc: '2.0', ...request }))
      .join('\n') + '\n';
  const lines = execFileSync(agent, ['--mcp', workspaceId], { input, encoding: 'utf8', timeout: 15_000 });
  const replies = new Map(
    lines
      .trim()
      .split('\n')
      .map((line) => {
        const message = JSON.parse(line);
        return [message.id, message];
      }),
  );
  expect(replies.get(1)?.result?.serverInfo?.name).toBe('harnessly-agent');
  expect(replies.get(2)?.result?._meta?.['harnessly/permissionPrompts']).toEqual(
    expect.arrayContaining(['files', 'computerUse', 'browser']),
  );
  expect(replies.get(3)?.error?.data?.code).toBe('needs_permission');
}

function stopDetachedDesktop(pidFile: string) {
  const pid = Number(readFileSync(pidFile, 'utf8'));
  if (!Number.isSafeInteger(pid) || pid <= 1) return;
  try {
    process.kill(pid);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
  }
}

function expectLegacyAgent(installedApp: string, stderr: string) {
  expect(readFileSync(stderr, 'utf8')).toContain('started with the ad hoc LaunchAgent');
  const label = 'ru.harnessly.desktop.agent';
  const plist = join(homedir(), 'Library', 'LaunchAgents', `${label}.adhoc.plist`);
  const config = execFileSync('/usr/bin/plutil', ['-convert', 'json', '-o', '-', plist], {
    encoding: 'utf8',
  });
  expect(JSON.parse(config)).toMatchObject({
    Label: label,
    Program: join(realpathSync(installedApp), 'Contents', 'MacOS', 'Harnessly Agent'),
    MachServices: { [label]: true },
  });
  const job = execFileSync('/bin/launchctl', ['print', `gui/${process.getuid?.()}/${label}`], {
    encoding: 'utf8',
  });
  expect(job).toContain(`path = ${plist}`);
  expect(job).toMatch(/^\s*pid = [1-9]\d*\s*$/m);
}

async function checkFilePermission(
  page: Page,
  stack: Stack,
  machine: { machineId: string; dataDir: string },
  device: { id: string },
  conversationId: string,
) {
  const { port, token } = JSON.parse(readFileSync(join(machine.dataDir, 'agent.json'), 'utf8')) as {
    port: number;
    token: string;
  };
  const content = 'Mac CI approved file write';
  const callKey = () => {
    const deadlineUnixMs = Date.now() + 55_000;
    return { deadlineUnixMs, idempotencyKey: `${deadlineUnixMs}:${randomUUID()}` };
  };
  const writeThroughAgent = async (path: string, key = callKey()) => {
    return fetch(`http://127.0.0.1:${port}/devices/call`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Agent-Local-Token': token },
      body: JSON.stringify({
        device: device.id,
        tool: 'files_write',
        params: { path, text: content },
        conversationId,
        ...key,
      }),
      signal: AbortSignal.timeout(40_000),
    });
  };
  const chat = new URL(stack.hub);
  chat.pathname = `${chat.pathname.replace(/\/$/, '')}/agents/`;
  const route = `agent:${machine.machineId}:${conversationId}`;
  chat.searchParams.set('c', route);
  const decide = async (fixture: string, button: RegExp) => {
    const folder = join(realpathSync(stack.root), fixture);
    mkdirSync(folder);
    const path = join(folder, 'approval.txt');
    const key = callKey();
    const reply = await writeThroughAgent(path, key);
    expect(reply.status).toBe(403);
    const refusal = await reply.json();
    expect(refusal).toMatchObject({
      error: 'needs_permission',
      details: {
        permissionRequest: {
          kind: 'files',
          target: folder,
          agent: { machineId: machine.machineId, conversationId },
        },
      },
    });
    const { requestId } = refusal.details.permissionRequest;
    expect(existsSync(path)).toBe(false);
    await page.goto(chat.href);
    await expect.poll(() => new URL(page.url()).searchParams.get('c')).toBe(route);
    const card = page.locator('[data-desktop-permission=files]').filter({ hasText: folder });
    await expect(card).toBeVisible({ timeout: 25_000 });
    const sent = page.waitForResponse(
      (response) =>
        response.request().method() === 'POST' &&
        response.url().endsWith(`/permission-requests/${requestId}`),
    );
    await card.getByRole('button', { name: button }).click();
    expect((await sent).status()).toBe(200);
    await expect(card).toHaveCount(0);
    expect(existsSync(path)).toBe(false);
    return { path, key };
  };

  const denied = await decide('deny-files', /^(Deny|Отказать)$/);
  expect((await writeThroughAgent(denied.path)).status).toBe(403);
  expect(existsSync(denied.path)).toBe(false);
  const allowed = await decide('allow-files', /^(Allow|Разрешить)$/);
  const replay = await writeThroughAgent(allowed.path, allowed.key);
  expect(replay.ok).toBe(false);
  expect(await replay.json()).toMatchObject({ error: 'outcome_unknown' });
  expect(existsSync(allowed.path)).toBe(false);
  expect((await writeThroughAgent(allowed.path)).status).toBe(200);
  expect(readFileSync(allowed.path, 'utf8')).toBe(content);
  expect((await writeThroughAgent(denied.path)).status).toBe(403);
}

function callMac(machine: { dataDir: string }, conversationId: string) {
  const agent = JSON.parse(readFileSync(join(machine.dataDir, 'agent.json'), 'utf8')) as {
    port: number;
    token: string;
  };
  return (tool: string, params: Record<string, unknown> = {}) => {
    const deadlineUnixMs = Date.now() + 55_000;
    return fetch(`http://127.0.0.1:${agent.port}/devices/call`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Agent-Local-Token': agent.token },
      body: JSON.stringify({
        device: '',
        macOnly: true,
        tool,
        params,
        conversationId,
        deadlineUnixMs,
        idempotencyKey: `${deadlineUnixMs}:${randomUUID()}`,
      }),
      signal: AbortSignal.timeout(60_000),
    });
  };
}

async function checkComputerPermission(
  page: Page,
  machine: { machineId: string; dataDir: string },
  conversationId: string,
) {
  const call = callMac(machine, conversationId);
  // Listing running apps executes the native tool without needing an interactive system-wide TCC grant in CI.
  const first = await call('computer_list_apps');
  expect(first.status).toBe(403);
  const refusal = await first.json();
  expect(refusal).toMatchObject({
    error: 'needs_permission',
    details: {
      permissionRequest: {
        kind: 'computerUse',
        requestId: expect.any(String),
        agent: { machineId: machine.machineId, conversationId },
      },
    },
  });
  const { requestId } = refusal.details.permissionRequest;
  const card = page.locator('[data-desktop-permission=computerUse]');
  await expect(card).toBeVisible({ timeout: 25_000 });
  const saved = page.waitForResponse(
    (response) =>
      response.request().method() === 'POST' && response.url().endsWith(`/permission-requests/${requestId}`),
  );
  await card.getByRole('button', { name: /^(Allow|Разрешить)$/ }).click();
  expect((await saved).status()).toBe(200);
  await expect(card).toHaveCount(0);

  const approved = await call('computer_list_apps');
  expect(approved.status).toBe(200);
  const answer = await approved.json();
  expect(answer).toMatchObject({
    tool: 'computer_list_apps',
    result: { content: [{ type: 'text', text: expect.any(String) }] },
  });
  expect(JSON.parse(answer.result.content[0].text)).toEqual(expect.any(Array));
}

async function checkDesktopOptIn(
  page: Page,
  stack: Stack,
  machine: { machineId: string; dataDir: string },
  ownerEmail: string,
  conversationId: string,
  url: string,
) {
  const chat = new URL(stack.hub);
  chat.pathname = `${chat.pathname.replace(/\/$/, '')}/agents/`;
  chat.searchParams.set('c', `agent:${machine.machineId}:${conversationId}`);
  await page.goto(chat.href);

  const off = await page.request.put(`${stack.hub}/api/admin/switches`, {
    headers: { origin: stack.hub },
    data: { feature: 'hub-devices', person: ownerEmail, enabled: false },
  });
  expect(off.status()).toBe(204);
  expect((await page.request.get(`${stack.hub}/api/me/devices`)).status()).toBe(404);

  // The Linux runtime test covers mac_browser_open's alias. Start at the machine
  // Agent boundary here so the macOS runner can exercise the same signed path.
  const call = callMac(machine, conversationId);
  const openBrowser = () => call('chrome_open', { url });
  const pending = openBrowser();
  void pending.catch(() => {}); // The card assertion may fail before the live call finishes.
  const optIn = page.locator('[data-desktop-request=enableDevices]');
  await Promise.all([
    expect(optIn).toBeVisible({ timeout: 25_000 }),
    expect
      .poll(() => readFileSync(stack.logs.hub, 'utf8').includes('desktop requests feed opened'), {
        timeout: 25_000,
      })
      .toBe(true),
  ]);
  await optIn.getByRole('button', { name: /^(Enable|Включить)$/ }).click();
  await expect(optIn).toHaveCount(0);

  const first = await pending;
  expect(first.status).toBe(403);
  const refusal = await first.json();
  expect(refusal).toMatchObject({
    error: 'needs_permission',
    details: {
      permissionRequest: { kind: 'browser', agent: { machineId: machine.machineId, conversationId } },
    },
  });
  const requested = page.locator('[data-desktop-permission=browser]');
  await expect(requested).toBeVisible({ timeout: 25_000 });
  await requested.getByRole('button', { name: /^(Allow|Разрешить)$/ }).click();
  await expect(requested).toHaveCount(0);
  const opened = await openBrowser();
  expect(await opened.json()).toMatchObject({
    tool: 'chrome_open',
    result: { content: [{ type: 'text', text: expect.stringContaining(url) }] },
  });
  expect(opened.status).toBe(200);
}

test('installed app signs in, opens a chat and switches between isolated hubs', async ({
  browser,
}, testInfo) => {
  test.setTimeout(800_000);
  let stack: Stack | undefined;
  let secondHub: Stack | undefined;
  let desktop: ChildProcess | undefined;
  let voice: ChildProcess | undefined;
  let desktopPIDFile: string | undefined;
  let nativeOptInNavigation = false;
  const site = createServer((request, reply) => {
    if (request.url === '/desktop-opt-in') nativeOptInNavigation = true;
    reply.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    reply.end('<!doctype html><title>Desktop journey site</title><p>Native CEF is showing this page.</p>');
  });
  const ownerEmail = 'owner@example.com';
  const secondEmail = 'other@example.com';
  const tlsDir = process.env.HARNESSLY_TEST_MAC_TLS;
  const externalPage = process.env.HARNESSLY_TEST_EXTERNAL_PAGE || 'https://example.com/';
  const proxy = process.env.HARNESSLY_TEST_TLS_PROXY;
  const isPerformance = process.env.HARNESSLY_TEST_MAC_PERF === '1';
  const clipboard = !isPerformance && process.env.HARNESSLY_TEST_MAC_CLIPBOARD === '1';
  const clipboardOnly = clipboard && process.env.HARNESSLY_TEST_MAC_CLIPBOARD_ONLY === '1';
  const microphone =
    !isPerformance && process.env.HARNESSLY_TEST_MAC_VOICE === '1'
      ? join(resolve(app!), 'Contents', 'Resources', 'SmokeMicrophone.wav')
      : undefined;
  let voiceAddress = '';
  const exerciseLegacy = process.env.HARNESSLY_TEST_MAC_LEGACY_AGENT === '1';

  if (!isPerformance && !clipboardOnly) {
    try {
      const response = await fetch(externalPage, { method: 'HEAD', signal: AbortSignal.timeout(8_000) });
      console.log(`Runner HTTP ${response.status} for ${new URL(response.url).origin}`);
    } catch (error) {
      console.log(`Runner could not reach ${new URL(externalPage).origin}: ${String(error)}`);
    }
  }

  try {
    const tls =
      tlsDir && proxy ? { proxy, cert: join(tlsDir, 'hub.pem'), key: join(tlsDir, 'hub.key') } : undefined;
    stack = await startStack(
      'dev',
      {
        HUB_ORGS: 'on',
        HUB_FEATURES_FORCE: 'runtime.fleet',
        HUB_SWITCHES: JSON.stringify([{ feature: 'hub-devices', person: ownerEmail, enabled: true }]),
      },
      '127.0.0.1',
      tls,
    );
    if (!isPerformance && !clipboardOnly) {
      secondHub = await startStack(
        'installer',
        {
          HUB_ADMIN_EMAILS: secondEmail,
          HUB_ORGS: 'on',
          HUB_RP_NAME: 'Second CI workspace',
          HUB_SWITCHES: JSON.stringify([{ feature: 'hub-devices', person: secondEmail, enabled: true }]),
        },
        '127.0.0.1',
        tls,
      );
    }
    await new Promise<void>((ready, fail) => site.listen(0, '127.0.0.1', ready).once('error', fail));
    const address = site.address();
    if (!address || typeof address === 'string') throw new Error('CEF test site did not bind a TCP port');
    const proof = join(stack.root, 'desktop-proof');
    if (microphone) {
      const addressFile = join(stack.root, 'voice-fixture-address');
      voice = spawn(join(process.env.E2E_BIN_DIR!, 'desktop-voice-fixture'), [addressFile], {
        stdio: 'inherit',
      });
      await expect.poll(() => existsSync(addressFile)).toBe(true);
      voiceAddress = readFileSync(addressFile, 'utf8');
    }

    if (isPerformance) {
      const dragFile = join(stack.root, 'perf-50mib.bin');
      writeFileSync(dragFile, '');
      truncateSync(dragFile, 50 * 1024 * 1024);
    }
    const finish = join(stack.root, 'desktop-finish');
    const binary = join(resolve(app!), 'Contents', 'MacOS', 'harnessly-cef');
    const profile = join(stack.root, 'mac-profile');
    const launched = performance.now();
    const workspaceClick = secondHub ? process.env.HARNESSLY_TEST_MAC_NATIVE_CLICK : undefined;
    const environment = {
      HARNESSLY_CEF_HOME: profile,
      HARNESSLY_CEF_ONBOARDING_SMOKE: proof,
      ...(!isPerformance && !clipboardOnly ? { HARNESSLY_CEF_JOURNEY_FINISH: finish } : {}),
      HARNESSLY_CEF_JOURNEY_HUB: stack.hub,
      HARNESSLY_CEF_TEST_EXTERNAL_PAGE: externalPage,
      ...(microphone
        ? {
            HARNESSLY_CEF_FAKE_MICROPHONE: microphone,
            HARNESSLY_CEF_JOURNEY_VOICE: '1',
          }
        : {}),
      ...(secondHub && { HARNESSLY_CEF_JOURNEY_SECOND_HUB: secondHub.hub }),
      ...(workspaceClick && { HARNESSLY_CEF_JOURNEY_WORKSPACE_CLICK: '1' }),
      HARNESSLY_CEF_JOURNEY_BROWSER: `http://127.0.0.1:${address.port}/`,
      ...(exerciseLegacy ? { HARNESSLY_CEF_TEST_LEGACY_AGENT: '1' } : {}),
    };
    const logs = process.env.E2E_LOGS_DIR ?? stack.root;
    mkdirSync(logs, { recursive: true });
    const stdout = join(logs, 'desktop-app.stdout');
    const stderr = join(logs, 'desktop-app.stderr');
    let processErrors = '';
    if (isPerformance) {
      // The window probe needs the App PID, so this measurement owns the process directly.
      desktop = spawn(binary, ['--hub', stack.hub], {
        env: { ...process.env, ...environment },
        stdio: ['ignore', 'inherit', 'pipe'],
      });
      desktop.stderr?.setEncoding('utf8');
      desktop.stderr?.on('data', (text: string) => {
        process.stderr.write(text);
        processErrors = (processErrors + text).slice(-4096);
      });
    } else {
      desktopPIDFile = `${proof}.pid`;
      writeFileSync(stdout, '');
      writeFileSync(stderr, '');
      const args = ['-n', '-W', '-a', resolve(app!), '--stdout', stdout, '--stderr', stderr];
      const installed = {
        ...environment,
        ...(clipboard ? { HARNESSLY_CEF_JOURNEY_CLIPBOARD: '1' } : {}),
        ...(clipboardOnly ? { HARNESSLY_CEF_JOURNEY_CLIPBOARD_ONLY: '1' } : {}),
      };
      for (const [key, value] of Object.entries(installed)) {
        args.push('--env', `${key}=${value}`);
      }
      desktop = spawn('/usr/bin/open', [...args, '--args', '--hub', stack.hub], { stdio: 'inherit' });
    }
    const desktopErrors = () =>
      isPerformance || !existsSync(stderr) ? processErrors : readFileSync(stderr, 'utf8').slice(-16_384);
    const firstWindow =
      isPerformance && desktop.pid
        ? visibleWindow(desktop.pid, launched).catch((error: unknown) => ({ error: String(error) }))
        : null;
    let launchError: Error | undefined;
    let earlyExit: number | null | undefined;
    const exit = new Promise<number | null>((done) => {
      desktop!
        .once('error', (error) => {
          launchError = error;
          done(null);
        })
        .once('exit', (code) => {
          earlyExit = code;
          done(code);
        });
    });

    // Start from an unauthenticated system browser and follow the real return to consent.
    // The test bundle exposes the authorize URL, never the PKCE verifier.
    const authorization = `${proof}.authorize`;
    const waiting = () => {
      if (launchError) throw launchError;
      if (earlyExit !== undefined)
        throw new Error(
          `The desktop exited before switching spaces (status ${earlyExit}):\n${desktopErrors()}`,
        );
    };
    const authorizeFor = async (hub: string) => {
      let found = '';
      await expect
        .poll(
          () => {
            waiting();
            try {
              found = readFileSync(authorization, 'utf8');
              return new URL(found).origin;
            } catch {
              return null;
            }
          },
          { timeout: 90_000 },
        )
        .toBe(hub);
      return found;
    };
    const page = await approveDesktop(browser, await authorizeFor(stack.hub), stack, ownerEmail);
    await page.addLocatorHandler(page.getByRole('button', { name: /^(Got it|Понятно)$/ }), (button) =>
      button.click(),
    );

    const headers = { origin: stack.hub };
    const org = await page.request.post(`${stack.hub}/api/orgs`, {
      headers,
      data: { name: 'Desktop Test Organization', tenantName: 'Desktop CI' },
    });
    expect(org.status()).toBe(201);
    const spaceId = (await org.json()).tenants[0].id;
    const registration = await page.request.post(`${stack.hub}/api/spaces/${spaceId}/machines/codes`, {
      headers,
      data: { profile: 'full', confirmFull: true },
    });
    expect(registration.ok()).toBeTruthy();
    const cliBash = process.env.HARNESSLY_TEST_BASH;
    const machine = await stack.registerMachine({
      code: (await registration.json()).code,
      name: 'Desktop CI',
      waitForEnvironmentRunner: true,
      runtimeEnv: microphone
        ? {
            RUNTIME_VOICE_CALL_URL: `http://${voiceAddress}`,
            RUNTIME_VOICE_LIVE_URL: `ws://${voiceAddress}/live`,
            RUNTIME_VOICE_SUBSCRIPTION: 'on',
            CODEX_HOME: join(stack.root, 'voice-fixture-auth'),
            // The fixture token is synthetic and the test runtime only needs loopback.
            HTTPS_PROXY: 'http://127.0.0.1:1',
            NO_PROXY: '127.0.0.1,localhost',
          }
        : undefined,

      seed(dataDir) {
        const home = dirname(dataDir);
        const cli = join(home, 'bin', 'claude');
        if (cliBash) {
          // On macOS tmux reads the foreground executable's name from the kernel.
          // Run the fixture with a Bash executable actually named claude.
          const namedShell = join(home, 'bin', '.desktop-fixture', 'claude');
          mkdirSync(dirname(namedShell));
          copyFileSync(cliBash, namedShell);
          chmodSync(namedShell, 0o755);
          renameSync(cli, join(home, 'bin', 'claude-fixture'));
          writeFileSync(
            cli,
            '#!/bin/sh\nfixture_dir=${0%/*}\nexport FAKE_AGENT_NAMED=1\nexec "$fixture_dir/.desktop-fixture/claude" "$fixture_dir/claude-fixture" "$@"\n',
            { mode: 0o755 },
          );
        }
        if (microphone) {
          const codex = join(stack!.root, 'voice-fixture-auth');
          mkdirSync(codex, { recursive: true, mode: 0o700 });
          writeFileSync(
            join(codex, 'auth.json'),
            JSON.stringify({
              tokens: { access_token: ['desktop', 'fixture'].join('-'), account_id: 'test' },
            }),
            { mode: 0o600 },
          );
          mkdirSync(join(dataDir, 'voice-live'), { recursive: true });
          writeFileSync(
            join(dataDir, 'voice-live', 'settings.json'),
            JSON.stringify({
              subscription: true,
              noBarge: true,
            }),
          );
        }
        if (isPerformance) {
          writeFileSync(
            join(home, '.fake-reply.md'),
            'Fake agent reply: Desktop journey chat\n\n' +
              Array.from(
                { length: 250 },
                (_, index) => `**Benchmark item ${index + 1}** with an inline \`value\` and ordinary text.`,
              ).join('\n\n'),
          );
        } else {
          const harnessly = join(process.env.E2E_BIN_DIR!, 'harnessly');
          writeFileSync(join(home, '.desktop-e2e-open'), `${externalPage}\n${harnessly}\n`);
        }
      },
    });
    await expect
      .poll(
        async () => {
          const response = await page.request.get(`${stack?.hub}/api/machines/${machine.machineId}`);
          return response.ok() ? (await response.json()).machine.status : response.status();
        },
        { timeout: 90_000 },
      )
      .toBe('online');
    const fleetMachines = `${stack.hub}/agents/api/v2/machines`;
    await expect
      .poll(
        async () => {
          const response = await page.request.get(fleetMachines);
          if (!response.ok()) return response.status();
          const machines = (await response.json()) as { id: string }[];
          return Array.isArray(machines) && machines.some((entry) => entry.id === machine.machineId);
        },
        { timeout: 90_000 },
      )
      .toBe(true);
    const runtimeHello = new URL('/agents/api/v2/hello', stack.hub);
    runtimeHello.searchParams.set('machine', machine.machineId);
    await expect
      .poll(async () => (await page.request.get(runtimeHello.toString())).status(), { timeout: 90_000 })
      .toBe(200);

    if (microphone) {
      await expect
        .poll(async () => {
          const response = await page.request.get(
            `${stack?.hub}/agents/api/platform/voice/live?machine=${machine.machineId}`,
          );
          if (!response.ok()) return { status: response.status() };
          const { ready, route } = await response.json();
          return { ready, route };
        })
        .toEqual({ ready: true, route: 'subscription' });
    }
    await returnToDesktop(page, !isPerformance, clipboard, desktopPIDFile);

    if (exerciseLegacy) {
      expect(tls).toBeTruthy();
      await expect
        .poll(
          async () => {
            const response = await page.request.get(`${stack?.hub}/api/me/devices`);
            if (!response.ok()) return false;
            const { devices } = (await response.json()) as { devices: { os: string; online: boolean }[] };
            return devices.some((device) => device.os === 'macos' && device.online);
          },
          { timeout: 60_000 },
        )
        .toBe(true);
      expectLegacyAgent(resolve(app!), stderr);
      await testInfo.attach('confirmed ad hoc LaunchAgent', {
        body: JSON.stringify({ launchd: 'user LaunchAgent', macDeviceOnline: true }),
        contentType: 'application/json',
      });
    }

    if (isPerformance) {
      expect(desktop.pid).toBeTruthy();
      await expect.poll(() => existsSync(`${proof}.gpu-ready`), { timeout: 150_000 }).toBe(true);
      const idle = await idleCpu(desktop.pid!);
      writeFileSync(`${proof}.gpu-done`, '');
      expect(await exit).toBe(0);
      expect(existsSync(proof), desktopErrors()).toBe(true);
      const cef = JSON.parse(readFileSync(proof, 'utf8'));
      cef.idle = idle;
      cef.firstWindowMs = await firstWindow;
      const startupError: string[] = [];
      cef.startup = await measureStartup(binary, stack.root, profile).catch((error: unknown) => {
        startupError.push(String(error));
        return null;
      });
      const chrome = await measureChrome(stack.root, cef.address, page.context());
      const evidence = JSON.stringify({ cef, chrome }, null, 2);
      console.log(evidence);
      await testInfo.attach('desktop performance', { body: evidence, contentType: 'application/json' });
      expect(startupError).toEqual([]);
      return;
    }
    if (secondHub) {
      const workspaceMarker = (suffix: string, timeout: number) =>
        expect
          .poll(
            () => {
              waiting();
              return existsSync(`${proof}.${suffix}`);
            },
            { message: `Desktop did not write the ${suffix} marker`, timeout },
          )
          .toBe(true);
      if (workspaceClick) {
        await workspaceMarker('second-focus', 160_000);
        clickDesktopWindow(workspaceClick, desktopPIDFile);
        await workspaceMarker('second-menu', 35_000);
        const screenshot = join(logs, 'workspace-switcher-menu.png');
        const point = JSON.parse(readFileSync(`${proof}.second-menu`, 'utf8')) as [number, number];
        clickDesktopWindow(workspaceClick, desktopPIDFile, {
          screenshot,
          point,
          ready: `${proof}.second-open`,
        });
        writeFileSync(`${proof}.second-selected`, 'ready');
        await testInfo.attach('workspace switcher menu', { path: screenshot, contentType: 'image/png' });
      }
      await workspaceMarker('second-ready', 45_000);
      const link = `harnessly://add?${new URLSearchParams({ hub: secondHub.hub })}`;
      execFileSync('/usr/bin/open', ['-a', resolve(app!), link], { timeout: 12_000 });
      const otherPage = await approveDesktop(
        browser,
        await authorizeFor(secondHub.hub),
        secondHub,
        secondEmail,
      );
      await returnToDesktop(otherPage, true, Boolean(workspaceClick), desktopPIDFile);
    }

    await expect
      .poll(
        () => {
          if (earlyExit !== undefined && !existsSync(proof)) {
            throw new Error(`Desktop exited before its proof (status ${earlyExit}):\n${desktopErrors()}`);
          }
          return existsSync(proof);
        },
        { timeout: 160_000 },
      )
      .toBe(true);
    const result = JSON.parse(readFileSync(proof, 'utf8'));
    if (clipboardOnly) {
      expect(await exit).toBe(0);
      expect(result).toEqual({ clipboard: true, chat: true });
      return;
    }
    if (tls) {
      let onlineDevice: { id: string; os: string; online: boolean; tools?: string[] } | undefined;
      await expect
        .poll(
          async () => {
            const response = await page.request.get(`${stack?.hub}/api/me/devices`);
            if (!response.ok()) return { status: response.status() };
            const { devices } = (await response.json()) as {
              devices: NonNullable<typeof onlineDevice>[];
            };
            onlineDevice = devices.find(
              (device) => device.os === 'macos' && device.online && device.tools?.includes('files_write'),
            );
            return onlineDevice ?? null;
          },
          { timeout: 45_000 },
        )
        .toMatchObject({ os: 'macos', online: true });
      expectNoComputerGrant(resolve(app!), result.workspaceId);
      if (exerciseLegacy) result.adHocFallback = true;
      if (!onlineDevice) throw new Error('The paired Mac did not advertise file permission requests');
      await checkFilePermission(page, stack, machine, onlineDevice, result.conversationId);
      await checkComputerPermission(page, machine, result.conversationId);
      result.agentPaired = true;
      result.computerUseAskOnUse = true;
      result.filePermissionAskOnUse = true;
      await checkDesktopOptIn(
        page,
        stack,
        machine,
        ownerEmail,
        result.conversationId,
        `http://127.0.0.1:${address.port}/desktop-opt-in`,
      );
      await expect.poll(() => nativeOptInNavigation, { timeout: 15_000 }).toBe(true);
      result.desktopOptInOpensNativeBrowser = true;
    }
    writeFileSync(finish, '');
    expect(await exit).toBe(0);
    expect(result).toMatchObject({
      onboarding: true,
      chat: true,
      browser: true,
      browserSurvivesAttachment: true,
      voice: Boolean(microphone),
      clipboard,
      workspaceSwitch: true,
      externalPage: new URL(externalPage).origin,
    });
    expect(['accepted', 'suppressed']).toContain(result.notificationRequest);
    await testInfo.attach('desktop journey result', {
      body: JSON.stringify(result),
      contentType: 'application/json',
    });
  } finally {
    try {
      if (desktop?.exitCode === null && desktopPIDFile && existsSync(desktopPIDFile)) {
        stopDetachedDesktop(desktopPIDFile);
      }
    } finally {
      desktop?.kill();
      voice?.kill();
      site.close();
      await Promise.all([stack?.stop(), secondHub?.stop()]);
    }
  }
});
