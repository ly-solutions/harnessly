import { describe, expect, it } from 'vitest';
import type { ITweak } from '@/next/features/designly/page-bridge';
import { readSiteComment, threadsOf, type ISiteComment } from '@/next/features/designly/panel/api';
import { keptValues, toApply } from '@/next/features/designly/panel/use-site-props';
import { findPages, litName } from '@/next/features/designly/panel/pages-tab';
import {
  fitTweak,
  rangeStep,
  stepOption,
  tweakChanged,
  tweakKind,
  TWEAK_KIND,
} from '@/next/features/designly/tweaks';

const tweak = (over: Partial<ITweak>): ITweak => ({
  name: 'x',
  label: 'X',
  section: '',
  editor: 'enum',
  value: null,
  def: null,
  options: [],
  min: null,
  max: null,
  step: null,
  ...over,
});

const opts = (...v: string[]) => v.map((value) => ({ value, text: value }));

const comment = (over: Partial<ISiteComment>): ISiteComment => ({
  ...(readSiteComment({ id: 'c' }) as ISiteComment),
  ...over,
});

describe('the design panel (HRN-1764)', () => {
  it('puts the comments into threads, the newest first, replies under their first comment', () => {
    const list = [
      comment({ id: 'a', at: '2026-11-01T10:00:00Z' }),
      comment({ id: 'b', at: '2026-11-02T10:00:00Z' }),
      comment({ id: 'r1', parent: 'a', at: '2026-11-03T10:00:00Z' }),
      comment({ id: 'lost', parent: 'gone' }),
    ];
    const th = threadsOf(list);
    expect(th.map((t) => t.root.id)).toEqual(['b', 'a']);
    expect(th[1].replies.map((r) => r.id)).toEqual(['r1']);
  });

  it('reads a comment answered by the runtime, dropping what is not one', () => {
    expect(readSiteComment({})).toBeNull();
    const c = readSiteComment({
      id: 'x',
      reactions: [{ e: '👍', n: 2, mine: true, names: ['A', 'B'] }],
      agent: true,
    });
    expect(c?.reactions[0]).toEqual({ e: '👍', n: 2, mine: true, names: ['A', 'B'] });
    expect(c?.agent).toBe(true);
  });

  it('keeps for everybody only what stands away from the board', () => {
    const controls = [
      tweak({ name: 'theme', value: 'dark', def: 'light', options: opts('light', 'dark') }),
      tweak({ name: 'period', value: '7', def: '7', options: opts('7', '30') }),
    ];
    expect(keptValues(controls)).toEqual({ theme: 'dark' });
    expect(tweakChanged(controls[0])).toBe(true);
    // Kept values the page does not stand at go to it; a name not kept goes back to the board's own.
    const page = [
      tweak({ name: 'theme', value: 'light', def: 'light', options: opts('light', 'dark') }),
      tweak({ name: 'period', value: '30', def: '7', options: opts('7', '30') }),
      tweak({ name: 'bad', value: 'a', def: 'a', options: opts('a', 'b') }),
    ];
    expect(toApply(page, { theme: 'dark', bad: 'zzz' })).toEqual([{ name: 'theme', value: 'dark' }]);
  });

  it('puts a kept value on once a load, leaves what others set, and takes a dropped one back', () => {
    const applied = new Map<string, string>();
    const gap = tweak({ name: 'gap', editor: 'range', value: 12, def: 12, min: 0, max: 48 });
    expect(toApply([gap], { gap: 20 }, applied)).toEqual([{ name: 'gap', value: 20 }]);
    // The agent's own value after that stays.
    expect(toApply([{ ...gap, value: 30 }], { gap: 20 }, applied)).toEqual([]);
    expect(toApply([{ ...gap, value: 20 }], {}, applied)).toEqual([{ name: 'gap', value: 12 }]);
    expect(toApply([gap], { gap: '24' })).toEqual([{ name: 'gap', value: 24 }]);
  });

  it('reads numbers as numbers', () => {
    const range = tweak({ editor: 'range', value: 12, min: 0, max: 48 });
    expect(tweakKind(range)).toBe(TWEAK_KIND.range);
    expect(rangeStep(range)).toBe(1);
    expect(rangeStep(tweak({ editor: 'range', value: 0.5, min: 0, max: 1 }))).toBe(0.01);
    expect(fitTweak(tweak({ value: '7', options: opts('7', '30') }), 30)).toBe('30');
    expect(fitTweak(range, 'x')).toBeNull();
  });

  it('draws a scenario as steps and goes round them', () => {
    const steps = tweak({ editor: 'steps', value: 'c', options: opts('a', 'b', 'c') });
    expect(tweakKind(steps)).toBe(TWEAK_KIND.step);
    expect(stepOption(steps, 1).value).toBe('a');
    expect(stepOption(steps, -1).value).toBe('b');
  });

  it('finds the pages by every word of the search', () => {
    const pages = [
      { path: 'Home.dc.html', name: 'Главная' },
      { path: 'Pay.dc.html', name: 'Оплата — телефон' },
    ];
    expect(findPages(pages, 'опл тел').map((p) => p.path)).toEqual(['Pay.dc.html']);
    expect(findPages(pages, '')).toHaveLength(2);
    // The words found are lit in the name, any case.
    const lit = litName('Оплата по телефону', 'опл тел');
    expect(
      lit.filter((n) => typeof n === 'object' && n !== null && 'type' in n && n.type === 'mark'),
    ).toHaveLength(2);
    expect(litName('Оплата', '')).toEqual(['Оплата']);
  });
});

describe('a state list over a short popover', () => {
  it('opens under its button, above it when the window has no room below, and stays inside', async () => {
    const { listPlace } = await import('@/next/features/designly/panel/settings-tab');
    const view = { w: 800, h: 600 };
    const below = listPlace({ left: 600, right: 700, top: 100, bottom: 130 }, { w: 200, h: 240 }, view);
    expect(below).toEqual({ left: 500, top: 134, maxH: 240 });
    const above = listPlace({ left: 600, right: 700, top: 500, bottom: 530 }, { w: 200, h: 240 }, view);
    expect(above.top).toBe(500 - 4 - 240);
    const edge = listPlace({ left: 0, right: 40, top: 100, bottom: 130 }, { w: 200, h: 100 }, view);
    expect(edge.left).toBe(8);
  });
});
