import { describe, expect, it } from 'vitest';
import {
  NEWS,
  newsOf,
  readResetNews,
  resetDue,
  type IResetNews,
  type TResetMemory,
} from '@/next/features/limits/resets';

const HOUR = 3_600_000;
const NOW = Date.UTC(2026, 11, 21, 12);
const reset = (id: string, at: number, more: object = {}) => ({ id, kind: 'full', at, ...more });
const news = (more: object): IResetNews =>
  readResetNews({
    on: true,
    checkedAt: NOW,
    source: { name: 'news.example.org', url: 'https://news.example.org/' },
    ...more,
  })!;

describe('the reader', () => {
  it('is null where the installation asks nobody or its server has no such news', () => {
    for (const doc of [{ on: false }, null, 'x', {}]) expect(readResetNews(doc)).toBeNull();
  });

  it('takes nothing it cannot use from somebody else’s words', () => {
    const got = news({
      last: { id: 'a', kind: 'odd', at: NOW, text: 'x'.repeat(2000), url: 'javascript:alert(1)' },
      announced: { id: 'b', at: 'soon' },
      source: { name: 'n', url: 'http://plain.example.org' },
    });
    expect(got.last).toMatchObject({ kind: 'full', url: null, due: null, observed: false });
    expect(got.last?.text).toHaveLength(300);
    expect(got.announced).toBeNull();
    // A mirror inside a network without https is still named, with no link.
    expect(got.source).toEqual({ name: 'n', url: null });
  });
});

describe('what the news comes to', () => {
  it('puts an announcement over a reset that was, and a guess makes neither', () => {
    const last = reset('a', NOW - 10 * HOUR);
    expect(newsOf(news({ last, announced: reset('b', NOW, { for: NOW + HOUR }) }), NOW)).toBe(NEWS.announced);
    expect(newsOf(news({ last }), NOW)).toBe(NEWS.happened);
    expect(newsOf(news({ last: reset('a', NOW - 80 * HOUR), forecast: { percent: 90 } }), NOW)).toBe(
      NEWS.none,
    );
    expect(newsOf(news({ checkedAt: undefined, failed: true }), NOW)).toBe(NEWS.unknown);
  });

  it('does not say what is announced now from news of days ago', () => {
    const old = { checkedAt: NOW - 30 * HOUR, failed: true };
    expect(newsOf(news({ ...old, last: reset('a', NOW - 200 * HOUR) }), NOW)).toBe(NEWS.unknown);
    expect(newsOf(news({ ...old, announced: reset('b', NOW - 40 * HOUR) }), NOW)).toBe(NEWS.unknown);
    // What has been stays so.
    expect(newsOf(news({ ...old, last: reset('a', NOW - 40 * HOUR) }), NOW)).toBe(NEWS.happened);
  });
});

describe('the notice', () => {
  const tell = (memory: TResetMemory, more: object, now = NOW) => resetDue(news(more), memory, now);

  it('tells an announcement once, and not the reset it promised', () => {
    const announced = reset('b', NOW - HOUR, { for: NOW + 12 * HOUR });
    const first = tell({}, { announced, last: reset('old', NOW - 200 * HOUR) });
    expect(first.due).toMatchObject({ ahead: true, reset: { id: 'b' } });
    expect(tell(first.memory, { announced }).due).toBeNull();
    // It landed a few hours late, told by another post.
    const late = NOW + 17 * HOUR;
    const landed = tell(first.memory, { last: reset('c', late) }, late + HOUR);
    expect(landed.due).toBeNull();
    // The next one is news again.
    const next = late + 100 * HOUR;
    expect(tell(landed.memory, { last: reset('d', next) }, next + HOUR).due).toMatchObject({ ahead: false });
  });

  it('keeps quiet about an old reset, one nobody announced, and a forecast', () => {
    expect(tell({}, { last: reset('a', NOW - 30 * HOUR) }).due).toBeNull();
    expect(tell({}, { last: reset('a', NOW - HOUR, { observed: true }) }).due).toBeNull();
    expect(tell({}, { forecast: { percent: 95, text: 'soon' } }).due).toBeNull();
  });

  it('takes the same event from the other source for the one it told', () => {
    const told = tell({}, { last: reset('post-1', NOW - 5 * HOUR) });
    expect(told.due).toMatchObject({ ahead: false });
    expect(tell(told.memory, { last: reset('post-2', NOW - 2 * HOUR) }).due).toBeNull();
    const ahead = tell({}, { announced: reset('p-1', NOW - 5 * HOUR, { for: NOW + HOUR }) });
    expect(
      tell(ahead.memory, { announced: reset('p-2', NOW - HOUR, { for: NOW + 3 * HOUR }) }).due,
    ).toBeNull();
    // Another reset two days on is told.
    const next = NOW + 48 * HOUR;
    expect(tell(told.memory, { last: reset('post-3', next) }, next).due).not.toBeNull();
  });

  it('tells the post that follows a reset seen before it', () => {
    const seen = tell({}, { last: reset('2026-12-21T09', NOW - 3 * HOUR, { observed: true }) });
    expect(seen.due).toBeNull();
    expect(tell(seen.memory, { last: reset('post', NOW - 2 * HOUR) }).due).toMatchObject({ ahead: false });
  });

  it('forgets what is long gone', () => {
    const memory = { a: { at: NOW - 100 * 24 * HOUR, ahead: false, banked: false } };
    expect(tell(memory, {}).memory).toEqual({});
  });
});
