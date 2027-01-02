import { describe, expect, it, vi } from 'vitest';
import {
  bottomWindow,
  coversWindow,
  ESTIMATED_TURN_PX,
  feedWindow,
  HeightCache,
  indexedWindow,
  OVERSCAN,
  rangeForKeys,
  RESERVE,
  sameWindow,
  VIRTUAL_FROM,
} from '@/next/features/chat/feed-window';

const keys = (n: number) => Array.from({ length: n }, (_, index) => `t${index}`);
const none = new Map<string, number>();

describe('feedWindow', () => {
  it('does not draw hundreds of rich answers together in a mid-sized chat', () => {
    const small = bottomWindow(keys(260), none);
    const large = bottomWindow(keys(1300), none);
    expect(small.end - small.start).toBeLessThan(64);
    expect(small.end - small.start).toBe(large.end - large.start);
  });

  it('restores a bounded slice after a reconnect, rewind or a replaced page', () => {
    const list = keys(10_000);
    for (const [a, b] of [
      ['gone', 'missing'],
      ['gone', list[50]],
      [list[50], 'gone'],
      [list[40], list[5]],
    ]) {
      const range = rangeForKeys(list, { startKey: a, endKey: b });
      expect(range.end - range.start).toBeGreaterThan(0);
      expect(range.end - range.start).toBeLessThanOrEqual(2 * OVERSCAN);
    }
    expect(rangeForKeys(list, { startKey: list[198], endKey: list[245] })).toEqual({ start: 198, end: 246 });
  });
  it('draws everything below the threshold', () => {
    expect(feedWindow(keys(VIRTUAL_FROM - 1), none, 5000, 800)).toMatchObject({
      start: 0,
      end: VIRTUAL_FROM - 1,
      top: 0,
      bottom: 0,
    });
  });

  it('draws the viewport ±40 turns, with spacers that add up to the whole height', () => {
    const list = keys(5000);
    const scrollTop = 2000 * ESTIMATED_TURN_PX;
    const win = feedWindow(list, none, scrollTop, 800);
    const inView = Math.ceil(800 / ESTIMATED_TURN_PX);
    expect(win.start).toBe(2000 - OVERSCAN);
    expect(win.end).toBeGreaterThanOrEqual(2000 + inView + OVERSCAN);
    expect(win.end - win.start).toBeLessThan(inView + OVERSCAN * 2 + 3);
    const drawn = (win.end - win.start) * ESTIMATED_TURN_PX;
    expect(win.top + drawn + win.bottom).toBe(list.length * ESTIMATED_TURN_PX);
  });

  it('uses measured heights over the estimate', () => {
    const list = keys(400);
    const heights = new Map(list.map((key) => [key, 40]));
    const win = feedWindow(list, heights, 200 * 40, 400);
    expect(win.start).toBe(200 - OVERSCAN);
    expect(win.top).toBe((200 - OVERSCAN) * 40);
  });

  it('opens at the bottom', () => {
    const list = keys(1000);
    const win = bottomWindow(list, none);
    expect(win.end).toBe(1000);
    expect(win.bottom).toBe(0);
    expect(win.top).toBe(win.start * ESTIMATED_TURN_PX);
    expect(sameWindow(win, { ...win, top: win.top + 0.5 })).toBe(true);
    expect(sameWindow(win, { ...win, start: win.start + 1 })).toBe(false);
  });

  it('keeps the drawn range until the viewport comes within RESERVE turns of its edge', () => {
    const list = keys(5000);
    const at = (index: number) => feedWindow(list, none, index * ESTIMATED_TURN_PX, 800);
    const drawn = at(2000);
    expect(coversWindow(drawn.start, drawn.end, at(2000 - (OVERSCAN - RESERVE)), list.length)).toBe(true);
    expect(coversWindow(drawn.start, drawn.end, at(2000 - (OVERSCAN - RESERVE) - 1), list.length)).toBe(
      false,
    );
    expect(coversWindow(0, 100, at(0), list.length)).toBe(true);
  });
});

describe('indexed feed geometry', () => {
  it('updates just the changed tail and does not reread row heights while scrolling', () => {
    const list = keys(10_000);
    let baselineReads = 0;
    class Baseline extends Map<string, number> {
      override get(key: string) {
        baselineReads++;
        return super.get(key);
      }
    }
    const original = new Baseline();
    // bottomWindow sums every hidden row, as the feed used to on each render.
    const expected = bottomWindow(list, original).top;
    expect(baselineReads).toBe(9968);
    const heights = new HeightCache();
    const read = vi.spyOn(heights, 'get');
    heights.layout(list);
    expect(read).toHaveBeenCalledTimes(list.length);
    read.mockClear();
    for (let i = 0; i < 100; i++) {
      heights.set('t9999', 200 + i);
      const { offsets } = heights.layout(list);
      expect(offsets.at(-1)).toBe(9999 * ESTIMATED_TURN_PX + 200 + i);
      expect(indexedWindow(offsets, 0, 800).first).toBe(0);
      expect(indexedWindow(offsets, offsets[list.length] - 5, 800).first).toBe(9999);
      expect(heights.spacers(list, null).top).toBe(expected);
    }
    // One comparison at set and one recomputed height per frame.
    expect(read).toHaveBeenCalledTimes(200);
  });

  it('keeps keyed heights across reordered pages and forgets retired keys on commit', () => {
    const list = keys(100);
    const heights = new HeightCache();
    heights.layout(list);
    heights.set('t0', 0);
    heights.set('t1', 35.5);
    heights.set('t2', 20);
    const { offsets } = heights.layout(list);
    expect(indexedWindow(offsets, 10, 35.5, 10)).toMatchObject({ first: 1, last: 1 });
    expect(indexedWindow(offsets, 45.5, 20, 10)).toMatchObject({ first: 2, last: 2 });
    const reordered = ['new', 't2', 't1', ...list.slice(3)];
    heights.retain(reordered);
    expect(heights.get('t0')).toBeUndefined();
    expect(heights.get('t2')).toBe(20);
    expect(heights.spacers(reordered, { startKey: 't1', endKey: 't4' })).toEqual({
      start: 2,
      end: 5,
      top: ESTIMATED_TURN_PX + 20,
      bottom: 95 * ESTIMATED_TURN_PX,
    });
  });
});

it('trims an open-ended range even if new rows keep arriving at the bottom', () => {
  let start = 0;
  let maxRows = 0;
  for (let count = VIRTUAL_FROM; count <= 10000; count++) {
    const first = count - 5;
    const next = { first, last: count - 1, start: first - OVERSCAN, end: count, top: 0, bottom: 0 };
    if (!coversWindow(start, count, next, count)) start = next.start;
    maxRows = Math.max(maxRows, count - start);
  }
  expect(maxRows).toBe(5 + 3 * OVERSCAN);
  expect(start).toBeGreaterThan(9900);
});
