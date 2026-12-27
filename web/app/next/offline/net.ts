// Whether this device reaches the app's server at all: the one word on «offline» the whole page shares. The
// browser's own flag says only that a network is there, not that the server is (a dead VPN, a hotel portal, a server
// down), so a «yes» from the browser is checked with a small request, and a request of the page that found no network
// asks for that check too. Going offline and back changes this store only: nothing reloads, nothing is thrown away.

import { savingData } from '@/next/core/net/data-saver';
import { createStore, useStore } from '@/next/core/store';
import { offlineBase } from '@/next/offline/client';

export interface INet {
  online: boolean;
  /** When the device went offline last (page ms), 0 while it never did. */
  since: number;
}

export const netStore = createStore<INet>({ online: true, since: 0 });

/** How often an offline device asks the server again, ms. */
export const PROBE_EVERY_MS = 10_000;
/** A probe that has no answer in this long counts as none. */
export const PROBE_TIMEOUT_MS = 5000;
const START_PROBE_MS = 1500;
// Allow a quiet socket one heartbeat (15 s) before declaring the entire device offline.
const RECENT_MS = 18_000;

export interface INetEnv {
  browserOnline: () => boolean;
  /** Resolves true when the server answered anything at all (a sign-in redirect is an answer). */
  reach: () => Promise<boolean>;
  on: (event: 'online' | 'offline' | 'visible', fn: () => void) => () => void;
  setTimeout: (fn: () => void, ms: number) => unknown;
  clearTimeout: (handle: unknown) => void;
  now: () => number;
}

const browserEnv = (): INetEnv => ({
  browserOnline: () => (typeof navigator === 'undefined' ? true : navigator.onLine !== false),
  reach: async () => {
    const ctrl = new AbortController();
    const cut = setTimeout(() => ctrl.abort(), savingData() ? 10_000 : PROBE_TIMEOUT_MS);
    try {
      // The query keeps the service worker out of it: only the network answers a probe.
      await fetch(`${offlineBase()}manifest.json?probe=${Date.now()}`, {
        cache: 'no-store',
        priority: 'high',
        redirect: 'manual',
        credentials: 'same-origin',
        signal: ctrl.signal,
      });
      return true;
    } catch {
      return false;
    } finally {
      clearTimeout(cut);
    }
  },
  on: (event, fn) => {
    if (typeof window === 'undefined') return () => {};
    if (event === 'visible') {
      const onVis = () => {
        if (document.visibilityState === 'visible') fn();
      };
      document.addEventListener('visibilitychange', onVis);
      return () => document.removeEventListener('visibilitychange', onVis);
    }
    window.addEventListener(event, fn);
    return () => window.removeEventListener(event, fn);
  },
  setTimeout: (fn, ms) => setTimeout(fn, ms),
  clearTimeout: (h) => clearTimeout(h as ReturnType<typeof setTimeout>),
  now: () => Date.now(),
});

let env: INetEnv | null = null;
let timer: unknown = null;
let probing: Promise<void> | null = null;
let stops: (() => void)[] = [];
let lastAnswer = -Infinity;
let confirmAfter: number | null = null;

const setOnline = (online: boolean) => {
  const was = netStore.get();
  if (was.online === online) return;
  netStore.set({ online, since: online ? was.since : (env?.now() ?? Date.now()) });
};

const plan = (ms: number) => {
  if (!env) return;
  if (timer !== null) env.clearTimeout(timer);
  timer = env.setTimeout(() => {
    timer = null;
    void checkNet();
  }, ms);
};

/** A server reply or a live frame beats a browser hint and any older probe, even one still in flight. */
export function noteAnswer(): void {
  if (!env) return;
  lastAnswer = env.now();
  confirmAfter = null;
  if (timer !== null) env.clearTimeout(timer);
  timer = null;
  probing = null;
  setOnline(true);
}

/** Coalesce probes. A slow manifest alone must never put a working chat or design into offline mode. */
export function checkNet(): Promise<void> {
  const e = env;
  if (!e) return Promise.resolve();
  if (probing) return probing;
  const attempt = e.reach().then((ok) => {
    if (probing !== attempt) return;
    probing = null;
    if (ok) return noteAnswer();
    if (netStore.get().online) {
      // Even an OS 'offline' event can be a Wi-Fi handover. Require another failed probe
      // *after* the grace period. A burst of browser events cannot consume it early.
      const now = e.now();
      confirmAfter ??= Math.max(now + (savingData() ? 5000 : 3000), lastAnswer + RECENT_MS);
      if (confirmAfter > now) return plan(confirmAfter - now);
    }
    setOnline(false);
    plan(PROBE_EVERY_MS);
  });
  probing = attempt;
  return attempt;
}

/** One machine going away is not a device outage. Let a recent reply expire before probing the whole site. */
export function noteNoAnswer(): void {
  if (!env || !netStore.get().online || timer !== null || probing) return;
  const left = lastAnswer + RECENT_MS - env.now();
  if (left > 0) plan(left);
  else void checkNet();
}

/** Starts watching the network; returns the stop. Tests pass their own environment. */
export function startNet(given?: INetEnv): () => void {
  stopNet();
  const e = (env = given ?? browserEnv());
  stops = [
    e.on('offline', () => void checkNet()),
    e.on('online', () => void checkNet()),
    e.on('visible', () => {
      if (!netStore.get().online) void checkNet();
    }),
  ];
  // During a constrained start give the real bootstrap reads first use of the connection.
  if (savingData() && e.browserOnline() && netStore.get().online) plan(START_PROBE_MS);
  else void checkNet();
  return stopNet;
}

export function stopNet(): void {
  for (const s of stops) s();
  stops = [];
  if (env && timer !== null) env.clearTimeout(timer);
  timer = null;
  env = null;
  probing = null;
  lastAnswer = -Infinity;
  confirmAfter = null;
}

/** True while the device does not reach the server. */
export const useOffline = (): boolean => !useStore(netStore).online;

/**
 * Calls `fn` each time the device is back: the server answers again. The browser's own «online» comes too late or never
 * when only the server was out of reach (a VPN back up), so a page that waits for the network listens here as well.
 */
export function onBackOnline(fn: () => void): () => void {
  let was = netStore.get().online;
  return netStore.subscribe(() => {
    const now = netStore.get().online;
    if (now && !was) fn();
    was = now;
  });
}
