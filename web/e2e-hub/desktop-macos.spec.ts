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
import { dirname, join, resolve } from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { startStack, type Stack } from './stack';
import { idleCpu, measureChrome, measureStartup, visibleWindow } from './desktop-perf';

const app = process.env.HARNESSLY_TEST_MAC_APP;
test.skip(process.platform !== 'darwin' || !app, 'Requires the signed macOS CI test bundle');
test.use({ actionTimeout: 15_000, navigationTimeout: 35_000 });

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

test('installed app signs in, opens a chat and shows the isolated browser', async ({ browser }, testInfo) => {
  test.setTimeout(800_000);
  let stack: Stack | undefined;
  let desktop: ChildProcess | undefined;
  let voice: ChildProcess | undefined;
  let desktopPIDFile: string | undefined;
  const site = createServer((_request, reply) => {
    reply.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    reply.end('<!doctype html><title>Desktop journey site</title><p>Native CEF is showing this page.</p>');
  });
  const ownerEmail = 'owner@example.com';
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
    let page = await browser.newPage();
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
    const binary = join(resolve(app!), 'Contents', 'MacOS', 'harnessly-cef');
    const profile = join(stack.root, 'mac-profile');
    const launched = performance.now();
    const environment = {
      HARNESSLY_CEF_HOME: profile,
      HARNESSLY_CEF_ONBOARDING_SMOKE: proof,
      HARNESSLY_CEF_JOURNEY_HUB: stack.hub,
      HARNESSLY_CEF_TEST_EXTERNAL_PAGE: externalPage,
      ...(microphone
        ? {
            HARNESSLY_CEF_FAKE_MICROPHONE: microphone,
            HARNESSLY_CEF_JOURNEY_VOICE: '1',
          }
        : {}),
      HARNESSLY_CEF_JOURNEY_BROWSER: `http://127.0.0.1:${address.port}/`,
    };
    let desktopErrors: () => string;
    if (!isPerformance) {
      desktopPIDFile = `${proof}.pid`;
      const logs = process.env.E2E_LOGS_DIR ?? stack.root;
      mkdirSync(logs, { recursive: true });
      const stdout = join(logs, 'desktop-app.stdout');
      const stderr = join(logs, 'desktop-app.stderr');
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
      desktopErrors = () => readFileSync(stderr, 'utf8').slice(-16_384);
    } else {
      desktop = spawn(binary, ['--hub', stack.hub], {
        env: { ...process.env, ...environment },
        stdio: ['ignore', 'inherit', 'pipe'],
      });
      let stderr = '';
      desktop.stderr?.setEncoding('utf8');
      desktop.stderr?.on('data', (text: string) => {
        process.stderr.write(text);
        stderr = (stderr + text).slice(-4096);
      });
      desktopErrors = () => stderr;
    }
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
    await expect
      .poll(
        () => {
          if (launchError) throw launchError;
          if (earlyExit !== undefined)
            throw new Error(`The desktop exited before consent (status ${earlyExit})`);
          return existsSync(authorization);
        },
        { timeout: 90_000 },
      )
      .toBe(true);
    const authorize = readFileSync(authorization, 'utf8');
    expect(new URL(authorize).origin).toBe(stack.hub);
    try {
      await page.goto(authorize);
    } catch (error) {
      // Retry an idempotent navigation when Chromium's initial loopback socket disconnects.
      if (!(error instanceof Error) || !error.message.includes('net::ERR_SOCKET_NOT_CONNECTED')) throw error;
      // Chromium may still commit its error page after goto rejects.
      await page.close();
      page = await browser.newPage();
      await page.goto(authorize);
    }
    await expect(page).toHaveURL(/\/signin/);
    await page.locator('input[type=email]').fill(ownerEmail);
    await page.getByRole('button', { name: 'Получить код' }).click();
    await page.locator('.hxa__otp').waitFor();
    await expect
      .poll(() => {
        try {
          return stack?.emailCode(ownerEmail);
        } catch {
          return undefined;
        }
      })
      .toMatch(/^\d+$/);
    const consent = page.waitForResponse(
      (res) => res.url() === authorize && res.request().isNavigationRequest(),
    );
    await page.locator('input').first().fill(stack.emailCode(ownerEmail));
    expect((await consent).status()).toBe(200);
    await expect(page).toHaveURL(authorize);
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
      waitForEnvironmentRunner: !isPerformance,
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
    await page.getByRole('button', { name: /^(Continue|Продолжить)$/ }).click();
    await expect(page).toHaveURL(/\/callback\?/, { timeout: 30_000 });
    const returnLink = page.getByRole('link', { name: 'Вернуться в Harnessly' });
    await expect(returnLink).toHaveAttribute('href', 'harnessly://return-to-sign-in');
    if (!isPerformance) {
      // A headless browser cannot present the OS's confirmation for an external protocol.
      const address = await returnLink.getAttribute('href');
      execFileSync('/usr/bin/open', ['-a', resolve(app!), address!], { timeout: 10_000 });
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

    expect(await exit).toBe(0);
    expect(existsSync(proof), `desktop finished without its success proof:\n${desktopErrors()}`).toBe(true);
    const result = JSON.parse(readFileSync(proof, 'utf8'));
    if (clipboardOnly) {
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
      if (!onlineDevice) throw new Error('The paired Mac did not advertise file permission requests');
      await checkFilePermission(page, stack, machine, onlineDevice, result.conversationId);
      result.agentPaired = true;
      result.computerUseWithoutGrant = 'needs_permission';
      result.filePermissionAskOnUse = true;
    }
    await testInfo.attach('desktop journey result', {
      body: JSON.stringify(result),
      contentType: 'application/json',
    });
    expect(result, result.externalBrowserError ?? 'installed desktop journey').toMatchObject({
      onboarding: true,
      chat: true,
      browser: true,
      browserSurvivesAttachment: true,
      voice: Boolean(microphone),
      clipboard,
      externalPage: new URL(externalPage).origin,
    });
    expect(['accepted', 'suppressed']).toContain(result.notificationRequest);
  } finally {
    try {
      if (desktop?.exitCode === null && desktopPIDFile && existsSync(desktopPIDFile)) {
        stopDetachedDesktop(desktopPIDFile);
      }
    } finally {
      desktop?.kill();
      voice?.kill();
      site.close();
      await stack?.stop();
    }
  }
});
