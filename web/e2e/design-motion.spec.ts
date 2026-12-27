// Exercise the actual board client in two isolated previews. All responses come from this fixture.
import { previews, send, source } from './design-motion-rig';
import { expect, type Frame, type Page, test } from '@playwright/test';

const hold = (page: Page) =>
  send(
    page,
    { type: 'tk:text-mode', on: true },
    {
      type: 'tk:hand',
      selector: '#caption',
      rect: { x: 0, y: 0, width: 1, height: 1 },
    },
  );

const snapshot = (frame: Frame) =>
  frame.evaluate(() => {
    const read = (selector: string) => {
      const a = document.querySelector(selector)!.getAnimations()[0];
      return [Number(a.currentTime), a.playbackRate, a.playState];
    };
    return {
      virtual: performance.now(),
      date: Date.now(),
      frame: document.body.dataset.frame,
      tick: document.body.dataset.tick,
      light: read('#light'),
      boat: read('#boat'),
      still: read('#still'),
      radar: document.querySelector<SVGSVGElement>('#radar')!.getCurrentTime(),
    };
  });

for (const locale of ['', '.ru']) {
  test(`hand editing freezes one clock and resumes its own speed (${locale || 'en'})`, async ({ page }) => {
    const [first, second] = await previews(page, locale);
    const caption = first.locator('#caption');
    await send(page, { type: 'tk:anim-speed', rate: 0.5 });
    await expect.poll(async () => (await snapshot(first)).boat[1]).toBe(0.75);
    await hold(page);
    await expect(caption).toHaveAttribute('contenteditable', 'true');
    const before = await snapshot(first);
    expect(before.light[1]).toBe(0);
    expect(before.boat[1]).toBe(0);
    await first.evaluate(() => {
      const d = document.body.dataset;
      const frame = requestAnimationFrame(() => {
        d.unwanted = 'frame';
      });
      const timer = setTimeout(() => {
        d.unwanted = 'timer';
      }, 30);
      setTimeout(() => {
        d.once = 'yes';
      }, 80);
      document.addEventListener(
        'input',
        () => {
          cancelAnimationFrame(frame);
          clearTimeout(timer);
        },
        { once: true },
      );
    });
    const neighbour = await snapshot(second);
    // Let more than the timeout pass in the other board. The paused one still accepts keyboard input.
    await expect.poll(async () => (await snapshot(second)).virtual - neighbour.virtual).toBeGreaterThan(180);
    await caption.fill('Тихая бухта');
    expect(await snapshot(first)).toEqual(before);
    expect((await snapshot(second)).tick).not.toBe(neighbour.tick);
    await expect(first.locator('body')).not.toHaveAttribute('data-once');
    await caption.press('Escape');
    await expect(caption).toHaveText('Огни залива');
    await expect(first.locator('body')).toHaveAttribute('data-once', 'yes');
    await expect(first.locator('body')).not.toHaveAttribute('data-unwanted');
    const resumed = await snapshot(first);
    expect(resumed.boat[1]).toBe(0.75);
    expect(resumed.light[1]).toBe(0.5);
    expect(resumed.still[2]).toBe('paused');
    expect(resumed.radar).toBeGreaterThan(before.radar);
    expect(resumed.frame).not.toBe(before.frame);
    expect(resumed.tick).not.toBe(before.tick);
    await hold(page);
    await expect(caption).toHaveAttribute('contenteditable', 'true');
    await send(page, { type: 'tk:anim-speed', rate: 0.25 });
    await caption.fill('Восточный маяк');
    expect((await snapshot(first)).light[1]).toBe(0);
    await caption.press('Enter');
    await expect(page.locator('body')).toHaveAttribute('data-saved', 'Восточный маяк');
    await expect(first.locator('body')).toHaveAttribute('data-edits', 'PRPR');
    await expect(first.locator('body')).toHaveAttribute('data-same-node', 'true');
    expect((await snapshot(first)).boat[1]).toBe(0.375);
  });
}

test('leaving a held board releases its timers even if the page is cached', async ({ page }) => {
  const [first] = await previews(page, '');
  await hold(page);
  await expect(first.locator('#caption')).toHaveAttribute('contenteditable', 'true');
  await first.locator('#caption').fill('Черновик');
  await first.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })));
  await expect(first.locator('#caption')).toHaveText('Огни залива');
  await expect(first.locator('body')).toHaveAttribute('data-edits', 'PR');
  expect((await snapshot(first)).light[1]).toBe(1);
});

test('editing a slide keeps its selection bridge alive at phone width', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 740 });
  const [first] = await previews(page, '');
  await send(page, { type: 'tk:deck', on: true, mode: 'edit' });
  const caption = first.locator('#caption');
  await expect(caption).toHaveAttribute('data-tk-deck-text');
  await caption.click();
  await expect(caption).toHaveAttribute('contenteditable', 'true');
  await caption.fill('Малый створ');
  await expect(page.locator('body')).toHaveAttribute('data-selection', 'Малый створ');
  expect((await snapshot(first)).light[1]).toBe(0);
  await caption.press('Escape');
  await expect(caption).toHaveText('Огни залива');
  expect((await snapshot(first)).light[1]).toBe(1);
});

test('stagger, reduced motion and print keep the right reveal state', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  const [first] = await previews(page, '.ru');
  const reef = first.locator('#first'),
    coast = first.locator('#last');
  await send(page, { type: 'tk:deck', on: true, mode: 'show' }, { type: 'tk:deck-step', n: 1 });
  await expect(reef).toHaveCSS('animation-delay', '0.22s');
  await expect(coast).toHaveCSS('visibility', 'hidden');
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await expect(reef).toHaveCSS('animation-name', 'none');
  await expect(coast).toHaveCSS('visibility', 'hidden');
  await send(page, { type: 'tk:deck-step', n: 2 });
  await expect(coast).toHaveCSS('visibility', 'visible');
  await expect(coast).toHaveCSS('transform', 'matrix(1, 0, 0, 1, 12, 0)');
  await send(page, { type: 'tk:deck-step', n: 0 });
  await expect(reef).toHaveCSS('visibility', 'hidden');
  await page.emulateMedia({ media: 'print' });
  await expect(reef).toHaveCSS('visibility', 'visible');
  await expect(coast).toHaveCSS('visibility', 'visible');
});

test('reduced motion keeps the export notice readable and the busy ring slow', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setContent(`<div class="hx-root"><div class="hx-deck">
    <div class="hx-deck-toast" role="status">Экспорт начался</div>
    <span class="hx-deck__spin"></span>
    <div class="hx-deck__slide" data-transition="zoom"><div class="hx-deck__frame" data-top="1" data-on="1"></div></div>
  </div></div>`);
  for (const sheet of ['motion', 'deck']) {
    await page.addStyleTag({ content: source(`../app/next/styles/${sheet}.css`) });
  }
  await expect(page.getByRole('status')).toHaveCSS('animation-name', 'none');
  await expect(page.getByRole('status')).toHaveCSS('opacity', '1');
  await expect(page.locator('.hx-deck__spin')).toHaveCSS('animation-duration', '2.4s');
  await expect(page.locator('.hx-deck__frame')).toHaveCSS('animation-name', 'none');
});
