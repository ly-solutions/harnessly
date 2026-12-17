import { describe, expect, it } from 'vitest';
import { stripTurns, withThumbTry } from '@/next/features/designly/deck/deck-strip';

describe('stripTurns', () => {
  it('asks for four pictures at a time, in the order of the strip', () => {
    expect(stripTurns(['a', 'b', 'c', 'd', 'e', 'f'], new Set())).toEqual([
      true,
      true,
      true,
      true,
      false,
      false,
    ]);
  });

  it('gives the next turn once a picture has loaded, failed or is waiting on a retry timer', () => {
    expect(stripTurns(['a', 'b', 'c', 'd', 'e'], new Set(['a']))).toEqual([true, true, true, true, true]);
    expect(stripTurns(['a', 'b', 'c', 'd', 'e'], new Set(), 2, new Set(['a']))).toEqual([
      true,
      true,
      true,
      false,
      false,
    ]);
  });

  it('skips the slides without a picture and asks again for a picture that changed', () => {
    expect(stripTurns([null, 'a2', 'b', 'c'], new Set(['a1', 'b']))).toEqual([false, true, true, true]);
  });
});

describe('withThumbTry', () => {
  it('leaves the URL untouched on the first try and appends try=N on retries', () => {
    expect(withThumbTry('/thumb?v=1&fresh=1', 0)).toBe('/thumb?v=1&fresh=1');
    expect(withThumbTry('/thumb?v=1&fresh=1', 2)).toBe('/thumb?v=1&fresh=1&try=2');
    expect(withThumbTry('/thumb', 1)).toBe('/thumb?try=1');
  });
});
