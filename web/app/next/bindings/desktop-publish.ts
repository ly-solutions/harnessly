// Harnessly Desktop's shared sidebar (the real Sidebar, drawn for all servers by features/desktop-sidebar): in that
// mode this server's page draws no sidebar of its own. It sends the desktop the props of the sidebar it would draw
// (sidebar.props: plain data, functions as references, with its look and the choices the sidebar keeps), runs the
// functions the shared sidebar calls (desktop.sidebarCall) and goes where it asks (desktop.navigate). In a browser,
// in the desktop's «own» mode or with a shell that cannot, nothing here does a thing.
import { useEffect, useRef, useState } from 'react';
import { appConfig } from '@/platform/config';
import { nativeShell, nativeShellNow } from '@/next/lib/native/native';
import { publishOf, throttle, type TPublish } from '@/next/features/desktop-sidebar/model';
import { captureSkin } from '@/next/features/desktop-sidebar/skin';
import { MIRRORED_PREFS } from '@/next/features/desktop-sidebar/merge';
import { elBoxOf, META, resolveFn, serializeProps, type IElBox } from '@/next/features/desktop-sidebar/wire';
import { notePrefWrite, PREF_WRITE_EVENT } from '@/next/core/pref-write';
import { openLookEditor } from '@/next/features/looks/store';
import { parseRoute, type TRoute } from '@/next/routes/routes';
import { toast } from '@/next/ui/toast';
import { t } from '@/next/i18n';
import type { ISidebarChat, ISidebarProject } from '@/next/features/sidebar/types';

/** The sidebar goes to the desktop at most this often; the last change always goes. */
const PUBLISH_MS = 300;

const wantsShared = (): boolean => appConfig().desktop?.sidebar === 'shared';

/** The desktop draws the sidebar for this page: its own one is not drawn. */
export const useSharedSidebar = (): boolean => {
  const [shared, setShared] = useState(() => wantsShared() && !!nativeShellNow()?.has('sidebar.props'));
  useEffect(() => {
    if (!wantsShared()) return;
    let gone = false;
    void nativeShell().then((native) => {
      if (!gone) setShared(!!native?.has('sidebar.props'));
    });
    return () => {
      gone = true;
    };
  }, []);
  return shared;
};

/** A path the desktop names, relative to the page's base ('' is home), as a route of the app. */
export const routeOfDesktopPath = (path: string): TRoute => parseRoute(`/${path.replace(/^\/+/, '')}`);

/** The attributes of <html> a look or the theme changes: a change of them is published. */
const SKIN_ATTRS = [
  'class',
  'style',
  'data-theme',
  'data-palette',
  ...['bubble', 'turns', 'composer', 'sidebar', 'density', 'font', 'live'].map((a) => `data-look-${a}`),
];

const readPrefs = (): Record<string, string | null> => {
  const out: Record<string, string | null> = {};
  for (const key of MIRRORED_PREFS) {
    try {
      out[key] = localStorage.getItem(key);
    } catch {
      out[key] = null;
    }
  }
  return out;
};

/** A choice the shared sidebar changed: kept as the page's own store would keep it, and carried to the settings. */
const writePref = (key: string, value: string | null) => {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    return;
  }
  window.dispatchEvent(new StorageEvent('storage', { key }));
  notePrefWrite(key);
};

/**
 * Where a popup the shared sidebar asked for opens in this page (an anchor that could not cross): an invisible point at
 * the page's left edge, at the height of the button that asked, so the popup stands beside the sidebar as it would.
 */
let anchorEl: HTMLElement | null = null;
export const anchorAt = (box: IElBox): HTMLElement => {
  if (!anchorEl) {
    anchorEl = document.createElement('div');
    anchorEl.setAttribute('aria-hidden', 'true');
    anchorEl.dataset.desktopAnchor = '';
    Object.assign(anchorEl.style, {
      position: 'fixed',
      left: '0px',
      width: '1px',
      pointerEvents: 'none',
      visibility: 'hidden',
    });
  }
  anchorEl.style.top = `${Math.max(0, box.y)}px`;
  anchorEl.style.height = `${Math.max(1, box.h)}px`;
  if (!anchorEl.isConnected) document.body.append(anchorEl);
  return anchorEl;
};

/** The arguments of a call back to values of this page. */
export const reviveArgs = (args: readonly unknown[]): unknown[] =>
  args.map((arg) => {
    const box = elBoxOf(arg);
    return box ? anchorAt(box) : arg;
  });

const isScope = (v: unknown): v is { k: 'folder' | 'chat'; id: string } =>
  typeof v === 'object' &&
  v !== null &&
  ((v as { k?: unknown }).k === 'folder' || (v as { k?: unknown }).k === 'chat') &&
  typeof (v as { id?: unknown }).id === 'string';

/** Runs a call of the shared sidebar on the props of now (the functions of the last publish when a path is gone). */
export const runSidebarCall = (
  props: Record<string, unknown> | null,
  fallback: ReadonlyMap<string, (...args: unknown[]) => unknown>,
  path: string,
  args: readonly unknown[],
): void => {
  if (path === META.pref) {
    const [key, value] = args;
    if (
      typeof key === 'string' &&
      MIRRORED_PREFS.includes(key) &&
      (typeof value === 'string' || value === null)
    )
      writePref(key, value);
    return;
  }
  if (path === META.href) {
    const [href] = args;
    if (typeof href === 'string' && /^(https?:\/\/|\/)/.test(href)) window.location.assign(href);
    return;
  }
  if (path === META.look) {
    if (isScope(args[0])) openLookEditor(args[0]);
    return;
  }
  const fn = (props && resolveFn(props, path)) ?? fallback.get(path);
  if (!fn) return;
  try {
    const out = fn(...reviveArgs(args));
    if (out instanceof Promise)
      out.catch(() => toast(t('next.desktopSidebar.callFailed'), { tone: 'error' }));
  } catch {
    toast(t('next.desktopSidebar.callFailed'), { tone: 'error' });
  }
};

export interface IDesktopPublishOptions {
  /** Draws no sidebar of its own and publishes it. */
  shared: boolean;
  chats: readonly ISidebarChat[] | null;
  projects: readonly ISidebarProject[] | null;
  /** The chat on screen. */
  current: string | null;
  navigate: (route: TRoute) => void;
  /** The props of the sidebar this page would draw (people as data: bindings/asks.tsx IPeopleShare); null: none. */
  sidebar: Record<string, unknown> | null;
}

export const useDesktopPublish = ({
  shared,
  chats,
  projects,
  current,
  navigate,
  sidebar,
}: IDesktopPublishOptions): void => {
  const go = useRef(navigate);
  const latest = useRef(sidebar);
  useEffect(() => {
    go.current = navigate;
    latest.current = sidebar;
  });

  // The shared sidebar's nav (settings, a section) acts on the page in front.
  useEffect(() => {
    let stop = () => {};
    let gone = false;
    void nativeShell().then((native) => {
      if (gone || !native?.has('desktop.navigate')) return;
      stop = native.on('desktop.navigate', (p) => {
        if (typeof p?.path === 'string') go.current(routeOfDesktopPath(p.path));
      });
    });
    return () => {
      gone = true;
      stop();
    };
  }, []);

  // The functions of the last publish, for a call whose path the props of now no longer have.
  const registry = useRef<ReadonlyMap<string, (...args: unknown[]) => unknown>>(new Map());
  const sendProps = useRef<(() => void) | null>(null);
  useEffect(() => {
    if (!shared) return;
    let last = '';
    const call = throttle(() => {
      const props = latest.current;
      if (!props) return;
      const { data, fns } = serializeProps({ ...props, $skin: captureSkin(), $prefs: readPrefs() });
      registry.current = fns;
      const json = JSON.stringify(data);
      if (json === last) return;
      last = json;
      void nativeShell().then((native) => {
        if (native?.has('sidebar.props'))
          void native.call('sidebar.props', { props: data }).catch(() => undefined);
      });
    }, PUBLISH_MS);
    sendProps.current = () => call();
    // The look, the theme and the mirrored choices change without a render of the shell.
    const observer = new MutationObserver(() => call());
    observer.observe(document.documentElement, { attributes: true, attributeFilter: SKIN_ATTRS });
    const onPref = (event: Event) => {
      const key = event instanceof StorageEvent ? event.key : (event as CustomEvent<string>).detail;
      if (key === null || MIRRORED_PREFS.includes(key)) call();
    };
    window.addEventListener('storage', onPref);
    window.addEventListener(PREF_WRITE_EVENT, onPref);
    let stop = () => {};
    let gone = false;
    void nativeShell().then((native) => {
      if (gone || !native?.has('desktop.sidebarCall')) return;
      stop = native.on('desktop.sidebarCall', (p) => {
        if (typeof p?.path === 'string')
          runSidebarCall(latest.current, registry.current, p.path, Array.isArray(p.args) ? p.args : []);
      });
    });
    return () => {
      gone = true;
      stop();
      call.cancel();
      observer.disconnect();
      window.removeEventListener('storage', onPref);
      window.removeEventListener(PREF_WRITE_EVENT, onPref);
      sendProps.current = null;
    };
  }, [shared]);
  // Every render may change the sidebar: the throttle folds them, and an unchanged one is not sent.
  useEffect(() => {
    if (shared) sendProps.current?.();
  });

  // The chats alone, for the desktop's own lists (sidebar.publish).
  const send = useRef<((params: TPublish) => void) & { cancel: () => void }>(null);
  useEffect(() => {
    if (!shared) return;
    const call = throttle((params: TPublish) => {
      void nativeShell().then((native) => {
        if (native?.has('sidebar.publish'))
          void native.call('sidebar.publish', params).catch(() => undefined);
      });
    }, PUBLISH_MS);
    send.current = call;
    return () => {
      call.cancel();
      send.current = null;
    };
  }, [shared]);

  useEffect(() => {
    if (!shared || chats === null) return;
    send.current?.(publishOf(chats, projects, current));
  }, [shared, chats, projects, current]);
};
