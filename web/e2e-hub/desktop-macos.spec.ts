import { spawn, type ChildProcess } from 'node:child_process';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { dirname, join, resolve } from 'node:path';
import { expect, test } from '@playwright/test';
import { startStack, type Stack } from './stack';

const app = process.env.HARNESSLY_TEST_MAC_APP;
test.skip(process.platform !== 'darwin' || !app, 'Requires the signed macOS CI test bundle');

test('installed app signs in, opens a chat and shows the isolated browser', async ({ browser }, testInfo) => {
  test.setTimeout(800_000);
  let stack: Stack | undefined;
  let desktop: ChildProcess | undefined;
  const site = createServer((_request, reply) => {
    reply.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    reply.end('<!doctype html><title>Desktop journey site</title><p>Native CEF is showing this page.</p>');
  });
  const ownerEmail = 'owner@example.com';

  try {
    stack = await startStack('dev', { HUB_ORGS: 'on', HUB_FEATURES_FORCE: 'runtime.fleet' }, '127.0.0.1');
    const page = await browser.newPage();
    await page.goto(`${stack.hub}/signin`);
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
    await page.locator('input').first().fill(stack.emailCode(ownerEmail));
    await expect(page).not.toHaveURL(/\/signin/);

    await page.goto(`${stack.hub}/org/new`);
    await page.locator('.hx-set__input').first().fill('Desktop Test Organization');
    await page.locator('.hx-set__input').nth(1).fill('Desktop CI');
    await page.getByRole('button', { name: 'Создать организацию' }).click();
    await expect(page).toHaveURL(/\/o\//);
    const slug = new URL(page.url()).pathname.split('/')[2];
    const org = await page.request.get(`${stack.hub}/api/orgs/${slug}`);
    expect(org.ok()).toBeTruthy();
    const spaceId = (await org.json()).tenants[0].id;
    const registration = await page.request.post(`${stack.hub}/api/spaces/${spaceId}/machines/codes`, {
      data: { profile: 'full', confirmFull: true },
    });
    expect(registration.ok()).toBeTruthy();
    const cliBash = process.env.HARNESSLY_TEST_BASH;
    const machine = await stack.registerMachine({
      code: (await registration.json()).code,
      name: 'Desktop CI',
      seed: cliBash
        ? (dataDir) => {
            const cli = join(dirname(dataDir), 'bin', 'claude');
            writeFileSync(cli, readFileSync(cli, 'utf8').replaceAll('/bin/bash', cliBash));
          }
        : undefined,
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

    await new Promise<void>((ready, fail) => site.listen(0, '127.0.0.1', ready).once('error', fail));
    const address = site.address();
    if (!address || typeof address === 'string') throw new Error('CEF test site did not bind a TCP port');
    const proof = join(stack.root, 'desktop-proof');
    const binary = join(resolve(app!), 'Contents', 'MacOS', 'harnessly-cef');
    desktop = spawn(binary, ['--hub', stack.hub], {
      env: {
        ...process.env,
        HARNESSLY_CEF_HOME: join(stack.root, 'mac-profile'),
        HARNESSLY_CEF_ONBOARDING_SMOKE: proof,
        HARNESSLY_CEF_JOURNEY_HUB: stack.hub,
        HARNESSLY_CEF_JOURNEY_BROWSER: `http://127.0.0.1:${address.port}/`,
      },
      stdio: 'inherit',
    });
    let launchError: Error | undefined;
    const exit = new Promise<number | null>((done) => {
      desktop!
        .once('error', (error) => {
          launchError = error;
          done(null);
        })
        .once('exit', done);
    });

    // Approve the actual loopback challenge with the account signed in above.
    // The test bundle exposes the authorize URL, never the PKCE verifier.
    const authorization = `${proof}.authorize`;
    await expect
      .poll(
        () => {
          if (launchError) throw launchError;
          return existsSync(authorization);
        },
        { timeout: 90_000 },
      )
      .toBe(true);
    const authorize = readFileSync(authorization, 'utf8');
    expect(new URL(authorize).origin).toBe(stack.hub);
    await page.goto(authorize);
    await page.getByRole('button', { name: 'Continue', exact: true }).click();
    await expect(page).toHaveURL(/\/callback\?/, { timeout: 30_000 });

    expect(await exit).toBe(0);
    const result = JSON.parse(readFileSync(proof, 'utf8'));
    expect(result).toMatchObject({ onboarding: true, chat: true, browser: true });
    expect(['accepted', 'suppressed']).toContain(result.notificationRequest);
    await testInfo.attach('desktop journey result', {
      body: JSON.stringify(result),
      contentType: 'application/json',
    });
  } finally {
    desktop?.kill();
    site.close();
    await stack?.stop();
  }
});
