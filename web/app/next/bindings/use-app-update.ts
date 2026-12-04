// Whether the server serves a newer build than the page running here. An open tab or an installed app keeps its page
// for days and never sees a release unless it asks: it asks when it comes back to the screen, every ten minutes while
// shown and when the network comes back (a release restarts the machines). The page is the gateway's own copy, so «new»
// means really served. A build this browser already ran or reloaded for is not offered again for some hours: while a
// rollout is half done the address answers with two pages in turn, and the banner would come back after every reload.
import { useCallback, useEffect, useRef, useState } from 'react';
import { flushAppState } from '@/next/boot';
import { voiceNow } from '@/next/features/voice-live/field';
import {
  documentBlocksReload,
  entryScriptOf,
  entryScriptOfPage,
  isOfferableBuild,
  parseSeenBuilds,
  rememberBuild,
  type ISeenBuild,
} from '@/next/lib/app-update';
import { nativeShell, type INativeShell } from '@/next/lib/native/native';
import { messagesStore } from '@/next/stores/messages';
import { tabs as tabsStore } from '@/next/stores/tabs';
import { appBasePath } from '@/platform/config';

const CHECK_EVERY_MS = 10 * 60_000;
/** Focus, visibility and «online» come in bursts: one look at the server per this long is enough. */
const MIN_GAP_MS = 60_000;
const IDLE_MS = 60_000;
const IDLE_POLL_MS = 5_000;

const SEEN_KEY = 'harnessly.seen-builds';

const readSeen = (): ISeenBuild[] => {
  try {
    return parseSeenBuilds(localStorage.getItem(SEEN_KEY));
  } catch {
    return [];
  }
};

const writeSeen = (seen: ISeenBuild[]) => {
  try {
    localStorage.setItem(SEEN_KEY, JSON.stringify(seen));
  } catch {
    // Private mode or full storage: the banner works as before, without the memory.
  }
};

/** The entry script this page was loaded with; null when the page has none to compare (the dev server). */
const runningBuild = (): string | null =>
  entryScriptOf(
    Array.from(
      document.querySelectorAll<HTMLScriptElement>('script[type="module"][src]'),
      (s) => s.getAttribute('src') ?? '',
    ),
    document.baseURI,
  );

const safeToReload = () =>
  !documentBlocksReload(document) &&
  !voiceNow() &&
  !Array.from(messagesStore.values()).some(
    ({ state }) => state.k === 'submitting' || state.k === 'uploading',
  );

export const useAppUpdate = (path: string) => {
  const [available, setAvailable] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const [desktop, setDesktop] = useState<INativeShell>();
  const offered = useRef<string | null>(null);
  const activity = useRef(0);
  const reloading = useRef(false);
  const priorPath = useRef(path);

  useEffect(() => {
    let active = true;
    void nativeShell().then((shell) => {
      if (active && shell?.has('web.update.required')) setDesktop(shell);
    });
    return () => {
      active = false;
    };
  }, []);

  const check = useCallback(async () => {
    const running = runningBuild();
    if (!running) return;
    const response = await fetch(`${appBasePath()}/`, {
      cache: 'no-store',
      credentials: 'same-origin',
      headers: {
        accept: 'text/html',
        ...(desktop ? { 'X-Harnessly-Shell-Protocol': String(desktop.protocol) } : {}),
      },
    }).catch(() => null);
    if (desktop && response) {
      if (response.status === 426 && response.headers.get('X-Harnessly-Shell-Upgrade') === '1') {
        offered.current = null;
        setAvailable(false);
        await desktop.call('web.update.required', { required: true }).catch(() => {});
        return;
      }
      if (response.ok) await desktop.call('web.update.required', { required: false }).catch(() => {});
    }
    if (!response?.ok || !(response.headers.get('content-type') ?? '').includes('text/html')) return;
    const served = entryScriptOfPage(await response.text(), document.baseURI);
    const now = Date.now();
    const seen = rememberBuild(readSeen(), running, now);
    writeSeen(seen);
    if (!served || !isOfferableBuild(running, served, seen, now)) return;
    offered.current = served;
    setAvailable(true);
  }, [desktop]);

  const reload = useCallback(() => {
    if (offered.current) writeSeen(rememberBuild(readSeen(), offered.current, Date.now()));
    window.location.reload();
  }, []);

  const reloadDesktop = useCallback(
    async (navigated: boolean) => {
      if (!desktop || !offered.current || reloading.current || !safeToReload()) return;
      if (!navigated && (document.visibilityState !== 'visible' || Date.now() - activity.current < IDLE_MS))
        return;
      reloading.current = true;
      const lastInput = activity.current;
      const version = offered.current;
      try {
        tabsStore.flush();
        await flushAppState();
        if (activity.current === lastInput && offered.current === version && safeToReload()) reload();
      } finally {
        reloading.current = false;
      }
    },
    [desktop, reload],
  );

  useEffect(() => {
    if (!desktop) return;
    const noteActivity = () => {
      activity.current = Date.now();
    };
    noteActivity();
    const events = ['keydown', 'pointerdown', 'input', 'compositionstart'] as const;
    for (const event of events) document.addEventListener(event, noteActivity, true);
    const timer = window.setInterval(() => void reloadDesktop(false).catch(() => {}), IDLE_POLL_MS);
    return () => {
      window.clearInterval(timer);
      for (const event of events) document.removeEventListener(event, noteActivity, true);
    };
  }, [desktop, reloadDesktop]);

  useEffect(() => {
    const previous = priorPath.current;
    priorPath.current = path;
    if (path !== previous) void reloadDesktop(true).catch(() => {});
  }, [path, reloadDesktop]);

  useEffect(() => {
    let last = 0;
    const maybeCheck = () => {
      if (!desktop && document.visibilityState !== 'visible') return;
      const now = Date.now();
      if (now - last < MIN_GAP_MS) return;
      last = now;
      void check();
    };
    const onVisible = () => maybeCheck();
    const timer = window.setInterval(() => maybeCheck(), CHECK_EVERY_MS);
    document.addEventListener('visibilitychange', onVisible);
    window.addEventListener('focus', onVisible);
    window.addEventListener('online', onVisible);
    if (desktop) maybeCheck();
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
      window.removeEventListener('focus', onVisible);
      window.removeEventListener('online', onVisible);
    };
  }, [check, desktop]);

  return {
    available: !desktop && available && !dismissed,
    reload,
    dismiss: () => setDismissed(true),
  };
};
