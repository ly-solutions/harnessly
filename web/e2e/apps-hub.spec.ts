// «Приложения» in the new look and the runtime without tasks, MRs and help under the «hubFirst» flag
// The apps are installed as a person does with the CLI; the shots go to E2E_SHOTS.
import { execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { expect, type Page, test } from '@playwright/test';

import { type Runtime, startRuntime } from './runtime';

const here = dirname(fileURLToPath(import.meta.url));
const repo = resolve(here, '..', '..');
const PASSWORD = 'correct horse';
const shots = process.env.E2E_SHOTS ?? tmpdir();

/** The server answers deep links with 404, so the page is moved the way its router does it. */
const go = (path: string) =>
  page.evaluate((to) => {
    window.history.pushState({}, '', to);
    window.dispatchEvent(new PopStateEvent('popstate'));
  }, path);

test.describe.configure({ mode: 'serial' });

let rt: Runtime;
let page: Page;

test.beforeAll(async ({ browser }) => {
  const root = mkdtempSync(join(tmpdir(), 'hs-apps-'));
  rt = await startRuntime({ root, env: { RUNTIME_WEB_FEATURES: 'chats,design' } });
  let cli = process.env.HARNESSLY_BIN;
  if (!cli) {
    cli = join(root, 'harnessly');
    execFileSync('go', ['build', '-o', cli, './cmd/harnessly'], { cwd: repo, stdio: 'inherit' });
  }
  for (const app of ['standup', 'cashback']) {
    execFileSync(cli, ['app', 'install', join(repo, 'docs', 'apps', app)], {
      env: { ...process.env, HARNESSLY_DATA_DIR: join(rt.home, '.harnessly') },
      stdio: 'inherit',
    });
  }
  page = await browser.newPage();
});

test.afterAll(async () => {
  await page?.close();
  await rt?.stop();
});

test('1. the apps are cards in a grid; a card opens its app, the app opens its details', async () => {
  await page.goto(`${rt.url}/`);
  const setup = page.getByTestId('setup-form');
  await setup.locator('input[name=password]').fill(PASSWORD);
  await setup.locator('input[name=confirm]').fill(PASSWORD);
  await setup.locator('button[type=submit]').click();
  await expect(page.locator('.hx-app')).toBeVisible();
  const gotIt = page.getByRole('button', { name: 'Got it' });
  await gotIt.click();

  await go('/apps');
  const cards = page.getByRole('region', { name: 'Mine' }).locator('.hx-appk');
  await expect(cards).toHaveCount(2);
  const LARGE = { width: 1440, height: 900 };
  const PHONE = { width: 390, height: 844 };
  const shoot = async (scheme: 'light' | 'dark', size: { width: number; height: number }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await page.setViewportSize(size);
    await expect(page.locator('html')).toHaveAttribute('data-theme', scheme);
    await expect(cards.first()).toBeVisible();
    await page.screenshot({ path: join(shots, `apps-${scheme}-${size.width}.png`) });
    const line = await cards.first().locator('.hx-appk__line').innerText();
    await cards.first().getByRole('button').click();
    await expect(page).toHaveURL(/\/apps\/[^/]+$/);
    // On a phone the app's chat is the screen and the app slides over it.
    if (size === PHONE) await page.locator('.hx-site__open').click();
    // The details open beside the app from its own menu, and the same item closes them.
    const about = async () => {
      await page.locator('.hx-appstage').getByRole('button', { name: 'More', exact: true }).click();
      await page.getByRole('menuitem', { name: 'About the app' }).click();
    };
    const details = page.locator('.hx-insp');
    await about();
    await expect(details).toBeVisible();
    await expect(details).toContainText(line);
    await page.waitForTimeout(700);
    await page.screenshot({ path: join(shots, `apps-details-${scheme}-${size.width}.png`) });
    await about();
    await expect(details).toHaveCount(0);
    if (size === PHONE) await page.getByRole('button', { name: 'To the chat', exact: true }).click();
    await go('/apps');
  };
  await shoot('light', LARGE);
  await shoot('light', PHONE);
  await shoot('dark', LARGE);
  await shoot('dark', PHONE);
  await page.setViewportSize(LARGE);
});

test('2. with «hubFirst» the tasks, merge requests and help go home; without it they open', async () => {
  await page.goto(`${rt.url}/agents/tasks`);
  await expect(page.getByRole('tab', { name: 'Tasks and MRs', selected: true })).toBeVisible();
  await expect(page).toHaveURL(`${rt.url}/agents/tasks`);

  // The flag is a setting of the person, on every device of theirs: a page takes it from there, not from its own storage.
  const setHubFirst = async (on: boolean) => {
    await page.goto(`${rt.url}/agents/settings/more`);
    const flag = page.getByRole('switch', { name: 'Management in the hub', exact: true });
    await expect(flag).toBeChecked({ checked: !on });
    const saved = page.waitForResponse(
      (res) => res.request().method() === 'PATCH' && new URL(res.url()).pathname.endsWith('/me/settings'),
    );
    await flag.click();
    expect((await saved).ok()).toBe(true);
    await expect(flag).toBeChecked({ checked: on });
  };
  await setHubFirst(true);
  for (const path of ['/tasks', '/help', '/manage']) {
    await page.goto(`${rt.url}/agents${path}`);
    await expect(page).toHaveURL(`${rt.url}/agents/`);
    await expect(page.locator('.hx-hello')).toBeVisible();
  }
  await setHubFirst(false);
});
