import { describe, expect, it } from 'vitest';

import { fitSquare } from './mark-file';

describe('fitSquare', () => {
  it('puts a wide and a tall picture whole in the middle', () => {
    expect(fitSquare(400, 200, 100)).toEqual({ x: 0, y: 25, w: 100, h: 50 });
    expect(fitSquare(50, 100, 100)).toEqual({ x: 25, y: 0, w: 50, h: 100 });
  });

  it('fills the square with a picture that names no size', () => {
    expect(fitSquare(0, 0, 64)).toEqual({ x: 0, y: 0, w: 64, h: 64 });
  });
});
