import { describe, expect, it } from 'vitest';
import { requestOf, type TIntentCommand } from '@/next/features/pane/intents';
import { placeRequest, type IPaneTabs, type IPlaced } from '@/next/features/pane/pane-tabs';

const empty: IPaneTabs = { tabs: [], active: '', unread: [] };

const ids = () => {
  let n = 0;
  return () => `t${++n}`;
};

const place = (state: IPaneTabs, command: TIntentCommand, busy = false, nextId = ids()): IPlaced => {
  const request = requestOf(command);
  if (!request) throw new Error('no request');
  return placeRequest(state, request, { busy, cwd: '/home/me/work/', nextId });
};

describe('placeRequest: an installed app’s tab', () => {
  it('opens the app’s view once; asking again brings it forward', () => {
    const first = place(empty, { kind: 'open', tab: 'app', target: 'acme.demo/main' });
    expect(first.next.tabs).toEqual([{ id: 't1', kind: 'app', app: 'acme.demo', view: 'main' }]);
    expect(first.show).toBe(true);
    const again = place(first.next, { kind: 'open', tab: 'app', target: 'acme.demo/main' });
    expect(again.next.tabs).toHaveLength(1);
    const other = place(first.next, { kind: 'open', tab: 'app', target: 'acme.demo/side' });
    expect(other.next.tabs).toHaveLength(2);
  });

  it('an app named without a view comes to the app’s tab that is open', () => {
    const first = place(empty, { kind: 'open', tab: 'app', target: 'acme.demo/main' });
    const again = place(first.next, { kind: 'open', tab: 'app', target: 'acme.demo' });
    expect(again.next.tabs).toHaveLength(1);
  });

  it('a target that is no app only brings the pane out', () => {
    for (const target of ['../x', 'Acme.Demo', 'acme']) {
      const placed = place(empty, { kind: 'open', tab: 'app', target });
      expect(placed.next.tabs).toEqual([]);
      expect(placed.show).toBe(true);
    }
  });
});

describe('placeRequest: a request becomes the pane’s state', () => {
  it('a design opens in the tab of designs, which comes forward; the pane comes out', () => {
    const placed = place(empty, { kind: 'open', tab: 'design', target: 'landing' });
    expect(placed.next).toEqual({
      tabs: [{ id: 't1', kind: 'designly', design: 'landing' }],
      active: 't1',
      unread: [],
    });
    expect(placed.show).toBe(true);
    const again = place(placed.next, { kind: 'open', tab: 'design', target: 'promo' });
    expect(again.next.tabs).toEqual([{ id: 't1', kind: 'designly', design: 'promo' }]);
  });

  it('a port opens in a browser tab; the same address again focuses it instead of a second one', () => {
    const first = place(empty, { kind: 'open', tab: 'browser', target: 'localhost:4400/app' });
    const tab = first.next.tabs[0];
    expect(tab.kind === 'browser' && tab.hist[0].text).toBe('localhost:4400/app');
    const other = place(
      { ...first.next, active: 'x' },
      { kind: 'open', tab: 'browser', target: 'localhost:4400/app' },
    );
    expect(other.next.tabs).toHaveLength(1);
    expect(other.next.active).toBe('t1');
  });

  it('keeps the active hub on agent opens of the same port, but allows clicks and other ports', () => {
    const hub = place(empty, { kind: 'open', tab: 'browser', target: 'localhost:3000/docs/' }).next;
    const ctx = { cwd: '/', busy: false, nextId: () => 'extra', fromAgent: true };
    const request = { k: 'browser', target: '127.0.0.1:3000/other.html', reload: false } as const;
    expect(placeRequest(hub, request, ctx).next).toBe(hub);
    expect(placeRequest(hub, { ...request, target: '3000' }, ctx).next).toBe(hub);
    expect(placeRequest(hub, request, { ...ctx, fromAgent: false }).next.tabs).toHaveLength(2);
    expect(placeRequest(hub, { ...request, target: '3001' }, ctx).next.tabs).toHaveLength(2);
  });

  it('the agent’s Chrome is one tab: asked again, it comes forward; a reload asks nothing', () => {
    const placed = place(empty, { kind: 'open', tab: 'agent-browser', auto: true });
    expect(placed.next).toEqual({ tabs: [{ id: 't1', kind: 'agent-browser' }], active: 't1', unread: [] });
    expect(placed.show).toBe(true);
    const again = place({ ...placed.next, active: '' }, { kind: 'open', tab: 'agent-browser' });
    expect(again.next.tabs).toHaveLength(1);
    expect(again.next.active).toBe('t1');
    expect(place(empty, { kind: 'open', tab: 'agent-browser', reload: true }).next).toEqual(empty);
  });

  it('a browser asked for with no page comes to the new tab that is there, not a second blank one', () => {
    const blank: IPaneTabs = {
      tabs: [{ id: 'b1', kind: 'browser', hist: [], hi: -1 }],
      active: '',
      unread: [],
    };
    const placed = place(blank, { kind: 'open', tab: 'browser' });
    expect(placed.next.tabs).toHaveLength(1);
    expect(placed.next.active).toBe('b1');
  });

  it('the subagents tile opens the list: a card put in focus earlier is let go', () => {
    const was: IPaneTabs = {
      tabs: [{ id: 't1', kind: 'subagent', focus: 'agent-1' }],
      active: '',
      unread: [],
    };
    const placed = place(was, { kind: 'open', tab: 'subagents' });
    expect(placed.next).toEqual({
      tabs: [{ id: 't1', kind: 'subagent', focus: null }],
      active: 't1',
      unread: [],
    });
    expect(placed.show).toBe(true);
  });

  it('a stand opens as a site in the browser', () => {
    const placed = place(empty, {
      kind: 'open',
      tab: 'browser',
      target: 'https://stand-2.preview.example.org/admin',
    });
    const tab = placed.next.tabs[0];
    expect(tab.kind === 'browser' && tab.hist[0].target).toEqual({
      kind: 'url',
      origin: 'https://stand-2.preview.example.org',
    });
  });

  it('while the person is busy in a tab, what comes goes behind it with a dot', () => {
    const busy: IPaneTabs = { tabs: [{ id: 'mine', kind: 'plan' }], active: 'mine', unread: [] };
    const placed = place(busy, { kind: 'open', tab: 'design', target: 'landing' }, true);
    expect(placed.next.active).toBe('mine');
    expect(placed.next.unread).toEqual(['t1']);
  });

  it('a file outside the chat’s folder opens in the pane’s own view, a handed-over zip or a text file alike', () => {
    const zip = place(empty, { kind: 'open', tab: 'files', target: '/tmp/report.zip' });
    expect(zip.next.tabs).toEqual([{ id: 't1', kind: 'files', path: '/tmp/report.zip', file: true }]);
    expect(zip.effect).toBeNull();
    const page = place(empty, { kind: 'open', tab: 'files', target: '/tmp/site/index.html' });
    expect(page.next.tabs).toEqual([{ id: 't1', kind: 'files', path: '/tmp/site/index.html', file: true }]);
    expect(page.effect).toBeNull();
  });

  it('a file of the chat’s folder opens in the pane’s files tab; a folder outside it there too, on the machine', () => {
    const inside = place(empty, { kind: 'open', tab: 'files', target: '/home/me/work/docs/plan.md' });
    expect(inside.next.tabs).toEqual([{ id: 't1', kind: 'files', path: 'docs/plan.md', file: true }]);
    const folder = place(empty, { kind: 'open', tab: 'files', target: '/home/me/work/src' });
    expect(folder.next.tabs).toEqual([{ id: 't1', kind: 'files', path: 'src', file: false }]);
    const outside = place(empty, { kind: 'open', tab: 'files', target: '/etc/nginx' });
    expect(outside.next.tabs).toEqual([{ id: 't1', kind: 'files', path: '/etc/nginx', file: false }]);
    expect(outside.effect).toBeNull();
    // «Диск» asked for is «Файлы» on the machine.
    const disk = place(empty, { kind: 'open', tab: 'disk' });
    expect(disk.next.tabs).toEqual([{ id: 't1', kind: 'files', path: '/', file: false }]);
    expect(disk.effect).toBeNull();
  });

  it('documents, boards, merge requests, tasks and changes are Legacy’s tabs, behind when busy', () => {
    for (const tab of ['artifacts', 'gitlab', 'task', 'changes'])
      expect(place(empty, { kind: 'open', tab, target: 'x' }, true).effect).toEqual({
        k: 'legacy',
        kind: tab,
        target: 'x',
        background: true,
        reload: false,
      });
  });

  it('the plan and the subagents have one tab each', () => {
    const plan = place(empty, { kind: 'open', tab: 'plan' });
    const twice = place(plan.next, { kind: 'open', tab: 'plan' });
    expect(twice.next.tabs).toHaveLength(1);
    const subs = place(twice.next, { kind: 'open', tab: 'subagents' });
    expect(subs.next.tabs.map((x) => x.kind)).toEqual(['plan', 'subagent']);
  });

  it('the terminal and the side chat are effects, not tabs of the pane', () => {
    expect(place(empty, { kind: 'open', tab: 'terminal' })).toEqual({
      next: empty,
      effect: { k: 'terminal' },
      show: false,
    });
    expect(place(empty, { kind: 'open', tab: 'side-chat' }).effect).toEqual({ k: 'side' });
  });

  it('a reload touches only a tab that is there and does not bring the pane out', () => {
    const page = place(empty, { kind: 'open', tab: 'browser', target: 'localhost:4400' }).next;
    const reloaded = place(page, { kind: 'open', tab: 'browser', target: 'localhost:4400', reload: true });
    const tab = reloaded.next.tabs[0];
    expect(tab.kind === 'browser' && tab.reload).toBe(1);
    expect(reloaded.show).toBe(false);
    expect(place(empty, { kind: 'open', tab: 'browser', target: 'localhost:5000', reload: true })).toEqual({
      next: empty,
      effect: null,
      show: false,
    });
    expect(place(empty, { kind: 'open', tab: 'artifacts', target: '/agents/docs/x', reload: true })).toEqual({
      next: empty,
      effect: { k: 'legacy', kind: 'artifacts', target: '/agents/docs/x', background: false, reload: true },
      show: false,
    });
  });

  it('show brings the pane out and changes no tab', () => {
    expect(place(empty, { kind: 'show' })).toEqual({ next: empty, effect: null, show: true });
  });
});
