// The field on a phone (the gallery ?dev=phonefield): the bottom row in every crowd it can meet, at every width, in both
// languages and with the system's large text; and the hint of the next message, which a space takes, as a screen
// keyboard types it.
import { type CDPSession, expect, type Page, test } from '@playwright/test';

test.use({ hasTouch: true, isMobile: true });

const open = async (page: Page, width: number, query: string) => {
  await page.setViewportSize({ width, height: 900 });
  await page.goto(`${process.env.E2E_URL}/?dev=phonefield&${query}`);
  await expect(page.locator('.hx-phonefield .hx-composer__acts').last()).toBeVisible();
  await page.evaluate(async () => {
    await document.fonts.ready;
    await Promise.all(document.getAnimations().map((a) => a.finished.catch(() => undefined)));
  });
};

/** What is wrong in the bottom rows on the screen: buttons over one another, past the field, too small for a finger. */
const faults = (page: Page) =>
  page.evaluate(() => {
    const out: string[] = [];
    for (const section of document.querySelectorAll<HTMLElement>('.hx-phonefield')) {
      const say = (what: string) => out.push(`${section.dataset.state}: ${what}`);
      const bar = section.querySelector('.hx-composer__bar') as HTMLElement;
      const within = bar.getBoundingClientRect();
      const parts = [...bar.querySelectorAll('button, [role="button"]')]
        .map((el) => ({
          name: el.getAttribute('aria-label') || el.className,
          r: el.getBoundingClientRect(),
          el,
        }))
        .filter(({ r }) => r.width > 0);
      parts.forEach((a, i) => {
        if (a.r.width < 39.5 || a.r.height < 39.5) say(`${a.name} is small`);
        if (a.r.left < within.left - 0.6 || a.r.right > within.right + 0.6) say(`${a.name} is past the row`);
        for (const b of parts.slice(i + 1))
          if (
            a.r.left < b.r.right - 0.1 &&
            b.r.left < a.r.right - 0.1 &&
            a.r.top < b.r.bottom - 0.1 &&
            b.r.top < a.r.bottom - 0.1
          )
            say(`${a.name} is over ${b.name}`);
      });
      const name = section.querySelector('.hx-model__name') as HTMLElement;
      // A name with its version («Sonnet 5.5») stands whole, a longer one keeps as much of it.
      const letters = name.textContent?.length ?? 0;
      if (name.clientWidth < name.scrollWidth && (letters <= 10 || name.clientWidth < 84))
        say(`the model is cut to ${name.clientWidth} px of ${name.scrollWidth}`);
      const hint = section.querySelector('.hx-composer__next')?.getBoundingClientRect();
      if (hint && hint.bottom > within.top + 0.1) say('the hint is over the row');
    }
    return out;
  });

for (const width of [320, 340, 360, 375, 390, 412, 480])
  test(`the bottom row at ${width} px`, async ({ page }) => {
    for (const lang of ['ru', 'en'])
      for (const font of [100, 130]) {
        await open(page, width, `lang=${lang}&font=${font}`);
        expect(await faults(page), `${lang}, text ${font}%`).toEqual([]);
      }
  });

test('Ultracode is its mark alone, and a tap switches it off', async ({ page }) => {
  await open(page, 390, 'lang=en&state=ultracode-voice');
  const mark = page.getByRole('button', { name: 'Turn off Ultracode' });
  await expect(mark).toBeVisible();
  await expect(mark.getByText('Ultracode')).toBeHidden();
  await mark.tap();
  await expect(mark).toHaveCount(0);
});

const HINT = 'Write tests for the form';
const SPACES: [string, (page: Page, cdp: CDPSession) => Promise<unknown>][] = [
  ['a key', (page) => page.keyboard.press('Space')],
  ['a commit of the IME', (_, cdp) => cdp.send('Input.insertText', { text: ' ' })],
  ['a non-breaking one', (_, cdp) => cdp.send('Input.insertText', { text: '\u00a0' })],
  [
    'a composition of the IME',
    async (_, cdp) => {
      await cdp.send('Input.imeSetComposition', { text: ' ', selectionStart: 1, selectionEnd: 1 });
      await cdp.send('Input.insertText', { text: ' ' });
    },
  ],
];
for (const [name, press] of SPACES)
  test(`the hint is taken by a space: ${name}`, async ({ page }) => {
    await open(page, 390, 'lang=en&state=hint');
    const field = page.locator('.hx-composer__input');
    await expect(page.locator('.hx-composer__next kbd')).toHaveText('space');
    await field.focus();
    await press(page, await page.context().newCDPSession(page));
    await expect(field).toHaveValue(HINT);
    await expect(field).toBeFocused();
    expect(await field.evaluate((el: HTMLTextAreaElement) => el.selectionStart)).toBe(HINT.length);
    await expect(page.locator('.hx-composer__next')).toHaveCount(0);
  });

test('a taken hint is undone as typed text is', async ({ page }) => {
  await open(page, 390, 'lang=en&state=hint');
  const field = page.locator('.hx-composer__input');
  await field.focus();
  await page.keyboard.press('Space');
  await expect(field).toHaveValue(HINT);
  await page.keyboard.press('ControlOrMeta+z');
  await expect(field).toHaveValue('');
});
