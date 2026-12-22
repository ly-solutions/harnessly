/// <reference lib="dom" />
import { expect, test } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime } from './runtime';

// The mock hub echoes the JSON document; only the removal record is read by this test.
type SidebarFixture = Record<string, unknown> & { removedProjectMembers?: unknown };

test.use({ serviceWorkers: 'block' });

// A live chat on this runtime and the stale project of another machine from the hub's registry. The
// hub responses are fixtures; the sidebar, chat, and writes from the browser are real.
test('a stale project explains why it cannot take a chat and can be removed from the sidebar', async ({
  page,
}, info) => {
  const rt = await startRuntime({ env: { RUNTIME_WEB_FEATURES: 'chats' } });
  let doc: SidebarFixture = { projects: [], favorites: { groups: [], loose: [] }, merged: [] };
  let rev = 0;
  await page.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
  await page.route(`${rt.url}/api/me/switches`, (route) => route.fulfill({ json: { projects: true } }));
  await page.route(`${rt.url}/api/me/projects`, (route) =>
    route.fulfill({
      json: {
        projects: [{ id: 'old-project', name: 'Old project', machineId: 'old-machine', asleep: true }],
      },
    }),
  );
  await page.route('**/history/conversations', (route) =>
    route.fulfill({
      json: { enabled: true, machines: [{ id: 'local', name: 'Local', state: 'online' }], conversations: [] },
    }),
  );
  await page.route('**/history/sidebar', async (route) => {
    if (route.request().method() === 'PUT') {
      const body = route.request().postDataJSON() as { baseRev: number; doc: SidebarFixture };
      expect(body.baseRev).toBe(rev);
      doc = body.doc;
      rev += 1;
      await route.fulfill({ json: { rev, conflict: false } });
      return;
    }
    await route.fulfill({ json: { enabled: true, rev, doc } });
  });
  try {
    await page.goto(rt.url);
    const setup = page.getByTestId('setup-form');
    await setup.locator('input[name=password]').fill('correct horse');
    await setup.locator('input[name=confirm]').fill('correct horse');
    await setup.locator('button[type=submit]').click();
    const composer = page.locator('.hx-composer__input');
    await composer.fill('keep this chat');
    await composer.press('Enter');
    const reply = page.locator('.hx-feed').getByText('Fake agent reply: keep this chat');
    await expect(reply).toBeVisible();
    const address = page.url();
    const row = page.locator('.hx-sidebar [data-chat]').filter({ hasText: 'keep this chat' }).first();
    await expect(row).toBeVisible();
    // Configure the registry in the browser after the standalone session and chat are established.
    await page.addInitScript((hubUrl) => {
      const configure = () => {
        const meta = document.querySelector<HTMLMetaElement>('meta[name="hl-config"]');
        if (!meta) return false;
        meta.content = JSON.stringify({ ...JSON.parse(meta.content), hubUrl });
        return true;
      };
      if (!configure()) {
        const watch = new MutationObserver(() => {
          if (configure()) watch.disconnect();
        });
        watch.observe(document, { childList: true, subtree: true });
      }
    }, rt.url);
    await page.reload();
    await expect(page.locator('meta[name="hl-config"]')).toHaveAttribute('content', /"hubUrl":"http:/);
    await expect(reply).toBeVisible();
    const project = page.locator('.hx-project').filter({ hasText: 'Old project' });
    await expect(project).toBeVisible({ timeout: 10_000 });
    await row.hover();
    await row.getByRole('button', { name: 'Chat actions' }).click();
    await page.getByRole('menuitem', { name: 'Move to project' }).click();
    const unavailable = page.getByRole('menuitemradio', { name: /Old project.*No linked project/ });
    await expect(unavailable).toBeVisible();
    await expect(unavailable).toBeDisabled();
    await page.screenshot({ path: info.outputPath('unavailable-project.png') });
    await page.keyboard.press('Escape');

    await project.hover();
    await project.getByRole('button', { name: 'Project actions' }).click();
    await page.getByRole('menuitem', { name: 'Delete project…' }).click();
    await expect(page.getByText(/Working folders and repositories will not be deleted/)).toBeVisible();
    await page.getByRole('menuitem', { name: 'Delete project', exact: true }).click();
    await expect(project).toHaveCount(0);
    expect(doc.removedProjectMembers).toEqual([{ machineId: 'old-machine', projectId: 'old-project' }]);
    await expect(page).toHaveURL(address);
    await expect(reply).toBeVisible();
    await page.reload();
    await expect(reply).toBeVisible();
    await expect(row).toBeVisible();
    await expect(project).toHaveCount(0);
  } finally {
    await rt.stop();
  }
});
