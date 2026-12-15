import { describe, expect, it } from 'vitest';
import type { IDotMessage } from './api';
import { isDigestNoise } from './dot-priority';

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

describe('isDigestNoise', () => {
  it('folds only what the worker judged 1', () => {
    expect(isDigestNoise(msg('a', 1, 0))).toBe(true);
    expect(isDigestNoise(msg('b', undefined, 0))).toBe(false);
    expect(isDigestNoise(msg('c', 2, 0))).toBe(false);
  });
});
