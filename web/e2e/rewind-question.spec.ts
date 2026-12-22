import { expect, test, type Page } from '@playwright/test';

// The one question of «Edit and continue from here» in the real page, on the gallery's mock chat: the conversation
// alone goes back whatever happens to the count of the files (?dev=chat, no machine behind it).
const open = async (page: Page, scene: string, theme = 'light') => {
  const base = process.env.E2E_URL;
  if (!base) throw new Error('The browser test setup must provide E2E_URL');
  await page.goto(`${base.replace(/\/$/, '')}/?dev=chat&scene=${scene}&lang=en&theme=${theme}&chrome=0`);
  const act = page.getByRole('button', { name: 'Edit and continue from here' }).last();
  // The action shows on hover, or after a long press on the phone: the click does not wait for either.
  await act.dispatchEvent('click');
  const field = page.getByRole('textbox', { name: 'New text of the message' });
  await field.fill('Only the mapping, please');
  await field.press('Control+Enter');
  return {
    field,
    chatOnly: page.getByRole('button', { name: /Conversation only/ }),
    withFiles: page.getByRole('button', { name: /Conversation and files/ }),
  };
};

for (const [theme, width] of [
  ['light', 1280],
  ['dark', 390],
] as const) {
  test(`files that are not counted hold nothing back (${theme}, ${width} px)`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 800 });
    const ask = await open(page, 'rewind-uncounted', theme);
    await expect(page.getByText('Not counted in time')).toBeVisible();
    await expect(ask.chatOnly).toBeEnabled();
    await expect(ask.withFiles).toBeDisabled();
    await page.screenshot({ path: info.outputPath(`uncounted-${theme}.png`) });
    await page.getByRole('button', { name: 'Count again' }).click();
    await expect(ask.withFiles).toBeEnabled();
    await expect(page.getByText('web/app/pay/form.ts')).toBeVisible();
    await page.screenshot({ path: info.outputPath(`counted-${theme}.png`) });
  });
}

test('the conversation goes back while the files are still being counted', async ({ page }, info) => {
  const ask = await open(page, 'rewind-counting');
  await expect(page.getByText('Checking what will change')).toBeVisible();
  await expect(ask.withFiles).toBeDisabled();
  await page.screenshot({ path: info.outputPath('counting.png') });
  await ask.chatOnly.click();
  await expect(ask.field).toHaveCount(0);
  await expect(page.getByText('Only the mapping, please')).toBeVisible();
});

test('a machine that takes its time is not a failure, and the words outlive a closed editor', async ({
  page,
}, info) => {
  const ask = await open(page, 'rewind-long');
  await ask.chatOnly.click();
  await expect(page.getByText('The machine is still working on it')).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole('alert')).toHaveCount(0);
  await page.screenshot({ path: info.outputPath('long.png') });
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(ask.field).toHaveCount(0);
  await page.getByRole('button', { name: 'Open the edit' }).click();
  await expect(ask.field).toHaveValue('Only the mapping, please');
});

test('an edit refused after its editor was closed says so under the message', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 800 });
  const ask = await open(page, 'rewind-refused', 'dark');
  await ask.chatOnly.click();
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.getByText('Sending your edit')).toBeVisible();
  await page.screenshot({ path: info.outputPath('sending-aside.png') });
  await expect(page.getByRole('alert')).toContainText('An error on the machine');
  await page.screenshot({ path: info.outputPath('refused-aside.png') });
  await page.getByRole('button', { name: 'Open the edit' }).click();
  await expect(ask.field).toHaveValue('Only the mapping, please');
});

test('a list of files that grew old is counted again before anything is returned', async ({ page }, info) => {
  const ask = await open(page, 'rewind-moving');
  await expect(page.getByText('web/app/pay/new-1.ts')).toBeVisible();
  // The list is good for 10 s.
  await page.waitForTimeout(11_000);
  await ask.withFiles.click();
  await expect(page.getByText('The files have changed while you were choosing')).toBeVisible();
  await expect(page.getByText('web/app/pay/new-2.ts')).toBeVisible();
  await expect(ask.field).toHaveCount(1);
  await page.screenshot({ path: info.outputPath('moved.png') });
  await ask.withFiles.click();
  await expect(ask.field).toHaveCount(0);
});
