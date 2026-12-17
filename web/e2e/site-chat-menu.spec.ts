import { expect, test } from '@playwright/test';

test('Sinopia chat menu owns the pointer above the draggable header', async ({ page }) => {
  await page.goto(`${process.env.E2E_URL}/?dev=shell&route=doc&place=chat&lang=en`);
  const stage = page.locator('.hx-appstage');
  const head = stage.locator('.hx-site__chat-head');
  const trigger = head.locator('.hx-chatmenu__btn');
  const menu = page.locator('.hx-chatmenu');
  for (const [label, mode] of [
    ['Window', 'float'],
    ['Side', 'chat'],
  ] as const) {
    await trigger.click();
    const item = menu.getByRole('menuitem', { name: label, exact: true });
    await item.hover();
    await page.mouse.down();
    await expect(stage).not.toHaveAttribute('data-resizing', /.+/);
    await page.mouse.up();
    await expect(stage).toHaveAttribute('data-mode', mode);
    await expect(menu).toBeHidden();
  }

  const bounds = await stage.boundingBox();
  if (!bounds) throw new Error('missing app stage');
  await head.hover({ position: { x: 8, y: 16 } });
  await page.mouse.down();
  await expect(stage).toHaveAttribute('data-resizing', 'dock');
  await page.mouse.move(bounds.x + bounds.width - 30, bounds.y + 200, { steps: 10 });
  await page.mouse.up();
  await expect(stage).toHaveAttribute('data-dock', 'right');
});
