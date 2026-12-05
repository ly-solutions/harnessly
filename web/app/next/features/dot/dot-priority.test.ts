import { describe, expect, it } from 'vitest';
import type { IDotMessage } from './api';
import { isDigestNoise, topNow } from './dot-priority';

const msg = (
  id: string,
  importance: number | undefined,
  ageH: number,
  extra: Partial<IDotMessage> = {},
): IDotMessage => ({
  id,
  userId: 'u1',
  role: 'dot',
  body: id,
  sourceKind: 'external',
  createdAt: 1_000_000_000 - ageH * 3_600_000,
  importance,
  ...extra,
});

describe('topNow', () => {
  const now = 1_000_000_000;
  it('ranks the important of two days, the most important and the latest first', () => {
    const top = topNow(
      [
        msg('tracker', 3, 1),
        msg('romych', 5, 5),
        msg('c-level', 4, 2),
        msg('cu', 5, 1),
        msg('old', 5, 50),
        msg('mine', 5, 1, { role: 'user' }),
        msg('reply', 5, 1, { threadId: 't1' }),
      ],
      now,
    );
    expect(top.map((m) => m.id)).toEqual(['cu', 'romych', 'c-level']);
  });
  it('keeps five', () => {
    expect(
      topNow(
        Array.from({ length: 8 }, (_, i) => msg(`m${i}`, 4, i)),
        now,
      ),
    ).toHaveLength(5);
  });
});

describe('isDigestNoise', () => {
  it('folds only what the worker judged 1', () => {
    expect(isDigestNoise(msg('a', 1, 0))).toBe(true);
    expect(isDigestNoise(msg('b', undefined, 0))).toBe(false);
    expect(isDigestNoise(msg('c', 2, 0))).toBe(false);
  });
});
