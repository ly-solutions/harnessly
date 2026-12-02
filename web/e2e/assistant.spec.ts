import { expect, test, type Page } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime, type Runtime } from './runtime';

test.use({ reducedMotion: 'reduce' });

// The voice assistant's pinned talk (docs/voice-assistant.md): the sidebar row opens /assistant, the talk
// shows the person's and the assistant's words as a chat, what was sent to an agent stays folded into one event line
// until clicked, and the chats under control are listed with the one in focus. Both on a desktop and on a phone.
const seed = async (page: Page, rt: Runtime) => {
  const api = `${rt.url}/api/platform/assistant`;
  const headers = { Origin: rt.url };
  const follow = await page.request.post(`${api}/chats`, {
    headers,
    data: { conv: 'tab-e2e-report', title: 'Sales report' },
  });
  expect(follow.status()).toBe(200);
  const focus = await page.request.put(`${api}/focus`, { headers, data: { conv: 'tab-e2e-report' } });
  expect(focus.status()).toBe(200);
  const lines = await page.request.post(`${api}/lines`, {
    headers,
    data: {
      lines: [
        { role: 'user', text: 'Make me a sales report for November' },
        {
          role: 'event',
          kind: 'created',
          text: 'Started a chat «Sales report»',
          chat: 'tab-e2e-report',
          detail: 'Build the November sales report from the lakehouse: revenue by day, top events, refunds.',
        },
        { role: 'assistant', text: 'Started a chat for the report, I will tell you when it is ready.' },
      ],
    },
  });
  expect(lines.status()).toBe(200);
  // Not the person's page: an agent's request without the page's origin is refused.
  const foreign = await page.request.get(api, { headers: { Origin: 'https://evil.example.com' } });
  expect(foreign.status()).toBeGreaterThanOrEqual(400);
};

for (const device of [
  { name: 'desktop', viewport: { width: 1280, height: 800 } },
  { name: 'phone', viewport: { width: 390, height: 844 } },
]) {
  test(`the assistant's talk is a chat of its own, prompts to agents folded (${device.name})`, async ({
    page,
  }) => {
    await page.setViewportSize(device.viewport);
    const rt = await startRuntime({ env: { RUNTIME_WEB_FEATURES: 'chats' } });
    try {
      await page.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
      await page.goto(rt.url);
      const setup = page.getByTestId('setup-form');
      await setup.locator('input[name=password]').fill('correct horse');
      await setup.locator('input[name=confirm]').fill('correct horse');
      await setup.locator('button[type=submit]').click();
      await expect(setup).toBeHidden();
      await seed(page, rt);

      if (device.name === 'desktop') {
        await page.locator('nav.hx-nav--assistant').getByText('Assistant', { exact: true }).click();
        await expect(page).toHaveURL(/\/assistant\/?$/);
      } else {
        await page.goto(new URL('assistant', page.url()).href);
      }
      const screen = page.locator('.hx-asst');
      await expect(screen.locator('.hx-asst-msg', { hasText: 'sales report for November' })).toBeVisible();
      await expect(screen.locator('.hx-asst-msg', { hasText: 'I will tell you when' })).toBeVisible();

      // The prompt to the agent is one folded line; its text shows only on a click.
      const event = screen.locator('.hx-asst-event[data-kind=created]');
      await expect(event).toBeVisible();
      await expect(screen.getByText('revenue by day')).toHaveCount(0);
      await expect(event.locator('.hx-asst-event__chip')).toContainText('Sales report');

      // The chats under control, with the focus mark.
      const chat = screen.locator('.hx-asst-chat', { hasText: 'Sales report' });
      await expect(chat).toBeVisible();
      await expect(chat).toContainText('in focus');
      await expect(screen.getByPlaceholder('Message the assistant')).toBeVisible();

      // Nothing runs past the screen's edge.
      const box = await screen.boundingBox();
      expect(box && box.x >= 0 && box.x + box.width <= device.viewport.width + 1).toBe(true);
      await page.screenshot({ path: test.info().outputPath(`assistant-${device.name}.png`) });

      await event.locator('.hx-asst-event__main').click();
      await expect(screen.getByText('revenue by day', { exact: false })).toBeVisible();
      await page.screenshot({ path: test.info().outputPath(`assistant-${device.name}-detail.png`) });
    } finally {
      await rt.stop();
    }
  });
}
