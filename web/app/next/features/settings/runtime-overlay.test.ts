import { describe, expect, it } from 'vitest';
import { overlaid } from '@/next/features/settings/runtime-overlay';
import type { RuntimeSettings } from '@/next/protocol/v2';

const shown = {
  idleStop: '2h',
  limitContinue: 'on',
  delegation: { maxChildren: 5, anyChat: true, answers: 'parent' },
} as RuntimeSettings;
// Changed on another machine of the person since the page was opened.
const fresh = {
  idleStop: '6h',
  limitContinue: 'off',
  delegation: { maxChildren: 3, anyChat: false, answers: 'person' },
} as RuntimeSettings;

describe('a change of one setting on a page that has been open for long', () => {
  it('sends the settings of now with that one', () => {
    expect(overlaid(fresh, shown, { idleStop: '1h' })).toEqual({ ...fresh, idleStop: '1h' });
  });
  it('sends the one field of the delegation, not what the page still shows of it', () => {
    const patch = { delegation: { ...shown.delegation!, maxChildren: 10 } } as Partial<RuntimeSettings>;
    expect(overlaid(fresh, shown, patch).delegation).toEqual({ ...fresh.delegation, maxChildren: 10 });
  });
  it('sends the whole delegation to a machine that had none', () => {
    const { delegation: _, ...bare } = fresh;
    const patch = { delegation: shown.delegation } as Partial<RuntimeSettings>;
    expect(overlaid(bare as RuntimeSettings, bare as RuntimeSettings, patch).delegation).toEqual(
      shown.delegation,
    );
  });
});
