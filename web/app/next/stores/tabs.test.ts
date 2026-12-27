// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  activateTab,
  activeTab,
  closeOtherTabs,
  closeKeyClosesWindow,
  closeRightTabs,
  closeTab,
  createTab,
  dedupeTabs,
  HOME_PATH,
  initTabs,
  mergeTabs,
  moveTab,
  navigateTab,
  nthTab,
  openTab,
  OPEN,
  parseSaved,
  parseWindow,
  planOpen,
  patchTab,
  resetTabs,
  serialize,
  serializeWindow,
  startTabs,
  stepTab,
  tabs,
  tabsSnapshot,
  TABS_KEY,
  useTabState,
  useTabTitle,
  WINDOW_KEY,
  withWindow,
  type ITabsState,
} from '@/next/stores/tabs';

const state = (...paths: string[]): ITabsState => {
  const list = paths.map((path, i) => createTab(path, `t${i + 1}`));
  return { tabs: list, active: list[0].id };
};
const paths = (s: ITabsState) => s.tabs.map((tab) => tab.path);

describe('tabs: open and navigate', () => {
  it('opens a tab right after the active one and switches to it', () => {
    const s = openTab(activateTab(state('/', '/c/tab-a', '/settings'), 't2'), '/designly', { id: 'n' });
    expect(paths(s)).toEqual(['/', '/c/tab-a', '/designly', '/settings']);
    expect(s.active).toBe('n');
  });

  it('opens «+» at the end, and a ⌘-click behind the active tab', () => {
    const end = openTab(state('/c/tab-a', '/c/tab-b'), '/', { at: 'end', id: 'n' });
    expect(paths(end)).toEqual(['/c/tab-a', '/c/tab-b', '/']);
    const behind = openTab(state('/c/tab-a', '/c/tab-b'), '/c/tab-c', { background: true });
    expect(paths(behind)).toEqual(['/c/tab-a', '/c/tab-c', '/c/tab-b']);
    expect(behind.active).toBe('t1');
  });

  it('navigates the active tab only, and a new place starts with no title and no scroll', () => {
    const s0 = patchTab(state('/c/tab-a', '/settings'), 't1', { title: 'A', scroll: { '.hx-feed': 300 } });
    const s = navigateTab(s0, '/designly/afisha');
    expect(paths(s)).toEqual(['/designly/afisha', '/settings']);
    expect(activeTab(s)).toMatchObject({ title: null, scroll: null });
    expect(navigateTab(s, '/designly/afisha')).toBe(s);
  });

  it('an accepted invitation leaves no token in the tab path or in what is kept', () => {
    const s = navigateTab(state('/designly/invite/tok_12345678'), '/designly/p1');
    expect(paths(s)).toEqual(['/designly/p1']);
    expect(serialize(s)).not.toContain('tok_12345678');
  });
});

describe('tabs: a design edited with its chat is one tab', () => {
  it("the design taken into editing absorbs the chat's own tab and stays where the person is", () => {
    const s0 = activateTab(state('/c/tab-a', '/designly/afisha?page=p.dc.html'), 't2');
    const s = navigateTab(s0, '/designly/afisha?chat=tab-a&edit=1&page=p.dc.html');
    expect(paths(s)).toEqual(['/designly/afisha?chat=tab-a&edit=1&page=p.dc.html']);
    expect(s.active).toBe('t2');
  });

  it('the chat opened from a menu is the tab of the design with it', () => {
    const s0 = state('/', '/designly/afisha?chat=tab-a&edit=1');
    const plan = planOpen(s0, '/c/tab-a');
    expect(plan.did).toBe(OPEN.focus);
    expect(plan.state.tabs).toHaveLength(2);
    expect(plan.state.active).toBe('t2');
  });

  it('a design only looked at stays a tab of its own beside its chat', () => {
    const s = navigateTab(state('/c/tab-a'), '/designly/afisha?chat=tab-a');
    expect(s.tabs).toHaveLength(1);
    const kept = openTab(state('/c/tab-a'), '/designly/afisha', { id: 'n' });
    expect(kept.tabs).toHaveLength(2);
  });
});

describe('tabs: ⌘W', () => {
  it('closes the chats one by one, then the start page lets the window go', () => {
    let s = activateTab(state('/c/a', '/c/b', '/c/c'), 't2');
    const seen: string[][] = [];
    while (!closeKeyClosesWindow(s)) {
      s = closeTab(s, s.active);
      seen.push(paths(s));
    }
    expect(seen).toEqual([['/c/a', '/c/c'], ['/c/a'], [HOME_PATH]]);
  });

  it('keeps the window while a lone tab still shows something', () => {
    expect(closeKeyClosesWindow(state('/c/a'))).toBe(false);
    expect(closeKeyClosesWindow(state(HOME_PATH, '/c/a'))).toBe(false);
    expect(closeKeyClosesWindow(state(HOME_PATH))).toBe(true);
  });
});

describe('tabs: opening from a menu', () => {
  it('switches to the tab that already has the place', () => {
    const plan = planOpen(state('/designly/afisha', '/c/tab-a', '/settings'), '/c/tab-a');
    expect(plan.did).toBe(OPEN.focus);
    expect(plan.state.active).toBe('t2');
    expect(paths(plan.state)).toEqual(['/designly/afisha', '/c/tab-a', '/settings']);
  });

  it('opens a new place as a new active tab right after the current one, and never replaces it', () => {
    const plan = planOpen(activateTab(state('/designly/afisha', '/settings'), 't1'), '/c/tab-a', { id: 'n' });
    expect(plan.did).toBe(OPEN.create);
    expect(paths(plan.state)).toEqual(['/designly/afisha', '/c/tab-a', '/settings']);
    expect(plan.state.active).toBe('n');
  });

  it('keeps the active tab for a background open, and changes nothing for the place already on view', () => {
    const behind = planOpen(state('/a', '/b'), '/c', { background: true });
    expect(paths(behind.state)).toEqual(['/a', '/c', '/b']);
    expect(behind.state.active).toBe('t1');
    const known = planOpen(state('/a', '/b'), '/b', { background: true });
    expect(known.did).toBe(OPEN.keep);
    expect(known.state.active).toBe('t1');
    const same = state('/a', '/b');
    expect(planOpen(same, '/a').state).toBe(same);
  });

  it('opening a chat from a design tab leaves the design tab as it was', () => {
    const s = patchTab(state('/designly/afisha'), 't1', { title: 'Афиша', view: { pane: 1 } });
    const plan = planOpen(s, '/c/tab-a');
    expect(plan.state.tabs[0]).toBe(s.tabs[0]);
    expect(plan.state.tabs).toHaveLength(2);
  });
});

describe('tabs: close', () => {
  it('hands the active tab over to the right neighbour, at the end to the left one', () => {
    const middle = closeTab(activateTab(state('/a', '/b', '/c'), 't2'), 't2');
    expect(paths(middle)).toEqual(['/a', '/c']);
    expect(middle.active).toBe('t3');
    const last = closeTab(activateTab(state('/a', '/b', '/c'), 't3'), 't3');
    expect(last.active).toBe('t2');
  });

  it('closing a background tab keeps the active one', () => {
    const s = closeTab(state('/a', '/b'), 't2');
    expect(s.active).toBe('t1');
    expect(paths(s)).toEqual(['/a']);
  });

  it('closing the last tab leaves a home tab', () => {
    const s = closeTab(state('/c/tab-a'), 't1');
    expect(paths(s)).toEqual([HOME_PATH]);
    expect(s.active).toBe(s.tabs[0].id);
  });

  it('closes the others', () => {
    expect(paths(closeOtherTabs(state('/a', '/b', '/c'), 't2'))).toEqual(['/b']);
  });

  it('closes the tabs to the right, and the active one among them hands over to the one kept', () => {
    const three = state('/a', '/b', '/c');
    expect(paths(closeRightTabs(three, 't1'))).toEqual(['/a']);
    expect(closeRightTabs(three, 't1').active).toBe('t1');
    expect(closeRightTabs(activateTab(three, 't2'), 't3').tabs).toHaveLength(3);
    const kept = closeRightTabs(activateTab(three, 't1'), 't2');
    expect(paths(kept)).toEqual(['/a', '/b']);
    expect(kept.active).toBe('t1');
    expect(closeRightTabs(three, 'nope')).toBe(three);
  });
});

describe('tabs: reorder and switch', () => {
  it('moves a tab to another place, clamped to the strip', () => {
    expect(paths(moveTab(state('/a', '/b', '/c'), 't1', 2))).toEqual(['/b', '/c', '/a']);
    expect(paths(moveTab(state('/a', '/b', '/c'), 't3', -4))).toEqual(['/c', '/a', '/b']);
    const s = state('/a');
    expect(moveTab(s, 't1', 0)).toBe(s);
  });

  it('steps round the ends and picks by number, 9 the last one', () => {
    const s = state('/a', '/b', '/c');
    expect(stepTab(s, -1).active).toBe('t3');
    expect(stepTab(activateTab(s, 't3'), 1).active).toBe('t1');
    expect(nthTab(s, 2).active).toBe('t2');
    expect(nthTab(s, 9).active).toBe('t3');
    expect(nthTab(s, 5)).toBe(s);
  });
});

describe('tabs: restore', () => {
  it('restores chat tabs beyond the recent page limit, including the active chat', () => {
    const open = state(
      '/c/first',
      '/designly/board?chat=second&edit=1',
      ...Array.from({ length: 41 }, (_, i) => '/c/chat-' + i),
    );
    expect(parseSaved(serialize(open))).toEqual(open);
  });

  const saved = activateTab(state('/c/tab-a', '/designly/afisha'), 't2');

  it('keeps the kept tabs when the address is the active one', () => {
    expect(initTabs(saved, '/designly/afisha')).toEqual({ state: saved, go: null });
  });

  it('a bare / goes back to the active tab, unless asked not to', () => {
    expect(initTabs(saved, HOME_PATH).go).toBe('/designly/afisha');
    const plain = initTabs(saved, HOME_PATH, false);
    expect(plain.go).toBeNull();
    expect(activeTab(plain.state).path).toBe(HOME_PATH);
  });

  it('an address another tab has switches to it; a new one opens a tab', () => {
    expect(initTabs(saved, '/c/tab-a').state.active).toBe('t1');
    const fresh = initTabs(saved, '/settings');
    expect(paths(fresh.state)).toEqual(['/c/tab-a', '/designly/afisha', '/settings']);
    expect(activeTab(fresh.state).path).toBe('/settings');
  });

  it('nothing kept: one tab of the address', () => {
    const { state: s } = initTabs(null, '/c/tab-a');
    expect(paths(s)).toEqual(['/c/tab-a']);
  });
});

describe('tabs: persist', () => {
  it('round-trips through its JSON and refuses what is not its own', () => {
    const s = patchTab(state('/c/tab-a', '/'), 't1', {
      title: 'A',
      view: { 'site:x:tab': 'p1' },
      scroll: { '.feed': 240 },
    });
    // The shared list has the tabs without what is a window's own; the window's part brings it back.
    const shared = parseSaved(serialize(s));
    expect(shared).toEqual(patchTab(s, 't1', { view: null, scroll: null }));
    expect(withWindow(shared, parseWindow(serializeWindow(s)))).toEqual(s);
    expect(parseWindow('not json')).toBeNull();
    expect(parseSaved(null)).toBeNull();
    expect(parseSaved('not json')).toBeNull();
    expect(parseSaved(JSON.stringify({ v: 99, tabs: [] }))).toBeNull();
    expect(
      parseSaved(JSON.stringify({ v: 1, tabs: [{ id: 1 }, { id: 'a', path: '/x' }], active: 'zz' })),
    ).toEqual({
      tabs: [{ id: 'a', path: '/x', title: null, scroll: null, view: null, leftAt: null }],
      active: 'a',
    });
  });

  describe('the store', () => {
    beforeEach(() => {
      vi.useFakeTimers();
      localStorage.clear();
      resetTabs();
    });
    afterEach(() => {
      resetTabs();
      vi.useRealTimers();
    });

    it('keeps the chat on a direct settings link and updates a single settings tab', () => {
      startTabs('/c/tab-a', true);
      tabs.navigate('/settings/models', true);
      tabs.navigate('/settings/claude', true);
      expect(paths(tabsSnapshot())).toEqual(['/c/tab-a', '/settings/claude']);
      const settings = tabsSnapshot().active;
      tabs.close(settings);
      expect(activeTab(tabsSnapshot()).path).toBe('/c/tab-a');
    });

    it('writes a moment after a change and comes back after a reload', () => {
      expect(startTabs('/c/tab-a', true)).toBeNull();
      tabs.open('/designly/afisha');
      tabs.patch(tabsSnapshot().active, { title: 'Afisha' });
      expect(localStorage.getItem(TABS_KEY)).toBeNull();
      vi.advanceTimersByTime(400);
      expect(parseSaved(localStorage.getItem(TABS_KEY))?.tabs.map((tab) => tab.path)).toEqual([
        '/c/tab-a',
        '/designly/afisha',
      ]);

      resetTabs();
      expect(startTabs(HOME_PATH, true)).toBe('/designly/afisha');
      expect(activeTab(tabsSnapshot()).title).toBe('Afisha');
      // Started once: a second start changes nothing.
      expect(startTabs('/settings', true)).toBeNull();
      expect(tabsSnapshot().tabs).toHaveLength(2);
    });

    /** Another window's write, as the browser tells this one. */
    const fromOtherWindow = (next: ITabsState) => {
      const value = serialize(next);
      localStorage.setItem(TABS_KEY, value);
      act(() => {
        window.dispatchEvent(new StorageEvent('storage', { key: TABS_KEY, newValue: value }));
      });
    };

    it('a tab opened in another window appears here, and this window keeps its own active tab', () => {
      sessionStorage.clear();
      startTabs('/c/tab-a', true);
      tabs.open('/c/tab-b');
      vi.advanceTimersByTime(400);
      const mine = tabsSnapshot();
      const theirs = openTab(parseSaved(localStorage.getItem(TABS_KEY))!, '/designly/afisha', {
        id: 'other',
      });
      fromOtherWindow(theirs);
      expect(paths(tabsSnapshot())).toEqual(['/c/tab-a', '/c/tab-b', '/designly/afisha']);
      expect(tabsSnapshot().active).toBe(mine.active);
      // A change here is written with the other window's tab in it.
      tabs.open('/settings', { at: 'end' });
      vi.advanceTimersByTime(400);
      expect(parseSaved(localStorage.getItem(TABS_KEY))?.tabs.map((tab) => tab.path)).toEqual([
        '/c/tab-a',
        '/c/tab-b',
        '/designly/afisha',
        '/settings',
      ]);
    });

    it('a tab closed in another window goes here; one opened here meanwhile stays', () => {
      sessionStorage.clear();
      startTabs('/c/tab-a', true);
      tabs.open('/c/tab-b', { background: true });
      vi.advanceTimersByTime(400);
      const written = parseSaved(localStorage.getItem(TABS_KEY))!;
      // Opened here and not written yet when the other window's write comes.
      tabs.open('/c/tab-c', { background: true, at: 'end' });
      fromOtherWindow(closeTab(written, written.tabs[1].id));
      expect(paths(tabsSnapshot())).toEqual(['/c/tab-a', '/c/tab-c']);
    });

    it('a merge that brought nothing of this window is not written back', () => {
      sessionStorage.clear();
      startTabs('/c/tab-a', true);
      vi.advanceTimersByTime(400);
      const theirs = openTab(tabsSnapshot(), '/c/tab-b', { id: 'other' });
      fromOtherWindow(theirs);
      const stored = localStorage.getItem(TABS_KEY);
      vi.advanceTimersByTime(400);
      expect(localStorage.getItem(TABS_KEY)).toBe(stored);
    });

    it('scroll, view state and the active tab are of the window itself and come back after its reload', () => {
      sessionStorage.clear();
      startTabs('/c/tab-a', true);
      tabs.open('/c/tab-b', { background: true });
      const here = tabsSnapshot().active;
      tabs.patch(here, { scroll: { '.feed': 120 }, view: { k: 1 } });
      vi.advanceTimersByTime(400);
      expect(localStorage.getItem(TABS_KEY)).not.toContain('.feed');
      expect(sessionStorage.getItem(WINDOW_KEY)).toContain('.feed');
      // Another window made its own tab active in the shared list.
      const shared = parseSaved(localStorage.getItem(TABS_KEY))!;
      localStorage.setItem(TABS_KEY, serialize(activateTab(shared, shared.tabs[1].id)));
      resetTabs();
      startTabs('/c/tab-a', true);
      expect(tabsSnapshot().active).toBe(here);
      expect(activeTab(tabsSnapshot())).toMatchObject({ scroll: { '.feed': 120 }, view: { k: 1 } });
    });

    it('closing every tab leaves home, and the order is kept', () => {
      startTabs('/a', true);
      tabs.open('/b', { at: 'end' });
      tabs.move(tabsSnapshot().active, 0);
      expect(paths(tabsSnapshot())).toEqual(['/b', '/a']);
      for (const tab of [...tabsSnapshot().tabs]) tabs.close(tab.id);
      expect(paths(tabsSnapshot())).toEqual([HOME_PATH]);
    });

    it('a delayed view write stays on its original tab and is ignored after it closes', () => {
      startTabs('/c/tab-a', true);
      const a = tabsSnapshot().active;
      const { result, unmount } = renderHook(() => useTabState('selection', ''));
      const save = result.current[1];
      act(() => tabs.open('/c/tab-b'));
      act(() => save('a'));
      expect(tabsSnapshot().tabs[0].view).toEqual({ selection: 'a' });
      expect(activeTab(tabsSnapshot()).view).toBeNull();
      act(() => tabs.close(a));
      act(() => save('late'));
      expect(activeTab(tabsSnapshot()).view).toBeNull();
      unmount();
    });

    it('names the tab that takes the path after the title came', () => {
      startTabs(HOME_PATH, true);
      const { unmount } = renderHook(() => useTabTitle('/designly/afisha', 'Афиша'));
      expect(activeTab(tabsSnapshot()).title).toBeNull();
      act(() => tabs.navigate('/designly/afisha'));
      expect(activeTab(tabsSnapshot()).title).toBe('Афиша');
      unmount();
    });
  });
});

describe('tabs: two windows', () => {
  it('takes what the other window opened, renamed and closed, against the list last seen', () => {
    const base = state('/a', '/b', '/c');
    const mine = openTab(base, '/mine', { id: 'm', background: true, at: 'end' });
    const theirs = closeTab(
      patchTab(openTab(base, '/theirs', { id: 'x', background: true }), 't2', { title: 'B', path: '/b?x=1' }),
      't3',
    );
    const merged = mergeTabs(mine, base, theirs);
    expect(merged.tabs.map((tab) => tab.id)).toEqual(['t1', 'x', 't2', 'm']);
    expect(merged.tabs.find((tab) => tab.id === 't2')).toMatchObject({ title: 'B', path: '/b?x=1' });
    expect(merged.active).toBe('t1');
  });

  it('keeps the tab on screen here as it is, even when the other window closed or moved it', () => {
    const base = state('/a', '/b');
    const mine = patchTab(base, 't1', { path: '/a?here=1' });
    expect(mergeTabs(mine, base, closeTab(base, 't1')).tabs.map((tab) => tab.path)).toEqual([
      '/a?here=1',
      '/b',
    ]);
  });

  it('shares an active chat rename without adopting a different place or losing local state', () => {
    const base = patchTab(state('/c/tab-a', '/c/tab-b'), 't1', { title: 'Old' });
    const mine = patchTab(base, 't1', { scroll: { '.feed': 40 } });
    const renamed = patchTab(base, 't1', { title: 'New' });
    expect(activeTab(mergeTabs(mine, base, renamed))).toMatchObject({
      title: 'New',
      path: '/c/tab-a',
      scroll: { '.feed': 40 },
    });
    const moved = patchTab(renamed, 't1', { path: '/c/tab-c' });
    expect(activeTab(mergeTabs(mine, base, moved))).toMatchObject({ title: 'Old', path: '/c/tab-a' });
  });

  it('keeps an unwritten background rename across an unrelated remote write', () => {
    const base = patchTab(state('/c/tab-a', '/c/tab-b'), 't2', { title: 'Old' });
    const mine = patchTab(base, 't2', { title: 'New' });
    const theirs = openTab(base, '/settings', { id: 't3', at: 'end' });
    const merged = mergeTabs(mine, base, theirs);
    expect(merged.tabs[1].title).toBe('New');
    expect(merged.tabs[2].path).toBe('/settings');
  });

  it('a write that says nothing new leaves the list as it is', () => {
    const base = state('/a', '/b');
    expect(mergeTabs(base, base, activateTab(base, 't2'))).toBe(base);
  });

  it('does not bring back a tab closed here and not written yet', () => {
    const base = state('/a', '/b');
    expect(mergeTabs(closeTab(base, 't2'), base, base).tabs.map((tab) => tab.id)).toEqual(['t1']);
  });
});

describe('tabs: one tab per place', () => {
  it('opening a chat that is open in a tab (any spelling) switches to it', () => {
    const s = state('/designly', '/c/tab-a', '/settings');
    for (const path of ['/c/tab-a/', '/c/tab-a?pane=1', '/c/tab-a#x']) {
      const plan = planOpen(s, path);
      expect(plan.did).toBe(OPEN.focus);
      expect(plan.state.active).toBe('t2');
      expect(plan.state.tabs).toHaveLength(3);
    }
  });

  it('the same design is one tab, another board shows as asked; another chat is another tab', () => {
    const s = state('/c/x', '/designly/afisha?page=1');
    const plan = planOpen(s, '/design/afisha?page=2');
    expect(plan.did).toBe(OPEN.focus);
    expect(plan.state.tabs[1].path).toBe('/design/afisha?page=2');
    expect(plan.state.tabs).toHaveLength(2);
    const withChat = planOpen(s, '/designly/afisha?chat=tab-a', { id: 'n' });
    expect(withChat.did).toBe(OPEN.create);
    expect(planOpen(withChat.state, '/designly/afisha?chat=tab-a&page=3').did).toBe(OPEN.keep);
  });

  it('resumes the open settings subsection from the profile menu', () => {
    const plan = planOpen(state('/c/tab-a', '/settings/claude'), '/settings');
    expect(plan.did).toBe(OPEN.focus);
    expect(activeTab(plan.state).path).toBe('/settings/claude');
  });

  it('settings sections share a tab', () => {
    const plan = planOpen(state('/', '/settings/general'), '/settings/claude');
    expect(plan.did).toBe(OPEN.focus);
    expect(plan.state.tabs.map((tab) => tab.path)).toEqual(['/', '/settings/claude']);
  });

  it('navigating to a place open in another tab switches to it and leaves the active tab as it was', () => {
    const s0 = patchTab(state('/c/tab-a', '/c/tab-b'), 't1', { title: 'A', scroll: { '.hx-feed': 5 } });
    const s = navigateTab(s0, '/c/tab-b/');
    expect(s.active).toBe('t2');
    expect(s.tabs[0]).toBe(s0.tabs[0]);
    expect(s.tabs[1].path).toBe('/c/tab-b/');
    expect(s.tabs).toHaveLength(2);
  });

  it('navigating inside the same place keeps the tab, its title and its scroll', () => {
    const s0 = patchTab(state('/designly/afisha', '/settings'), 't1', {
      title: 'Афиша',
      scroll: { '.hx-dl': 9 },
    });
    const s = navigateTab(s0, '/designly/afisha?board=2');
    expect(s.tabs).toHaveLength(2);
    expect(activeTab(s)).toMatchObject({
      path: '/designly/afisha?board=2',
      title: 'Афиша',
      scroll: { '.hx-dl': 9 },
    });
  });

  it('collapses duplicates on load, keeping the first; the active twin hands over to it', () => {
    const list = ['/c/tab-a', '/settings/general', '/c/tab-a/', '/settings/claude', '/designly'].map(
      (path, i) => createTab(path, `t${i + 1}`),
    );
    const out = dedupeTabs({ tabs: list, active: 't3' });
    expect(out.tabs.map((tab) => tab.id)).toEqual(['t1', 't2', 't5']);
    expect(out.active).toBe('t1');
    const parsed = parseSaved(JSON.stringify({ v: 1, tabs: list, active: 't4' }));
    expect(parsed?.tabs.map((tab) => tab.id)).toEqual(['t1', 't2', 't5']);
    expect(parsed?.active).toBe('t2');
    const clean = state('/a', '/b');
    expect(dedupeTabs(clean)).toBe(clean);
  });

  it('a reload on a place with another query keeps the one tab', () => {
    const saved = activateTab(state('/c/tab-a', '/designly/afisha'), 't2');
    const init = initTabs(saved, '/designly/afisha?page=4');
    expect(init.state.tabs).toHaveLength(2);
    expect(activeTab(init.state).path).toBe('/designly/afisha?page=4');
  });
});

describe('navigateTab on the phone (screens kept, HRN-1404)', () => {
  const keep = { keeps: (path: string) => path.startsWith('/designly/'), max: 3 };
  it('a design left for another place waits in a tab of its own; back goes to it', () => {
    const s0 = { tabs: [createTab('/designly/a', 'a')], active: 'a' };
    const s1 = navigateTab(s0, '/c/chat', keep);
    expect(s1.tabs.map((t) => t.path)).toEqual(['/designly/a', '/c/chat']);
    const s2 = navigateTab(s1, '/designly/a', keep);
    expect(activeTab(s2).id).toBe('a');
    expect(s2.tabs.map((t) => t.id).at(-1)).toBe('a');
  });
  it('a place that holds no frame is written over, as before', () => {
    const s0 = { tabs: [createTab('/c/one', 'a')], active: 'a' };
    expect(navigateTab(s0, '/c/two', keep).tabs.map((t) => t.path)).toEqual(['/c/two']);
  });
  it('more tabs than max: the least recent goes', () => {
    let s: ITabsState = { tabs: [createTab('/designly/a', 'a')], active: 'a' };
    for (const next of ['/designly/b', '/designly/c', '/designly/d']) s = navigateTab(s, next, keep);
    expect(s.tabs.map((t) => t.path)).toEqual(['/designly/b', '/designly/c', '/designly/d']);
  });
});
