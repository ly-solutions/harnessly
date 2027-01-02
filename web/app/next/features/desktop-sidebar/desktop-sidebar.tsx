// Harnessly Desktop's shared sidebar (appConfig().desktop.role === 'sidebar'): the real Sidebar, drawn for all the
// desktop's servers beside the page of the server in front. It has no server of its own: no start data, no realtime,
// no stores. What it draws comes from the desktop (desktop.state: each server's page publishes the props of the
// sidebar it would draw, merge.ts puts them together), every function it calls goes back to the page it came from
// (desktop.call op sidebar.call), and it wears the look of the page in front (skin.ts). The page is a wide window's
// sidebar, not a phone's, however narrow its column (wide.ts).
import '@/next/styles/order';
import './desktop-sidebar.css';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import Sidebar from '@/next/features/sidebar/sidebar';
import { PeopleSection } from '@/next/features/asks/people-section';
import { openLookEditor, useLookEditing } from '@/next/features/looks/store';
import { PREF_WRITE_EVENT } from '@/next/core/pref-write';
import { PortalContext } from '@/next/ui/portal';
import { ToastHost } from '@/next/ui/toast';
import { useCssTips } from '@/next/ui/css-tips';
import { nativeShell } from '@/next/lib/native/native';
import { appConfig } from '@/platform/config';
import { t } from '@/next/i18n';
import {
  EMPTY_STATE,
  parseDesktopState,
  SERVER_STATE,
  type IDesktopServer,
  type IDesktopState,
  type TServerState,
} from './model';
import { createMerger, inboxOf, MIRRORED_PREFS, PREF, type TSidebarCall } from './merge';
import { paintSkin, parseSkin } from './skin';
import { installWide } from './wide';
import { META } from './wire';
import useSidebarResize, { paintSidebarWidth } from '@/next/features/shell/use-sidebar-width';
import HubMenu, { type IHubChoice } from './hub-menu';

installWide();

const desktopCall = (op: string, args: Record<string, unknown> = {}): Promise<unknown> =>
  nativeShell()
    .then((native) => (native?.has('desktop.call') ? native.call('desktop.call', { op, args }) : undefined))
    .catch(() => undefined);

const sidebarCall: TSidebarCall = (server, path, args, focus) =>
  desktopCall('sidebar.call', { server, path, args, focus });

const STATE_LABEL: Record<Exclude<TServerState, 'online'>, string> = {
  connecting: 'next.desktopSidebar.state.connecting',
  offline: 'next.desktopSidebar.state.offline',
  auth: 'next.desktopSidebar.state.auth',
  incompatible: 'next.desktopSidebar.state.incompatible',
};

/** A server's name as its chats' menus say it, with its state when it is out of reach. */
const serverLabel = (server: IDesktopServer): string =>
  server.state === SERVER_STATE.online ? server.name : `${server.name} (${t(STATE_LABEL[server.state])})`;

/** The desktop's state: asked once, then followed. An event that came first wins over the late answer. */
const useDesktopState = (): IDesktopState => {
  const [state, setState] = useState<IDesktopState>(EMPTY_STATE);
  useEffect(() => {
    let gone = false;
    let heard = false;
    let stop = () => {};
    void nativeShell().then((native) => {
      if (gone || !native) return;
      if (native.has('desktop.state'))
        stop = native.on('desktop.state', (raw) => {
          heard = true;
          setState(parseDesktopState(raw));
        });
      if (native.has('desktop.call'))
        native
          .call('desktop.call', { op: 'state', args: {} })
          .then((raw) => {
            if (!gone && !heard) setState(parseDesktopState(raw));
          })
          .catch(() => undefined);
    });
    return () => {
      gone = true;
      stop();
    };
  }, []);
  return state;
};

/** The clock of the day groups, as the page's own shell keeps it. */
const useNow = (): number => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  }, []);
  return now;
};

/**
 * The machine's card opens on each new value of the page in front; another server in front is no reason to open it.
 */
const useReveal = (server: string | null, value: number | null): number => {
  const [seen, setSeen] = useState({ server, value, n: 0 });
  if (seen.server === server && seen.value === value) return seen.n;
  const bump = seen.server === server && value !== null && seen.value !== null && value > seen.value;
  const next = { server, value, n: seen.n + (bump ? 1 : 0) };
  setSeen(next);
  return next.n;
};

/** How long a choice changed here wins over what the pages publish, while they take it. */
const OWN_WRITE_MS = 3000;

/**
 * The choices the sidebar keeps in the browser's storage (the list's layout, the inbox's marks) are the pages': this
 * page's storage holds what they published (the marks of all servers by the merged ids), and a change made here goes
 * to them (the layout to every server, each server's marks to it).
 */
const usePrefsMirror = (prefs: Record<string, string | null>, servers: readonly IDesktopServer[]) => {
  const ownWrite = useRef(new Map<string, number>());
  const applied = useRef<Record<string, string | null>>({});
  const withProps = useRef(servers);
  useEffect(() => {
    withProps.current = servers.filter((s) => s.props !== null);
  }, [servers]);
  const key = JSON.stringify(prefs);
  useEffect(() => {
    const next = JSON.parse(key) as Record<string, string | null>;
    for (const name of MIRRORED_PREFS) {
      const value = next[name] ?? null;
      if (Date.now() - (ownWrite.current.get(name) ?? 0) < OWN_WRITE_MS) continue;
      applied.current[name] = value;
      try {
        if (localStorage.getItem(name) === value) continue;
        if (value === null) localStorage.removeItem(name);
        else localStorage.setItem(name, value);
      } catch {
        continue;
      }
      window.dispatchEvent(new StorageEvent('storage', { key: name }));
    }
  }, [key]);
  useEffect(() => {
    const onWrite = (event: Event) => {
      const name = (event as CustomEvent<string>).detail;
      if (!MIRRORED_PREFS.includes(name)) return;
      ownWrite.current.set(name, Date.now());
      let value: string | null = null;
      try {
        value = localStorage.getItem(name);
      } catch {
        return;
      }
      const before = applied.current[name] ?? null;
      applied.current[name] = value;
      for (const server of withProps.current) {
        if (name === PREF.inbox) {
          const own = inboxOf(value, server.id);
          if (own !== inboxOf(before, server.id)) void sidebarCall(server.id, META.pref, [name, own], false);
        } else void sidebarCall(server.id, META.pref, [name, value], false);
      }
    };
    window.addEventListener(PREF_WRITE_EVENT, onWrite);
    return () => window.removeEventListener(PREF_WRITE_EVENT, onWrite);
  }, []);
};

/**
 * The sidebar's menus and dialogs open beside it, over the page in front: while one is open the desktop lays this page
 * over the whole window, clear but the column, and gives it back its column once the last one closed.
 */
const useOverlay = (portal: { current: HTMLDivElement | null }) => {
  useEffect(() => {
    const host = portal.current;
    if (!host) return;
    let open = false;
    const check = () => {
      const now = host.childElementCount > 0;
      if (now === open) return;
      open = now;
      void desktopCall('sidebar.overlay', { open });
    };
    const observer = new MutationObserver(check);
    observer.observe(host, { childList: true });
    check();
    return () => {
      observer.disconnect();
      if (open) void desktopCall('sidebar.overlay', { open: false });
    };
  }, [portal]);
};

const PLAY = { wait: '0', on: '1', done: 'done' } as const;
/** The entrance's longest cascade (features/shell/app-frame.tsx). */
const ENTRANCE_MS = 2400;

const noop = () => undefined;

const DesktopSidebar = () => {
  const state = useDesktopState();
  const merger = useMemo(() => createMerger(sidebarCall), []);
  const merged = useMemo(() => merger.merge(state, serverLabel), [merger, state]);
  const now = useNow();
  const reveal = useReveal(merged.primary, merged.machineReveal);
  usePrefsMirror(merged.prefs, state.servers);

  // The look of the page in front; without one, the desktop's theme, else the system's.
  const skinKey = JSON.stringify(merged.skin ?? null);
  useEffect(() => {
    paintSkin(parseSkin(JSON.parse(skinKey)), state.theme);
  }, [skinKey, state.theme]);

  // A folder's look is edited in its server's page.
  const editing = useLookEditing();
  useEffect(() => {
    if (!editing) return;
    openLookEditor(null);
    const owner = 'id' in editing ? merger.ownerOfId(editing.id) : null;
    if (owner && 'id' in editing)
      void sidebarCall(owner.server, META.look, [{ ...editing, id: owner.id }], true);
    else void merger.callPrimary(META.look, [editing], true);
  }, [editing, merger]);

  const rootRef = useRef<HTMLDivElement>(null);
  const portalRef = useRef<HTMLDivElement>(null);
  useCssTips(rootRef);
  useOverlay(portalRef);
  // The column's width is the desktop's (desktop.state sidebarWidth): the edge's drag lays this page over the whole
  // window meanwhile, as an open menu does, and hands the width to the desktop when the pointer is let go.
  useLayoutEffect(() => paintSidebarWidth(rootRef.current, state.sidebarWidth), [state.sidebarWidth]);
  const resize = useSidebarResize(rootRef, {
    // The desktop keeps the window's share itself (main.cjs): here only the sidebar's own bounds hold.
    viewport: () => Number.MAX_SAFE_INTEGER,
    onStart: () => void desktopCall('sidebar.overlay', { open: true }),
    onCommit: (width) => {
      void desktopCall('sidebar.width', { width }).finally(() => {
        if (!portalRef.current?.childElementCount) void desktopCall('sidebar.overlay', { open: false });
      });
    },
  });
  const [play, setPlay] = useState<(typeof PLAY)[keyof typeof PLAY]>(PLAY.wait);
  useEffect(() => {
    window.__hlBootDone?.();
    const id = requestAnimationFrame(() => setPlay(PLAY.on));
    const timer = setTimeout(() => setPlay(PLAY.done), ENTRANCE_MS);
    return () => {
      cancelAnimationFrame(id);
      clearTimeout(timer);
    };
  }, []);

  // A link of the sidebar (the hub's) leads the page in front there, not this column.
  const onClickCapture = useCallback(
    (event: MouseEvent) => {
      const link = event.target instanceof Element ? event.target.closest('a[href]') : null;
      const href = link?.getAttribute('href');
      if (!href || href.startsWith('#')) return;
      event.preventDefault();
      void merger.callPrimary(META.href, [href], true);
    },
    [merger],
  );

  const activeServer = state.active.server;
  const { props, people, machines } = merged;
  const hubs = useMemo<IHubChoice[]>(
    () =>
      state.servers.map((s) => ({
        id: s.id,
        name: s.name,
        note: s.state === SERVER_STATE.online ? '' : t(STATE_LABEL[s.state]),
      })),
    [state.servers],
  );
  return (
    <PortalContext value={portalRef}>
      <div
        ref={rootRef}
        className="hx-root hx-app hx-desk-side"
        data-side="open"
        data-text="m"
        data-play={play}
        onClickCapture={onClickCapture}
      >
        <Sidebar
          {...props}
          desktopHandsFree={state.handsFree}
          brand={props.brand || appConfig().productName}
          brandSlot={
            <HubMenu
              variant="brand"
              servers={hubs}
              server={activeServer}
              machines={machines?.list ?? []}
              machine={machines?.current ?? null}
              onServer={(id) => void desktopCall('select', { server: id })}
              onMachine={machines?.onPick}
              onAdd={() => void desktopCall('navigate', { path: 'settings/desktop' })}
            />
          }
          now={now}
          machineReveal={reveal}
          people={people && <PeopleSection asks={people.asks} now={people.now} onOpen={people.onOpen} />}
          onNewChat={
            merged.primary !== null
              ? props.onNewChat
              : () => {
                  if (activeServer) void desktopCall('newChat', { server: activeServer });
                }
          }
          onToggleRail={noop}
          onCloseDrawer={noop}
        />
        {/* An older desktop sends no width and cannot take one: no edge to drag then. */}
        {state.sidebarWidth !== null && (
          <div
            className="hx-side-split"
            aria-hidden="true"
            onPointerDown={resize.onPointerDown}
            onDoubleClick={resize.onDoubleClick}
          />
        )}
        <ToastHost />
        <div ref={portalRef} className="hx-portal" />
      </div>
    </PortalContext>
  );
};

export default DesktopSidebar;
