import { describe, expect, it } from 'vitest';
import type { AgentModel } from '@/next/protocol/v2';
import { priceLine, shortLabel, vendorGroups } from '@/next/features/composer/vendor-groups';

const m = (id: string, label: string): AgentModel => ({
  id,
  label,
  hint: '',
  efforts: [],
  defaultEffort: null,
});
const many = [
  ...['a', 'b', 'c', 'd'].map((x) => m(`amazon/nova-${x}`, `Amazon: Nova ${x}`)),
  ...['a', 'b', 'c', 'd'].map((x) => m(`anthropic/claude-${x}`, `Anthropic: Claude ${x}`)),
  ...['a', 'b', 'c', 'd'].map((x) => m(`google/gemini-${x}`, `Google: Gemini ${x}`)),
];

describe('vendorGroups', () => {
  it('leaves a short list alone', () => {
    expect(vendorGroups(many.slice(0, 10), { stars: [], uses: {} })).toBeNull();
  });
  it('puts starred vendors first, then the most picked, then by name', () => {
    const groups = vendorGroups(many, { stars: ['google'], uses: { anthropic: 3 } })!;
    expect(groups.map((g) => g.key)).toEqual(['google', 'anthropic', 'amazon']);
    expect(groups[0]).toMatchObject({ name: 'Google', starred: true });
    expect(groups[1]?.uses).toBe(3);
  });
  it('shows the label without its vendor and the price per million tokens', () => {
    expect(shortLabel(m('x/y', 'Amazon: Nova Pro'))).toBe('Nova Pro');
    expect(priceLine({ inPrice: 3, outPrice: 15 })).toBe('$3 / $15');
    expect(priceLine({ inPrice: 0.035, outPrice: 0.14 })).toBe('$0.035 / $0.14');
    expect(priceLine({})).toBeNull();
  });
});
