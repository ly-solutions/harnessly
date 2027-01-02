import { expect, it } from 'vitest';
import { createFeedSummary } from './feed-summary';
import type { TurnItem } from './types';

const row = (key: string, live = false, path?: string) =>
  ({
    key,
    kind: 'turn',
    turn: { status: live ? 'live' : 'done', files: path ? [{ path, op: 'read' }] : [], outputs: [] },
  }) as unknown as TurnItem;

it('checks identity but never walks the old turns again when only the live text changes', () => {
  let reads = 0;
  const history = Array.from({ length: 1000 }, (_, i) => {
    const item = row(String(i), false, 'docs/plan.md');
    const turn = item.turn;
    return {
      ...item,
      get turn() {
        reads++;
        return turn;
      },
    };
  });
  const summarize = createFeedSummary();
  const first = summarize([...history, row('tail', true)]);
  expect(first.running).toBe(true);
  expect(first.docsKey).toBe('docs/plan.md');
  reads = 0;
  for (let i = 0; i < 100; i++) {
    const next = summarize([...history, row('tail', true)]);
    expect(next.keys).toBe(first.keys);
    expect(next.running).toBe(true);
  }
  expect(reads).toBe(0);
});

it('invalidates middle replacements, changes to files and outputs, settling, rewinds and page prepends', () => {
  const summarize = createFeedSummary();
  const a = row('a'),
    b = row('b', true, 'a.md'),
    c = row('c');
  const first = summarize([a, b, c]);
  const changed = row('b', true, 'b.md');
  const result = summarize([a, { ...changed, settled: true }, c]);
  expect(result.keys).toBe(first.keys);
  expect(result.running).toBe(false);
  expect(result.docsKey).toBe('b.md');
  const other = row('other');
  other.turn.outputs = [
    { kind: 'doc', ref: 'docs/output.md' } as NonNullable<TurnItem['turn']['outputs']>[number],
  ];
  expect(summarize([a, other, c])).toEqual({
    keys: ['a', 'other', 'c'],
    running: false,
    docsKey: 'docs/output.md',
  });
  expect(summarize([b, a, other, c]).running).toBe(true);
  expect(summarize([a, c])).toEqual({ keys: ['a', 'c'], running: false, docsKey: '' });
  expect(summarize(null)).toEqual({ keys: [], running: false, docsKey: '' });
});
