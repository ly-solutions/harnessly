import { describe, expect, it } from 'vitest';
import {
  AUTO_WINDOW_MS,
  endsHidden,
  HIDE_TTL_MS,
  INTENT_TTL_MS,
  parseIntents,
  planIntents,
  requestOf,
  requestsOf,
  type IPaneIntent,
  type TIntentCommand,
} from '@/next/features/pane/intents';
import { placeRequest, type IPaneTabs } from '@/next/features/pane/pane-tabs';

const NOW = 1_760_000_000_000;

const intent = (
  id: string,
  command: TIntentCommand,
  at = NOW,
  appliedAt: number | null = null,
): IPaneIntent => ({
  id,
  command,
  createdAt: at,
  appliedAt,
  appliedOn: appliedAt === null ? null : 'desktop',
});

const open = (
  tab: string,
  target?: string,
  extra: { auto?: boolean; reload?: boolean } = {},
): TIntentCommand => ({
  kind: 'open',
  tab,
  ...(target === undefined ? {} : { target }),
  ...extra,
});

describe('parseIntents', () => {
  it('keeps well-formed intents, the runtime’s flags with them', () => {
    const body = {
      intents: [
        intent('a', open('design', 'landing', { auto: true })),
        {
          id: 'b',
          command: { kind: 'open', tab: 'files', auto: 'yes' },
          createdAt: NOW,
          appliedAt: null,
          appliedOn: null,
        },
        { id: 'c', command: { kind: 'exec' }, createdAt: NOW, appliedAt: null, appliedOn: null },
        'junk',
      ],
    };
    expect(parseIntents(body).map((x) => x.id)).toEqual(['a']);
    expect(parseIntents(null)).toEqual([]);
  });
});

describe('planIntents', () => {
  it('acts once per browser: what was settled never acts again, a closed tab stays closed', () => {
    const list = [intent('a', open('task', 'PROJ-1'))];
    const first = planIntents(list, [], NOW, { auto: true });
    expect(first?.apply.map((x) => x.id)).toEqual(['a']);
    expect(planIntents(list, first?.settled ?? [], NOW, { auto: true })).toBeNull();
  });

  it('waits for the person: an intent of hours ago still acts on the first look at the conversation', () => {
    const list = [intent('a', open('design', 'landing'), NOW - 5 * 60 * 60_000)];
    expect(planIntents(list, null, NOW, { auto: true })?.apply.map((x) => x.id)).toEqual(['a']);
  });

  it('a browser’s first look does not replay what another page already showed', () => {
    const list = [intent('a', open('task', 'PROJ-1'), NOW, NOW), intent('b', open('task', 'PROJ-2'))];
    const plan = planIntents(list, null, NOW, { auto: true });
    expect(plan?.apply.map((x) => x.id)).toEqual(['b']);
    expect(plan?.settled).toEqual(['a', 'b']);
  });

  it('forgets a day-old intent and opens the newest three of a burst, oldest first', () => {
    const list = [
      intent('old', open('task', 'PROJ-0'), NOW - INTENT_TTL_MS - 1),
      ...[1, 2, 3, 4, 5].map((n) => intent(`n${n}`, open('task', `PROJ-${n}`), NOW + n)),
    ];
    const plan = planIntents(list, [], NOW + 10, { auto: true });
    expect(plan?.apply.map((x) => x.id)).toEqual(['n3', 'n4', 'n5']);
    expect(plan?.settled).toHaveLength(6);
  });

  it('with auto-open off, what the runtime asked by itself is settled without acting; the agent’s own still acts', () => {
    const list = [
      intent('auto', open('design', 'landing', { auto: true })),
      intent('own', open('task', 'PROJ-1')),
    ];
    const plan = planIntents(list, [], NOW, { auto: false });
    expect(plan?.apply.map((x) => x.id)).toEqual(['own']);
    expect(plan?.settled).toEqual(['auto', 'own']);
  });

  it('a kind switched off is settled without acting; its reloads still reach an open tab', () => {
    const list = [
      intent('d', open('design', 'landing', { auto: true })),
      intent('a', open('artifacts', '/agents/docs/x', { auto: true })),
      intent('r', open('artifacts', '/agents/docs/y', { auto: true, reload: true })),
    ];
    const kinds = { design: true, artifacts: false, browser: true, files: true };
    const plan = planIntents(list, [], NOW, { auto: true, kinds });
    expect(plan?.apply.map((x) => x.id)).toEqual(['d', 'r']);
    expect(plan?.settled).toEqual(['d', 'a', 'r']);
  });

  it('holds qualifying app objects until the catalog arrives without holding the other intents', () => {
    const link = open('app-object', 'https://work.example.test/notes/note', { auto: true });
    const list = [
      intent('note', link),
      intent('old', link, NOW, NOW),
      intent('other', open('task', 'PROJ-1')),
    ];
    const first = planIntents(list, null, NOW, { auto: true, appCatalogPending: true });
    expect(first?.apply.map((x) => x.id)).toEqual(['other']);
    expect(first?.settled).toEqual(['old', 'other']);
    expect(planIntents(list, first!.settled, NOW, { auto: true })?.apply.map((x) => x.id)).toEqual(['note']);
    const kinds = { design: true, artifacts: false, browser: false, files: true };
    expect(planIntents(list, null, NOW, { auto: true, kinds, appCatalogPending: true })?.settled).toEqual([
      'note',
      'old',
      'other',
    ]);
  });

  it('the browser kind off holds even the agent’s own open of a stand: its card opens it on a click (HRN-1623)', () => {
    const list = [
      intent('ab', open('agent-browser', undefined, { auto: true })),
      intent('st', open('browser', 'https://s1.preview.example.com/admin')),
      intent('tk', open('task', 'PROJ-1')),
    ];
    const off = { design: true, artifacts: true, browser: false, files: true };
    expect(planIntents(list, [], NOW, { auto: true, kinds: off })?.apply.map((x) => x.id)).toEqual(['tk']);
    const on = { ...off, browser: true };
    expect(planIntents(list, [], NOW, { auto: true, kinds: on })?.apply.map((x) => x.id)).toEqual([
      'ab',
      'st',
      'tk',
    ]);
  });

  it('the runtime opens three tabs in ten minutes at most, one look or many; the agent’s own open is not counted', () => {
    const doc = (n: number) => open('artifacts', `/agents/docs/d${n}`, { auto: true });
    const earlier = [1, 2].map((n) => intent(`d${n}`, doc(n), NOW + n, NOW + n));
    const later = [3, 4, 5].map((n) => intent(`d${n}`, doc(n), NOW + n));
    const own = intent('own', open('task', 'PROJ-1'), NOW + 6);
    const plan = planIntents([...earlier, ...later, own], ['d1', 'd2'], NOW + 10, { auto: true });
    expect(plan?.apply.map((x) => x.id)).toEqual(['d5', 'own']);
    expect(plan?.settled).toEqual(['d3', 'd4', 'd5', 'own']);
    // Out of the window the budget is whole again.
    const after = intent('d9', doc(9), NOW + AUTO_WINDOW_MS + 100);
    const next = planIntents([...earlier, after], ['d1', 'd2'], NOW + AUTO_WINDOW_MS + 200, { auto: true });
    expect(next?.apply.map((x) => x.id)).toEqual(['d9']);
  });

  it('keeps the hub and settles generated HTML pages without opening them', () => {
    const pages = Array.from({ length: 10 }, (_, n) =>
      intent(String(n), open('browser', 'localhost:3000/page' + n + '.html?v=2', { auto: true })),
    );
    const list = [
      intent('hub', open('browser', 'localhost:3000/docs/')),
      ...pages,
      intent('file', open('files', '/work/other.html', { auto: true })),
    ];
    const plan = planIntents(list, [], NOW, { auto: true });
    expect(plan?.apply.map((item) => item.id)).toEqual(['hub']);
    expect(plan?.settled).toHaveLength(list.length);
  });

  it('reloads do not take the place of opens in a burst', () => {
    const list = [
      intent('o1', open('task', 'PROJ-1'), NOW + 1),
      intent('o2', open('task', 'PROJ-2'), NOW + 2),
      intent('o3', open('task', 'PROJ-3'), NOW + 3),
      intent('r', open('artifacts', '/agents/docs/x', { auto: true, reload: true }), NOW + 4),
    ];
    expect(planIntents(list, [], NOW + 5, { auto: true })?.apply.map((x) => x.id)).toEqual([
      'o1',
      'o2',
      'o3',
      'r',
    ]);
  });
});

describe('requestOf', () => {
  it('maps every kind of the prompt to a place of the new pane', () => {
    expect(requestOf({ kind: 'show' })).toEqual({ k: 'show', reload: false });
    expect(requestOf(open('overview'))).toEqual({ k: 'tools', reload: false });
    expect(requestOf(open('tools'))).toEqual({ k: 'tools', reload: false });
    expect(requestOf(open('browser', 'localhost:4400'))).toEqual({
      k: 'browser',
      target: 'localhost:4400',
      reload: false,
    });
    expect(requestOf(open('design', 'landing'))).toEqual({ k: 'design', target: 'landing', reload: false });
    expect(requestOf(open('design'))).toEqual({ k: 'design', target: null, reload: false });
    expect(requestOf(open('files', '/w/a.md'))).toEqual({ k: 'files', target: '/w/a.md', reload: false });
    expect(requestOf(open('plan'))).toEqual({ k: 'plan', reload: false });
    expect(requestOf(open('agent-browser'))).toEqual({ k: 'agent-browser', reload: false });
    expect(requestOf(open('subagents'))).toEqual({ k: 'subagent', reload: false });
    expect(requestOf(open('terminal'))).toEqual({ k: 'terminal', reload: false });
    expect(requestOf(open('side-chat'))).toEqual({ k: 'side', reload: false });
    for (const kind of ['changes', 'artifacts', 'gitlab', 'task', 'economics', 'peers', 'gallery', 'disk'])
      expect(requestOf(open(kind, 'x'))).toEqual({ k: 'legacy', kind, target: 'x', reload: false });
    expect(requestOf(open('artifacts', '/agents/docs/x', { reload: true }))).toEqual({
      k: 'legacy',
      kind: 'artifacts',
      target: '/agents/docs/x',
      reload: true,
    });
    expect(requestOf(open('nonsense'))).toBeNull();
  });
});

// only the agent's own `open` brings the pane out; what the runtime asked by itself waits behind.
describe('hide', () => {
  const plan = (list: IPaneIntent[]) => planIntents(list, [], NOW, { auto: true })?.apply ?? [];

  it('shuts the pane unless the agent asked for something after it', () => {
    expect(parseIntents({ intents: [intent('h', { kind: 'hide' })] })).toHaveLength(1);
    expect(
      endsHidden(plan([intent('a', open('files', '/w/a.md'), NOW - 2), intent('h', { kind: 'hide' })])),
    ).toBe(true);
    expect(endsHidden(plan([intent('h', { kind: 'hide' }, NOW - 2), intent('s', { kind: 'show' })]))).toBe(
      false,
    );
    expect(
      endsHidden(
        plan([intent('h', { kind: 'hide' }, NOW - 2), intent('q', open('files', '/w/a.md', { auto: true }))]),
      ),
    ).toBe(true);
    expect(endsHidden([])).toBe(false);
  });

  it('is dropped when no page took it soon', () => {
    expect(plan([intent('h', { kind: 'hide' }, NOW - HIDE_TTL_MS - 1)])).toEqual([]);
  });
});

describe('requestsOf', () => {
  it('splits what the agent asked from what the runtime asked by itself', () => {
    const got = requestsOf([
      intent('a', open('artifacts', '/agents/docs/plan')),
      intent('b', open('agent-browser', undefined, { auto: true })),
      intent('c', open('design', 'landing', { auto: true })),
      intent('d', open('artifacts', '/agents/docs/plan', { auto: true, reload: true })),
      intent('e', { kind: 'show' }),
      intent('f', open('nowhere')),
    ]);
    expect(got.asked).toEqual([
      { k: 'legacy', kind: 'artifacts', target: '/agents/docs/plan', reload: false },
      { k: 'show', reload: false },
    ]);
    expect(got.quiet).toEqual([
      { k: 'agent-browser', reload: false },
      { k: 'design', target: 'landing', reload: false },
      { k: 'legacy', kind: 'artifacts', target: '/agents/docs/plan', reload: true },
    ]);
  });

  // The person looks at a design with the pane shut beside it: a screenshot the agent opens must not take their room.
  it('while the person is on another screen, what the agent asked waits behind like the runtime’s own', () => {
    const got = requestsOf(
      [intent('a', open('files', '/tmp/shots/l4.png')), intent('b', { kind: 'show' })],
      true,
    );
    expect(got.asked).toEqual([]);
    expect(got.quiet).toEqual([
      { k: 'files', target: '/tmp/shots/l4.png', reload: false },
      { k: 'show', reload: false },
    ]);
    const kept: IPaneTabs = { tabs: [{ id: 'mine', kind: 'plan' }], active: 'mine', unread: [] };
    const placed = placeRequest(kept, got.quiet[0], {
      busy: true,
      cwd: '/home/me/work',
      nextId: () => 'shot',
    });
    expect(placed.next.active).toBe('mine');
    expect(placed.next.unread).toEqual(['shot']);
  });
});

it('applies an external browser intent only on a native desktop and keeps its URL', () => {
  const intent: IPaneIntent = {
    id: 'outside',
    command: { kind: 'open', tab: 'native-browser', target: 'https://example.com/a' },
    createdAt: 100,
    appliedAt: null,
    appliedOn: null,
  };
  expect(planIntents([intent], null, 100, { auto: true })).toBeNull();
  const native = planIntents([intent], null, 100, { auto: true, nativeBrowser: true });
  expect(native).toEqual({ apply: [intent], settled: ['outside'] });
  expect(requestOf(intent.command)).toEqual({
    k: 'agent-browser',
    nativeUrl: 'https://example.com/a',
    reload: false,
  });
});
