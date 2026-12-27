import { describe, expect, it } from 'vitest';
import { isIdle, raiseIndex, RANK, rankOf, TAB_IDLE_MS, type TRank } from '@/next/features/shell/tab-tidy';
import { CHAT_STATUS } from '@/next/features/sidebar/types';

describe('idle timeout for top tabs', () => {
  it.each(['/c/x', '/designly/board?chat=x&edit=1'])('keeps %s even after days without chat data', (path) => {
    expect(isIdle({ path, leftAt: 0 }, 7 * 86400000)).toBe(false);
  });

  it('still expires inactive pages without a chat', () => {
    const page = { path: '/settings', leftAt: 10 };
    expect(isIdle(page, TAB_IDLE_MS + 9)).toBe(false);
    expect(isIdle(page, TAB_IDLE_MS + 10)).toBe(true);
    expect(isIdle({ ...page, leftAt: null }, TAB_IDLE_MS + 10)).toBe(false);
  });
});

describe('raiseIndex: a tab that comes to want the person moves to the front', () => {
  const ranks = (entries: [string, TRank][]) => new Map(entries);

  it('puts a question first and a finished turn behind the questions', () => {
    const order = ['a', 'b', 'c', 'd'];
    expect(raiseIndex(order, ranks([['d', RANK.answer]]), 'd')).toBe(0);
    expect(
      raiseIndex(
        order,
        ranks([
          ['a', RANK.answer],
          ['d', RANK.read],
        ]),
        'd',
      ),
    ).toBe(1);
    expect(
      raiseIndex(
        order,
        ranks([
          ['a', RANK.read],
          ['d', RANK.answer],
        ]),
        'd',
      ),
    ).toBe(0);
  });

  it('leaves a tab that is there already or that wants nothing', () => {
    expect(raiseIndex(['a', 'b'], ranks([['a', RANK.answer]]), 'a')).toBeNull();
    expect(raiseIndex(['a', 'b'], ranks([]), 'b')).toBeNull();
  });

  it('ranks by status', () => {
    expect(rankOf(CHAT_STATUS.perm)).toBe(RANK.answer);
    expect(rankOf(CHAT_STATUS.done)).toBe(RANK.read);
    expect(rankOf(CHAT_STATUS.thinking)).toBe(RANK.none);
    expect(rankOf(null)).toBe(RANK.none);
  });
});
