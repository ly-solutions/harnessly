// Signs a fresh runtime in and opens one chat with the fake agent, then writes the session cookie and the chat's path
// for the bench. Run from web/ (it needs @playwright/test):
//   node seed.mjs setup URL STATE   — set the password, keep the signed-in state and the cookie (STATE.cookie)
//   node seed.mjs chat URL STATE    — open a chat with the fake agent, write its path to STATE.chat
import { writeFileSync } from 'node:fs';
import { chromium } from '@playwright/test';

const [mode, url, out] = process.argv.slice(2);
const browser = await chromium.launch();
const context = await browser.newContext(mode === 'chat' ? { storageState: out } : {});
const page = await context.newPage();
await page.addInitScript(() => localStorage.setItem('hx:whats-new', JSON.stringify({ upTo: '9999-12-31', ids: [] })));
await page.goto(url);
if (mode === 'setup') {
  const form = page.getByTestId('setup-form');
  await form.locator('input[name=password]').fill('bench horse battery');
  await form.locator('input[name=confirm]').fill('bench horse battery');
  await form.locator('button[type=submit]').click();
  await page.locator('.hx-composer__input').waitFor({ timeout: 60_000 });
  await context.storageState({ path: out });
  const cookies = await context.cookies();
  writeFileSync(`${out}.cookie`, cookies.map((c) => `${c.name}=${c.value}`).join('; '), { mode: 0o600 });
  await page.screenshot({ path: `${out}.setup.png` });
  await browser.close();
  console.log(`signed in, cookies ${cookies.map((c) => c.name).join(',')}`);
  process.exit(0);
}
const input = page.locator('.hx-composer__input');
await input.fill('Hello from the desktop bench. Please answer with a short paragraph.');
await input.press('Enter');
await page.locator('.hx-feed').waitFor({ timeout: 60_000 });
await page.waitForTimeout(5_000);
const path = new URL(page.url()).pathname;
await page.screenshot({ path: `${out}.chat.png` });
writeFileSync(`${out}.chat`, path);
await browser.close();
console.log(`chat path ${path}`);
