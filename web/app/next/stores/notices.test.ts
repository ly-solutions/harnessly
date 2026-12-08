import { describe, expect, it } from 'vitest';
import {
  DEFAULT_NOTIFY,
  MAX_NOTICES,
  NEWS_LIFE_MS,
  expiredNews,
  parseNotices,
  parseNotify,
  withNotice,
  type INotice,
} from '@/next/stores/notices';

const notice = (chatId: string, key = `${chatId}:1`): INotice => ({
  key,
  chatId,
  kind: 'done',
  icon: 'circle-check',
  title: chatId,
  text: '',
  at: 1,
});

describe('the list of notices', () => {
  it('keeps one per chat, the newest on top, and the same event once', () => {
    let list = withNotice([], notice('a'));
    list = withNotice(list, notice('b'));
    list = withNotice(list, notice('a', 'a:2'));
    expect(list.map((n) => n.key)).toEqual(['a:2', 'b:1']);
    expect(withNotice(list, notice('b'))).toBe(list);
  });

  it('keeps multiple hub/Metis notices without overwriting earlier empty-chatId items', () => {
    const hub1: INotice = { ...notice('', 'dot-run:1'), kind: 'access', link: '/dot' };
    const hub2: INotice = { ...notice('', 'dot-run:2'), kind: 'access', link: '/dot' };
    let list = withNotice([], hub1);
    list = withNotice(list, hub2);
    expect(list.map((n) => n.key)).toEqual(['dot-run:2', 'dot-run:1']);
  });

  it('keeps at most a pile of them', () => {
    let list: readonly INotice[] = [];
    for (let i = 0; i < MAX_NOTICES + 5; i += 1) list = withNotice(list, notice(`c${i}`));
    expect(list).toHaveLength(MAX_NOTICES);
    expect(list[0]?.chatId).toBe(`c${MAX_NOTICES + 4}`);
  });

  it('reads back only what is a notice', () => {
    expect(parseNotices(JSON.stringify([notice('a'), { key: 1 }, null]))).toEqual([notice('a')]);
    expect(parseNotices('{oops')).toEqual([]);
  });
});

describe('the switches', () => {
  it('are the defaults where nothing was saved, the saved ones over them', () => {
    expect(parseNotify(null)).toEqual(DEFAULT_NOTIFY);
    expect(parseNotify(JSON.stringify({ sound: false, kinds: { done: false, other: true } }))).toEqual({
      ...DEFAULT_NOTIFY,
      sound: false,
      kinds: { ...DEFAULT_NOTIFY.kinds, done: false },
    });
  });

  it('keep a place only from its list, and the sounds one by one', () => {
    expect(
      parseNotify(JSON.stringify({ v: 3, place: 'bottom-left', cards: false, sounds: { done: true, x: 1 } })),
    ).toEqual({
      ...DEFAULT_NOTIFY,
      place: 'bottom-left',
      cards: false,
      sounds: { ...DEFAULT_NOTIFY.sounds, done: true },
    });
    expect(parseNotify(JSON.stringify({ place: 'middle' }))).toEqual(DEFAULT_NOTIFY);
  });

  it('move the old default corner to the top middle, but keep a corner picked after it', () => {
    expect(parseNotify(JSON.stringify({ place: 'top-right' })).place).toBe('top-center');
    expect(parseNotify(JSON.stringify({ place: 'top-left' })).place).toBe('top-left');
    expect(parseNotify(JSON.stringify({ v: 2, place: 'top-right' })).place).toBe('top-right');
    expect(parseNotify(JSON.stringify({ v: 3, place: 'top-right' })).place).toBe('top-right');
  });

  it('move the old default over the field to the top middle (HRN-1487), but keep it picked after', () => {
    expect(parseNotify(null).place).toBe('top-center');
    expect(parseNotify(JSON.stringify({ v: 3, place: 'bottom-center' })).place).toBe('top-center');
    expect(parseNotify(JSON.stringify({ v: 4, place: 'bottom-center' })).place).toBe('bottom-center');
  });

  it('keep the machine switch, on by default', () => {
    expect(parseNotify(JSON.stringify({ v: 3, machine: false })).machine).toBe(false);
    expect(parseNotify(JSON.stringify({ v: 3, machine: 'no' })).machine).toBe(true);
    expect(parseNotify(null).machine).toBe(true);
  });

  it('bring back the smart notice turned off before its switch was taken away', () => {
    expect(parseNotify(JSON.stringify({ v: 2, cards: false })).cards).toBe(true);
    expect(parseNotify(JSON.stringify({ cards: false })).cards).toBe(true);
  });
});

describe('news that nobody read', () => {
  const NOW = 10_000_000;
  const news = (key: string, kind: INotice['kind'], at: number): INotice => ({
    ...notice(key),
    key,
    kind,
    at,
  });

  it('goes by itself after a while, and what waits does not', () => {
    const list = [
      news('fresh', 'done', NOW - 1000),
      news('old', 'done', NOW - NEWS_LIFE_MS - 1),
      news('oldfail', 'failed', NOW - NEWS_LIFE_MS - 1),
      news('waiting', 'waiting', NOW - NEWS_LIFE_MS * 3),
    ];
    expect([...expiredNews(list, NOW)].sort()).toEqual(['old', 'oldfail']);
  });

  it('goes too when it carries the clock of another device far ahead of this page', () => {
    expect(expiredNews([news('ahead', 'done', NOW + NEWS_LIFE_MS + 1)], NOW).has('ahead')).toBe(true);
    expect(expiredNews([news('near', 'done', NOW + 5000)], NOW).has('near')).toBe(false);
  });

  it('leaves the sample of the settings alone', () => {
    const sample = { ...news('s', 'done', NOW - NEWS_LIFE_MS * 2), chatId: 'notice-sample' };
    expect(expiredNews([sample], NOW).size).toBe(0);
  });

  it('is one card per chat: a second finished turn replaces the first', () => {
    let list = withNotice([], news('a:t1:done', 'done', 1));
    list = withNotice(list, { ...news('a:t2:done', 'done', 2), chatId: 'a' });
    expect(list.filter((n) => n.chatId === 'a')).toHaveLength(1);
    expect(list[0]?.key).toBe('a:t2:done');
  });
});
