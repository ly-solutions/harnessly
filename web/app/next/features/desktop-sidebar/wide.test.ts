import { describe, expect, it } from 'vitest';
import { widenQuery } from './wide';

describe('widenQuery', () => {
  it('decides every width feature as a wide window would', () => {
    expect(widenQuery('(max-width: 900px)')).toBe('(max-width: 0px)');
    expect(widenQuery('(min-width: 901px)')).toBe('(min-width: 0px)');
    expect(widenQuery('not all and (max-width: 900px)')).toBe('not all and (max-width: 0px)');
    expect(widenQuery('(max-width: 900px) and (prefers-reduced-motion: reduce)')).toBe(
      '(max-width: 0px) and (prefers-reduced-motion: reduce)',
    );
    expect(widenQuery('(width <= 700px), (hover: none)')).toBe('(max-width: 0px), (hover: none)');
    expect(widenQuery('(hover: none)')).toBe('(hover: none)');
  });
});
