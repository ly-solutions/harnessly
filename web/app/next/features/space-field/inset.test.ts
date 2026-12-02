import { describe, expect, it } from 'vitest';
import { SPACE_FIELD_AIR, spaceFieldInset } from '@/next/features/space-field/inset';

describe('spaceFieldInset (HRN-1850)', () => {
  it('keeps the field, its distance from the bottom and the air free', () => {
    expect(spaceFieldInset(180, 32)).toBe(180 + 32 + SPACE_FIELD_AIR);
  });
  it('rounds a fractional height up so the tools are never under the field', () => {
    expect(spaceFieldInset(179.4, 32)).toBe(224);
  });
  it('never goes below the air alone', () => {
    expect(spaceFieldInset(-5, 0)).toBe(SPACE_FIELD_AIR);
  });
});
