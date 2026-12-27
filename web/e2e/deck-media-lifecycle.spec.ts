import { execFileSync } from 'node:child_process';
import { expect, test } from '@playwright/test';
import { previews, send } from './design-motion-rig';

// Small, silent, local fixture. No board, account, network or camera is involved.
test('harbour clips obey reveal, recording pause and a return to the warmed slide', async ({ page }) => {
  const clip = execFileSync(
    'ffmpeg',
    [
      '-v',
      'error',
      '-nostdin',
      '-f',
      'lavfi',
      '-i',
      'testsrc2=size=128x72:rate=8:duration=8',
      '-threads',
      '1',
      '-c:v',
      'libx264',
      '-movflags',
      'frag_keyframe+empty_moov',
      '-f',
      'mp4',
      'pipe:1',
    ],
    { timeout: 10000 },
  ).toString('base64');
  const [board, neighbour] = await previews(page, '.ru');
  await board.evaluate((data) => {
    const root = document.querySelector('#dc-root')!;
    for (const id of ['west', 'east', 'camera']) {
      const el = document.createElement('video');
      el.id = id;
      el.autoplay = id !== 'camera';
      el.controls = id === 'camera';
      el.loop = true;
      el.muted = true;
      el.src = 'data:video/mp4;base64,' + data;
      if (id === 'west') root.append(el);
      else {
        el.dataset.step = '7';
        document.querySelector('#last')!.append(el);
      }
    }
  }, clip);
  const live = (on: boolean, paused = false) => ({ type: 'tk:deck-live', on, paused });
  const step = (n: number) => ({ type: 'tk:deck-step', n });
  // The second clip is nested in an earlier DOM node. Track playback
  // by clip identity so the assertions also hold after a layer reorder.
  const clips = () =>
    board.evaluate(() =>
      ['west', 'east', 'camera'].map((id) => {
        const video = document.getElementById(id) as HTMLVideoElement;
        return { id, paused: video.paused, time: video.currentTime };
      }),
    );
  const playing = async () => (await clips()).filter((v) => !v.paused).map((v) => v.id);
  const times = async () => (await clips()).map((v) => v.time);
  await send(page, { type: 'tk:deck', on: true, mode: 'rec' }, step(1), live(true));
  await expect.poll(playing).toEqual(['west']);
  await expect(board.locator('#east')).not.toHaveAttribute('data-step-on');
  await send(page, step(2));
  await expect.poll(playing).toEqual(['west', 'east']);
  await expect
    .poll(() =>
      board.evaluate(() =>
        Array.from(document.querySelectorAll<HTMLVideoElement>('video[autoplay]')).every(
          (v) => v.readyState >= 2,
        ),
      ),
    )
    .toBe(true);
  await board.evaluate(() => {
    for (const el of document.querySelectorAll<HTMLVideoElement>('video[autoplay]')) el.currentTime = 3;
  });
  await send(page, live(true, true));
  await expect.poll(playing).toEqual([]);
  await expect
    .poll(() => board.evaluate(() => Array.from(document.querySelectorAll('video')).every((v) => !v.seeking)))
    .toBe(true);
  const paused = await times();
  const clock = await board.evaluate(() => performance.now());
  const other = await neighbour.evaluate(() => performance.now());
  await expect.poll(() => neighbour.evaluate(() => performance.now())).toBeGreaterThan(other + 120);
  expect(await times()).toEqual(paused);
  expect(await board.evaluate(() => performance.now())).toBe(clock);
  await send(page, live(true));
  await expect.poll(playing).toEqual(['west', 'east']);
  expect((await times())[1]).toBeGreaterThanOrEqual(3);
  await send(page, live(false), step(0), live(true, true));
  await expect.poll(playing).toEqual([]);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await send(page, live(true));
  await expect.poll(playing).toEqual(['west']);
  expect((await times())[0]).toBeLessThan(3);
  await send(page, step(2));
  await expect.poll(playing).toEqual(['west', 'east']);
  expect((await times())[1]).toBeLessThan(3);
  await expect(board.locator('#last')).toHaveCSS('animation-name', 'none');
  await send(page, step(0));
  await expect.poll(playing).toEqual(['west']);
});
