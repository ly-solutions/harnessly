// Run with a local Playwright installation. No server, persistent profile or network.
const { test, expect } = require('playwright/test');
const fs = require('node:fs');
const prepare = fs.readFileSync(require.resolve('../check_hit.js'), 'utf8');

test.use({ offline: true, serviceWorkers: 'block' });

const board = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'">
<style>
  button { min-height: 44px }
  .covered { position: relative; display: inline-block }
  .covered::after { content: ''; position: absolute; inset: 0; opacity: 0 }
</style>
<button aria-pressed="false">A1</button>
<button aria-pressed="false">A2</button>
<output>0 seats / 0</output>
<div class="COVER"><button role="tab" aria-controls="declined">Next</button></div>
<p id="declined" hidden>Declined</p>
<p id="other" hidden>Wrong screen</p>
<button hidden>Retry</button>
<section></section>
<script>
  const seats = document.querySelectorAll('[aria-pressed]');
  for (const seat of seats) seat.onclick = () => {
    seat.setAttribute('aria-pressed', 'true');
    const n = document.querySelectorAll('[aria-pressed=true]').length;
    document.querySelector('output').textContent = n + ' seats / ' + n * 25;
  };
  const retry = document.querySelector('button[hidden]');
  document.querySelector('[role=tab]').onclick = () => {
    document.getElementById('DESTINATION').hidden = false;
    retry.hidden = false;
  };
  retry.onclick = () => {
    const section = document.querySelector('section');
    if (!section.childElementCount) {
      const row = document.createElement('p');
      row.textContent = 'Demo ' + Array.from(seats).filter(s => s.getAttribute('aria-pressed') === 'true').map(s => s.textContent).join(' + ');
      section.append(row);
    }
  };
</script>`;

for (const mobile of [false, true]) {
  test.describe(mobile ? 'phone' : 'desktop', () => {
    test.use({ hasTouch: mobile, viewport: mobile ? {width: 390, height: 844} : {width: 1440, height: 900} });
    for (const variant of ['covered', 'wrong panel', 'working']) {
      test(variant, async ({ page }) => {
        await page.context().route('**/*', route => route.abort());
        await page.setContent(board.replace('COVER', variant === 'covered' ? 'covered' : '')
          .replace('DESTINATION', variant === 'wrong panel' ? 'other' : 'declined'));
        const press = (locator, timeout = 5000) => mobile ? locator.tap({timeout}) : locator.click({timeout});
        const button = name => page.getByRole('button', {name, exact: true});
        const total = page.locator('output');
        await expect(button('A1')).toBeVisible();
        await press(button('A1'));
        await expect(total).toHaveText('1 seats / 25');
        await press(button('A2'));
        await expect(total).toHaveText('2 seats / 50');

        const controls = await page.evaluate(prepare + '(12)');
        const idx = controls.findIndex(c => c.label === 'Next');
        const next = page.getByRole('tab', {name: 'Next'});
        await expect(next).toBeVisible();
        if (variant === 'covered') {
          expect(controls[idx].blocked).toBe(true);
          await expect(press(next, 1500)).rejects.toThrow(/intercepts pointer events/);
          await expect(page.locator('#declined')).toBeHidden();
          return;
        }
        expect(controls[idx]).toMatchObject({blocked: false, safe: true});
        expect(await page.evaluate(i => window.__tkCheck.aim(i), idx)).toBeTruthy();
        await press(next);
        const result = await page.evaluate(() => window.__tkCheck.finish());
        if (variant === 'wrong panel') {
          expect(result).toBe('panel');
          await expect(page.locator('#other')).toBeVisible();
          await expect(page.locator('#declined')).toBeHidden();
          return;
        }
        expect(result).toBe('ok');
        await expect(page.locator('#declined')).toBeVisible();
        await expect(total).toHaveText('2 seats / 50');
        await expect(page.getByRole('button', {pressed: true})).toHaveCount(2);
        await press(button('Retry'));
        await press(button('Retry'));
        await expect(page.locator('section p')).toHaveText(['Demo A1 + A2']);
      });
    }
  });
}

test('skip hidden controls, inspect risky actions without pressing, cap the snapshot', async ({page}) => {
  await page.context().route('**/*', route => route.abort());
  await page.setContent(`
    <button disabled>Disabled</button><button style="opacity:0">Hidden</button>
    <div style="position:relative;display:inline-block">
      <button>Оплатить</button><div style="position:absolute;inset:0;opacity:0"></div>
    </div>
    <button aria-label="Delete">Next</button><form><button>Next</button></form>
    <button style="pointer-events:none">Back</button>
    ${'<button>More</button>'.repeat(14)}`);
  const controls = await page.evaluate(prepare + '(12)');
  expect(controls).toHaveLength(12);
  expect(controls.slice(0, 4)).toMatchObject([
    {label: 'Оплатить', blocked: true, safe: false},
    {label: 'Delete', safe: false},
    {label: 'Next', safe: false},
    {label: 'Back', blocked: true}
  ]);
  for (const i of [0, 1, 2, 3]) expect(await page.evaluate(i => window.__tkCheck.aim(i), i)).toBeNull();
});
