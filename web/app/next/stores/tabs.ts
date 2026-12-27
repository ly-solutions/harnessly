// The tabs over the main window: every place the main area can show — a chat, Designly or one of its
// designs, Settings, Apps — is a tab, the way a browser keeps its pages. The address is the active tab's place: going
// anywhere moves the active tab there, a new tab is opened on purpose (⌘-click, the middle button, «+»). Each tab keeps
// what it is cheap to keep: its place, the scroll of its page and the little a view asks to keep (useTabState). The
// list is this browser's: localStorage, written a moment after a change; private mode only forgets it.
//
// Two windows of the app share the list and neither owns it: each hears the other's write (the storage event) and
// merges it by tab id against the list it last saw there, so a tab opened in one window appears in the other and a tab
// closed in one goes in the other. What is a window's own (which tab is active, each tab's scroll and view state)
// is kept per window, in sessionStorage, and survives a reload of that window.
import { uuidv7 } from '@/next/core/ids';
import { sha256 } from '@noble/hashes/sha2.js';
import { bytesToHex } from '@noble/hashes/utils.js';
import { followStorage, notePrefWrite } from '@/next/core/pref-write';
import { tabChatOf } from '@/next/features/shell/tab-tidy';
import { PHONE_QUERY } from '@/next/features/shell/gestures';
import { createContext, useCallback, useContext, useEffect, useState, useSyncExternalStore } from 'react';
import { parseRoute, placeKeyOf, ROUTE, type TRoute } from '@/next/routes/routes';

export interface ITab {
  id: string;
  /** The place inside the app, as routePath() writes it: `/`, `/c/tab-1`, `/designly/afisha`. */
  path: string;
  /** The last name the place had (a chat's title, a design's), to draw before the lists come. */
  title: string | null;
  /** The scroll of the page's scrollers, by their selector, as the tab was left. */
  scroll: Readonly<Record<string, number>> | null;
  /** What views asked to keep (useTabState), by their key. */
  view: Readonly<Record<string, unknown>> | null;
  /** Unix ms the person left the tab (or first saw it behind another); null while it is active (features/shell/tab-tidy). */
  leftAt: number | null;
}

export interface ITabsState {
  tabs: readonly ITab[];
  active: string;
}

export const HOME_PATH = '/';
/** The localStorage keys: the list, and whether the strip is on (Settings → General). */
export const TABS_KEY = 'hx-tabs';
/** The sessionStorage key of what is this window's own: its active tab, the scroll and the view state of its tabs. */
export const WINDOW_KEY = 'hx-tabs-window';
export const TOP_TABS_KEY = 'hx-top-tabs';
const VERSION = 1;
/** Persist chat tabs even outside the last 40 places. */
export const MAX_TABS = 40;
const PERSIST_MS = 300;

/** Two windows may open their first tab in the very same millisecond. */
export const newTabId = (): string => `t${uuidv7()}`;

export const createTab = (path: string, id: string = newTabId()): ITab => ({
  id,
  path,
  title: null,
  scroll: null,
  view: null,
  leftAt: null,
});

export const activeTab = (state: ITabsState): ITab =>
  state.tabs.find((tab) => tab.id === state.active) ?? state.tabs[0];

const homeState = (path: string = HOME_PATH): ITabsState => {
  const tab = createTab(path);
  return { tabs: [tab], active: tab.id };
};

/**
 * One tab per place: of the tabs with the same place key (placeKeyOf) the first stays. When the active tab was one of
 * those that went, its kept twin is active.
 */
export const dedupeTabs = (state: ITabsState): ITabsState => {
  const kept = new Map<string, ITab>();
  let active = state.active;
  for (const tab of state.tabs) {
    const key = placeKeyOf(tab.path);
    const first = kept.get(key);
    if (!first) kept.set(key, tab);
    else if (tab.id === state.active) active = first.id;
  }
  if (kept.size === state.tabs.length) return state;
  return { tabs: [...kept.values()], active };
};

const isTab = (raw: unknown): raw is ITab => {
  if (typeof raw !== 'object' || raw === null) return false;
  const tab = raw as Record<string, unknown>;
  return typeof tab.id === 'string' && typeof tab.path === 'string' && tab.path.startsWith('/');
};

/** The kept list as it was written, or null when there is none or it is not ours. */
export const parseSaved = (raw: string | null): ITabsState | null => {
  if (!raw) return null;
  try {
    const data = JSON.parse(raw) as { v?: unknown; tabs?: unknown; active?: unknown };
    if (data.v !== VERSION || !Array.isArray(data.tabs)) return null;
    const tabs = data.tabs.filter(isTab).map((tab) => ({
      id: tab.id,
      path: tab.path,
      title: typeof tab.title === 'string' ? tab.title : null,
      scroll: typeof tab.scroll === 'object' && tab.scroll !== null ? tab.scroll : null,
      view: typeof tab.view === 'object' && tab.view !== null ? tab.view : null,
      leftAt: typeof tab.leftAt === 'number' ? tab.leftAt : null,
    }));
    if (tabs.length === 0) return null;
    const active = tabs.some((tab) => tab.id === data.active) ? String(data.active) : tabs[0].id;
    return dedupeTabs({ tabs, active });
  } catch {
    return null;
  }
};

/** The shared list: the tabs without what is a window's own. `active` is the last writer's, for a window opened anew. */
export const serialize = (state: ITabsState): string =>
  JSON.stringify({
    v: VERSION,
    tabs: state.tabs
      .filter((tab, index) => index >= state.tabs.length - MAX_TABS || tabChatOf(tab.path) !== null)
      .map(({ id, path, title, leftAt }) => ({ id, path, title, leftAt })),
    active: state.active,
  });

/** What a window keeps for itself. */
export interface IWindowTabs {
  active: string;
  scroll: Readonly<Record<string, ITab['scroll']>>;
  view: Readonly<Record<string, ITab['view']>>;
}

export const serializeWindow = (state: ITabsState): string => {
  const scroll: Record<string, ITab['scroll']> = {};
  const view: Record<string, ITab['view']> = {};
  for (const tab of state.tabs) {
    if (tab.scroll) scroll[tab.id] = tab.scroll;
    if (tab.view) view[tab.id] = tab.view;
  }
  return JSON.stringify({ v: VERSION, active: state.active, scroll, view });
};

export const parseWindow = (raw: string | null): IWindowTabs | null => {
  if (!raw) return null;
  try {
    const data = JSON.parse(raw) as { v?: unknown; active?: unknown; scroll?: unknown; view?: unknown };
    if (data.v !== VERSION || typeof data.active !== 'string') return null;
    const record = (x: unknown) => (typeof x === 'object' && x !== null ? (x as Record<string, never>) : {});
    return { active: data.active, scroll: record(data.scroll), view: record(data.view) };
  } catch {
    return null;
  }
};

/** The shared list as this window sees it: its own active tab, scroll and view state over the list's. */
export const withWindow = (saved: ITabsState | null, own: IWindowTabs | null): ITabsState | null => {
  if (!saved || !own) return saved;
  const tabs = saved.tabs.map((tab) => ({
    ...tab,
    scroll: own.scroll[tab.id] ?? tab.scroll,
    view: own.view[tab.id] ?? tab.view,
  }));
  return { tabs, active: tabs.some((tab) => tab.id === own.active) ? own.active : saved.active };
};

/**
 * Another window wrote the list. `base` is the list this window last saw in the storage (its own last write or the
 * last one it merged): a tab of `base` that `theirs` lacks was closed there, a tab `theirs` has and `base` lacks was
 * opened there; what only `mine` has was opened here and not written yet, what `mine` lacks of `base` was closed
 * here. The tab on screen here stays and keeps its place; the others take the place and the name they have there.
 * Scroll and view state are never taken: they are each window's own.
 */
export const mergeTabs = (mine: ITabsState, base: ITabsState | null, theirs: ITabsState): ITabsState => {
  const inBase = new Map((base?.tabs ?? []).map((tab) => [tab.id, tab]));
  const there = new Map(theirs.tabs.map((tab) => [tab.id, tab]));
  const here = new Set(mine.tabs.map((tab) => tab.id));
  const tabs: ITab[] = [];
  for (const tab of mine.tabs) {
    const other = there.get(tab.id);
    const was = inBase.get(tab.id);
    // A name can change in either window while the path stays put. An unrelated write must not
    // erase a rename here still waiting for the debounce. Never carry a title across addresses.
    const samePath = other?.path === tab.path && was?.path === tab.path;
    if (tab.id === mine.active) {
      tabs.push(samePath && tab.title === was.title && other.title ? { ...tab, title: other.title } : tab);
    } else if (other) {
      const title = samePath && other.title === was.title ? tab.title : other.title;
      tabs.push({ ...tab, path: other.path, title, leftAt: other.leftAt });
    } else if (!was) tabs.push(tab);
  }
  // A tab opened there stands after the tab it follows there, or at the end.
  theirs.tabs.forEach((tab, index) => {
    if (here.has(tab.id) || inBase.has(tab.id)) return;
    const before = theirs.tabs
      .slice(0, index)
      .reverse()
      .find((x) => tabs.some((y) => y.id === x.id));
    const at = before ? tabs.findIndex((x) => x.id === before.id) + 1 : tabs.length;
    tabs.splice(at, 0, { ...tab, scroll: null, view: null, leftAt: tab.leftAt ?? Date.now() });
  });
  const same =
    tabs.length === mine.tabs.length &&
    tabs.every((tab, i) => {
      const was = mine.tabs[i];
      return (
        tab.id === was.id && tab.path === was.path && tab.title === was.title && tab.leftAt === was.leftAt
      );
    });
  return same ? mine : dedupeTabs({ tabs, active: mine.active });
};

export interface IInit {
  state: ITabsState;
  /** Where to go: the page came in on a bare `/` and the person's active tab is somewhere else. */
  go: string | null;
}

/**
 * The tabs for a page that opens on `path`. The kept list comes back; an address of its own (a link, a reload)
 * is the tab that has it, or a new one after the active tab; a bare `/` (the app opened anew) returns to where the
 * person was, unless `restore` is off (an address of the current interface is on its way to a chat).
 */
export const initTabs = (saved: ITabsState | null, path: string, restore = true): IInit => {
  if (!saved) return { state: homeState(path), go: null };
  const current = activeTab(saved);
  const key = placeKeyOf(path);
  if (placeKeyOf(current.path) === key) return { state: patchTab(saved, current.id, { path }), go: null };
  if (path === HOME_PATH && restore) return { state: saved, go: current.path };
  const same = saved.tabs.find((tab) => placeKeyOf(tab.path) === key);
  if (same) return { state: { ...patchTab(saved, same.id, { path }), active: same.id }, go: null };
  return { state: openTab(saved, path), go: null };
};

export interface IOpenOptions {
  /** A tab opened by ⌘-click or the middle button stays behind the active one, as a browser opens it. */
  background?: boolean;
  /** Right after the active tab (a link opened from it), or at the end («+», ⌘T). */
  at?: 'next' | 'end';
  id?: string;
}

export const openTab = (state: ITabsState, path: string, options: IOpenOptions = {}): ITabsState => {
  const tab = createTab(path, options.id);
  const at = options.at ?? 'next';
  const index = at === 'end' ? state.tabs.length : state.tabs.findIndex((x) => x.id === state.active) + 1;
  const tabs = [...state.tabs.slice(0, index), tab, ...state.tabs.slice(index)];
  return { tabs, active: options.background ? state.active : tab.id };
};

/** What opening a place from the menus does (see planOpen). */
export const OPEN = { focus: 'focus', create: 'create', keep: 'keep' } as const;
export type TOpen = (typeof OPEN)[keyof typeof OPEN];

export interface IOpenPlan {
  state: ITabsState;
  /** focus: a tab that had the place was activated; create: a new tab after the active one; keep: nothing changed. */
  did: TOpen;
}

/**
 * Opening a place from the sidebar, a search result or a notification never replaces what a tab shows: the tab that
 * already has the place is switched to, otherwise a new tab opens right after the active one. `background` (⌘-click)
 * leaves the active tab active in both cases.
 */
export const planOpen = (
  state: ITabsState,
  path: string,
  options: { background?: boolean; id?: string } = {},
): IOpenPlan => {
  const key = placeKeyOf(path);
  const same = state.tabs.find((tab) => placeKeyOf(tab.path) === key);
  if (same) {
    // The profile menu reopens Settings where the person left it. Explicit section links still go there.
    const shown =
      path === '/settings' && same.id !== state.active ? state : patchTab(state, same.id, { path });
    if (options.background || same.id === state.active) return { state: shown, did: OPEN.keep };
    return { state: activateTab(shown, same.id), did: OPEN.focus };
  }
  return {
    state: openTab(state, path, { background: options.background, id: options.id }),
    did: OPEN.create,
  };
};

/**
 * The active tab showed a design and now edits it with its chat, while another tab shows that chat alone: the design's
 * tab stays and the chat's goes, so the person stays where they pressed «Редактирование».
 */
const absorbs = (from: string, other: string, to: string): boolean => {
  const before = parseRoute(from);
  const after = parseRoute(to);
  return (
    before.kind === ROUTE.site &&
    after.kind === ROUTE.site &&
    before.id === after.id &&
    parseRoute(other).kind === ROUTE.chat
  );
};

/** The active tab goes to `path` (any navigation that is not a new tab); a new place starts at its top. */
/**
 * Where no tabs are shown (the phone), a screen that holds a frame is not written over by the next place: the next
 * place opens as a tab of its own behind the scenes, and going back finds the screen still standing (KeptScreens in
 * bindings/shell.tsx). `keeps` tells such a screen; `max` caps the tabs, the least recent going first.
 */
export interface IKeepScreens {
  keeps: (path: string) => boolean;
  max: number;
}

/** The phone's tabs over `max` go, the least recent first (the list is kept in the order they were last on). */
const trimTabs = (state: ITabsState, max: number): ITabsState => {
  if (state.tabs.length <= max) return state;
  const drop = state.tabs.filter((tab) => tab.id !== state.active).slice(0, state.tabs.length - max);
  const gone = new Set(drop.map((tab) => tab.id));
  return { ...state, tabs: state.tabs.filter((tab) => !gone.has(tab.id)) };
};

/** On the phone the tab switched to goes last: the list's order is the order they were last on. */
const lastOn = (state: ITabsState, id: string): ITabsState => {
  const tab = state.tabs.find((x) => x.id === id);
  if (!tab) return state;
  return { tabs: [...state.tabs.filter((x) => x.id !== id), tab], active: id };
};

export const navigateTab = (
  state: ITabsState,
  path: string,
  keep: IKeepScreens | null = null,
  keepCurrent = false,
): ITabsState => {
  const current = activeTab(state);
  if (current.path === path) return state;
  const key = placeKeyOf(path);
  // The same place in another state of its own: the tab stays, with its title and its scroll.
  if (placeKeyOf(current.path) === key) return patchTab(state, current.id, { path });
  // A place another tab has: that tab is switched to, the active one stays as it was.
  const other = state.tabs.find((tab) => tab.id !== current.id && placeKeyOf(tab.path) === key);
  // A design taken into editing with its chat absorbs the chat's own tab: the two are one place now (chat-place.ts).
  if (other && absorbs(current.path, other.path, path))
    return patchTab({ ...state, tabs: state.tabs.filter((tab) => tab.id !== other.id) }, current.id, {
      path,
    });
  if (other && keep) return lastOn(patchTab(state, other.id, { path }), other.id);
  if (other) return activateTab(patchTab(state, other.id, { path }), other.id);
  if (keepCurrent) return openTab(state, path);
  if (keep?.keeps(current.path)) return trimTabs(openTab(state, path, { at: 'end' }), keep.max);
  return patchTab(state, current.id, { path, title: null, scroll: null });
};

export const activateTab = (state: ITabsState, id: string): ITabsState =>
  state.active === id || !state.tabs.some((tab) => tab.id === id) ? state : { ...state, active: id };

/**
 * Closes a tab. The active one hands over to its right neighbour, or the left one at the end, as a browser does;
 * the last one leaves a tab on the start page.
 */
export const closeTab = (state: ITabsState, id: string): ITabsState => {
  const index = state.tabs.findIndex((tab) => tab.id === id);
  if (index < 0) return state;
  const tabs = state.tabs.filter((tab) => tab.id !== id);
  if (tabs.length === 0) return homeState();
  if (state.active !== id) return { ...state, tabs };
  const next = tabs[Math.min(index, tabs.length - 1)];
  return { tabs, active: next.id };
};

/**
 * What ⌘W does: while the window shows anything but a lone start page it closes the active tab (the last one turns
 * into the start page); with only the start page left there is nothing of ours to close, so the window goes.
 */
export const closeKeyClosesWindow = (state: ITabsState): boolean =>
  state.tabs.length === 1 && activeTab(state).path === HOME_PATH;

/** Every tab but this one goes. */
export const closeOtherTabs = (state: ITabsState, id: string): ITabsState => {
  const kept = state.tabs.find((tab) => tab.id === id);
  return kept ? { tabs: [kept], active: kept.id } : state;
};

/** Every tab to the right of this one goes. */
export const closeRightTabs = (state: ITabsState, id: string): ITabsState => {
  const at = state.tabs.findIndex((tab) => tab.id === id);
  if (at < 0 || at === state.tabs.length - 1) return state;
  const tabs = state.tabs.slice(0, at + 1);
  return { tabs, active: tabs.some((tab) => tab.id === state.active) ? state.active : id };
};

export const moveTab = (state: ITabsState, id: string, index: number): ITabsState => {
  const from = state.tabs.findIndex((tab) => tab.id === id);
  const to = Math.max(0, Math.min(state.tabs.length - 1, index));
  if (from < 0 || from === to) return state;
  const tabs = [...state.tabs];
  const [tab] = tabs.splice(from, 1);
  tabs.splice(to, 0, tab);
  return { ...state, tabs };
};

export const patchTab = (state: ITabsState, id: string, patch: Partial<Omit<ITab, 'id'>>): ITabsState => {
  const at = state.tabs.findIndex((tab) => tab.id === id);
  if (at < 0) return state;
  const tab = state.tabs[at];
  const changed = (Object.keys(patch) as (keyof typeof patch)[]).some((key) => tab[key] !== patch[key]);
  if (!changed) return state;
  const tabs = [...state.tabs];
  tabs[at] = { ...tab, ...patch };
  return { ...state, tabs };
};

/** The tab `step` away from the active one, round the ends (Ctrl+Tab, Ctrl+Shift+Tab). */
export const stepTab = (state: ITabsState, step: number): ITabsState => {
  const at = state.tabs.findIndex((tab) => tab.id === state.active);
  const n = state.tabs.length;
  return activateTab(state, state.tabs[(((at + step) % n) + n) % n].id);
};

/** ⌘1…⌘8 the tab at that place, ⌘9 the last one, as in a browser. */
export const nthTab = (state: ITabsState, digit: number): ITabsState => {
  const tab = digit === 9 ? state.tabs[state.tabs.length - 1] : state.tabs[digit - 1];
  return tab ? activateTab(state, tab.id) : state;
};

// ── The store ──

const storageOf = (pick: () => Storage) => ({
  read(key: string): string | null {
    try {
      return pick().getItem(key);
    } catch {
      return null;
    }
  },
  write(key: string, value: string) {
    try {
      pick().setItem(key, value);
    } catch {
      // Private mode or a full storage: the tabs work for this page and are forgotten on reload.
    }
  },
});
const storage = storageOf(() => localStorage);
const windowStorage = storageOf(() => sessionStorage);

// A cached manual title is personal data too. Scope both the shared list
// and the window's view before subscribing to writes from other windows.
const suffixOf = (owner: string) => ':' + bytesToHex(sha256(new TextEncoder().encode(owner)));
const legacyOwner = suffixOf(storage.read('hx-next-person') ?? '');
let suffix: string | null = '';

const listeners = new Set<() => void>();
let state: ITabsState | null = null;
let started = false;
let persistTimer: ReturnType<typeof setTimeout> | null = null;
/** The shared list as this window last saw it in the storage: what a merge reads the other window's changes against. */
let seen: ITabsState | null = null;
let unStorage: (() => void) | null = null;
/** The list changed in this window since it was last written (a merge of another window's write does not count). */
let unwritten = false;

const persistNow = () => {
  if (persistTimer !== null) clearTimeout(persistTimer);
  persistTimer = null;
  if (!state || suffix === null) return;
  windowStorage.write(WINDOW_KEY + suffix, serializeWindow(state));
  // What only another window changed is in the storage already, and so is a list whose scroll alone moved: written
  // again, it would only make the other windows merge a write that says nothing.
  if (!unwritten) return;
  unwritten = false;
  const shared = serialize(state);
  if (seen && serialize(seen) === shared) return;
  storage.write(TABS_KEY + suffix, shared);
  seen = parseSaved(shared);
};

const commit = (next: ITabsState, own = true) => {
  if (next === state) return;
  state = next;
  if (own) unwritten = true;
  if (persistTimer === null) persistTimer = setTimeout(persistNow, PERSIST_MS);
  for (const listener of [...listeners]) listener();
};

/** Another window wrote the list: its tabs come into this window's, and this window's own stay. */
const onStorage = (event: StorageEvent) => {
  if (suffix === null || event.key !== TABS_KEY + suffix || !state) return;
  const theirs = parseSaved(event.newValue);
  if (!theirs) return;
  const merged = mergeTabs(state, seen, theirs);
  seen = theirs;
  commit(merged, false);
};

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

/** The tabs now; before the shell has started them, the one the address is. */
export const tabsSnapshot = (): ITabsState => (state ??= homeState());

/** Starts the tabs for the page's address, once; tells where to go when the person is returned to their tab. */
export const startTabs = (path: string, restore: boolean, owner?: string | null): string | null => {
  const next = owner === undefined ? '' : owner === null ? null : suffixOf(owner);
  if (started && suffix === next) return null;
  if (started) {
    persistNow();
    resetTabs();
  }
  suffix = next;
  started = true;
  // On upgrade assign the pre-existing list once, only to the last known
  // person from before boot. An unsigned page never claims it.
  const migrated = TABS_KEY + ':migrated';
  if (suffix && !storage.read(migrated)) {
    if (suffix === legacyOwner) {
      const saved = storage.read(TABS_KEY);
      if (saved && !storage.read(TABS_KEY + suffix)) storage.write(TABS_KEY + suffix, saved);
      const own = windowStorage.read(WINDOW_KEY);
      if (own && !windowStorage.read(WINDOW_KEY + suffix)) windowStorage.write(WINDOW_KEY + suffix, own);
    }
    storage.write(migrated, '1');
  }
  seen = suffix === null ? null : parseSaved(storage.read(TABS_KEY + suffix));
  const own = suffix === null ? null : parseWindow(windowStorage.read(WINDOW_KEY + suffix));
  const init = initTabs(withWindow(seen, own), path, restore);
  state = init.state;
  if (typeof window !== 'undefined' && !unStorage) {
    window.addEventListener('storage', onStorage);
    unStorage = () => window.removeEventListener('storage', onStorage);
  }
  for (const listener of [...listeners]) listener();
  return init.go;
};

/** How the phone keeps its screens (set by the shell, which knows them); none until then. */
let phoneKeep: IKeepScreens | null = null;
export const keepScreensOnPhone = (keep: IKeepScreens) => {
  phoneKeep = keep;
};
const keepNow = (): IKeepScreens | null =>
  phoneKeep && typeof window !== 'undefined' && window.matchMedia(PHONE_QUERY).matches ? phoneKeep : null;

export const tabs = {
  open: (path: string, options?: IOpenOptions) => commit(openTab(tabsSnapshot(), path, options)),
  navigate: (path: string, keepCurrent = false) =>
    commit(navigateTab(tabsSnapshot(), path, keepNow(), keepCurrent)),
  activate: (id: string) => commit(activateTab(tabsSnapshot(), id)),
  close: (id: string) => commit(closeTab(tabsSnapshot(), id)),
  closeOthers: (id: string) => commit(closeOtherTabs(tabsSnapshot(), id)),
  closeRight: (id: string) => commit(closeRightTabs(tabsSnapshot(), id)),
  move: (id: string, index: number) => commit(moveTab(tabsSnapshot(), id, index)),
  patch: (id: string, patch: Partial<Omit<ITab, 'id'>>) => commit(patchTab(tabsSnapshot(), id, patch)),
  step: (step: number) => commit(stepTab(tabsSnapshot(), step)),
  nth: (digit: number) => commit(nthTab(tabsSnapshot(), digit)),
  /** Writes the list at once (the page is going away). */
  flush: persistNow,
};

/** Forgets the page's tabs (tests). */
export const resetTabs = () => {
  if (persistTimer !== null) clearTimeout(persistTimer);
  persistTimer = null;
  state = null;
  started = false;
  seen = null;
  unwritten = false;
  unStorage?.();
  unStorage = null;
};

export const useTabs = (): ITabsState => useSyncExternalStore(subscribe, tabsSnapshot, tabsSnapshot);

/**
 * A piece of a view's state that belongs to the tab: switching tabs gives each its own, a reload brings it back.
 * The value must be JSON. `key` names the place it is of (a design's id), so another place in the same tab starts
 * from `initial`.
 */
/**
 * The tab a screen kept alive belongs to (features/shell/kept-screens): its view state is that tab's, whether it is on
 * screen or waits hidden. Without it a view is the active tab's, as before.
 */
export interface ITabScope {
  tabId: string;
  active: boolean;
}
/** Opens a foreground tab when the shell displays its tab strip. */
export const OpenTabContext = createContext<((route: TRoute) => void) | null>(null);
export const TabScopeContext = createContext<ITabScope | null>(null);
export const useTabScope = (): ITabScope | null => useContext(TabScopeContext);

const scopedTab = (state: ITabsState, scope: ITabScope | null): ITab =>
  (scope && state.tabs.find((tab) => tab.id === scope.tabId)) || activeTab(state);

export const useTabState = <T>(key: string, initial: T): [T, (next: T | ((current: T) => T)) => void] => {
  const snapshot = useTabs();
  const scope = useTabScope();
  const owner = scope?.tabId ?? snapshot.active;
  // The first value only, as with useState: a new [] each render would be a new value each render.
  const [first] = useState(initial);
  const tab = scopedTab(snapshot, scope);
  const value = (tab.view?.[key] as T | undefined) ?? first;
  const set = useCallback(
    (next: T | ((current: T) => T)) => {
      // A delayed callback belongs to the tab that rendered it, even after a switch or close.
      const now = tabsSnapshot().tabs.find((item) => item.id === owner);
      if (!now) return;
      const current = (now.view?.[key] as T | undefined) ?? first;
      const value = typeof next === 'function' ? (next as (current: T) => T)(current) : next;
      tabs.patch(now.id, { view: { ...now.view, [key]: value } });
    },
    [key, first, owner],
  );
  return [value, set];
};

/**
 * Names the active tab while it shows `path` (a design's title, once its library has come). The tab may take the path
 * after the title is known (the shell moves it in an effect of its own, which runs after this one): the tab that is due
 * a name is watched, not read once.
 */
export const useTabTitle = (path: string, title: string | null) => {
  const dueOf = () => {
    const current = activeTab(tabsSnapshot());
    return title && current.path === path && current.title !== title ? current.id : null;
  };
  const due = useSyncExternalStore(subscribe, dueOf, dueOf);
  useEffect(() => {
    const current = activeTab(tabsSnapshot());
    if (current.id === due && current.path === path && title) tabs.patch(due, { title });
  }, [due, title, path]);
};

// ── Whether the strip is on (Settings → General; this browser's, as the theme is) ──

const prefListeners = new Set<() => void>();
let topTabs: boolean | null = null;

const topTabsSnapshot = (): boolean => (topTabs ??= storage.read(TOP_TABS_KEY) !== '0');

export const setTopTabs = (on: boolean) => {
  topTabs = on;
  storage.write(TOP_TABS_KEY, on ? '1' : '0');
  for (const listener of [...prefListeners]) listener();
  notePrefWrite(TOP_TABS_KEY);
};

export const useTopTabs = (): boolean =>
  useSyncExternalStore(
    (listener) => {
      prefListeners.add(listener);
      return () => {
        prefListeners.delete(listener);
      };
    },
    topTabsSnapshot,
    () => true,
  );

followStorage(
  (key) => key === TOP_TABS_KEY,
  () => {
    topTabs = null;
    for (const listener of [...prefListeners]) listener();
  },
);
