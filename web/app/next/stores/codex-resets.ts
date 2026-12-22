// The news of Codex resets, one for the page: asked while something shows it, and no oftener than the server itself
// asks (it keeps one answer for everybody for half an hour). The browser never asks the site the news is from.
import { useEffect } from 'react';
import { clusterApi } from '@/next/core/net/machine';
import { createStore, useStore } from '@/next/core/store';
import { readResetNews, type IResetNews } from '@/next/features/limits/resets';

const ASK_EVERY_MS = 30 * 60_000;
/** After a failure the page tries again sooner: the hub may have been restarting. */
const RETRY_MS = 5 * 60_000;

/** Null: nothing is known, the installation asks nobody, or its server is older than the news. */
export const resetNewsStore = createStore<IResetNews | null>(null);

let nextAt = 0;
let asking: Promise<void> | null = null;

const ask = async (): Promise<void> => {
  try {
    const res = await fetch(clusterApi('/codex-resets'), { credentials: 'same-origin' });
    if (!res.ok) throw new Error(`status ${res.status}`);
    resetNewsStore.set(readResetNews(await res.json()));
    nextAt = Date.now() + ASK_EVERY_MS;
  } catch {
    // The last news stays: it says itself when it was checked.
    nextAt = Date.now() + RETRY_MS;
  }
};

const look = (): void => {
  if (document.hidden || asking !== null || Date.now() < nextAt) return;
  asking = ask().finally(() => {
    asking = null;
  });
};

const LOOK_MS = 60_000;

/** The news, kept fresh while the caller is on the page and `on`. */
export const useResetNews = (on = true): IResetNews | null => {
  useEffect(() => {
    if (!on) return;
    look();
    const timer = window.setInterval(look, LOOK_MS);
    document.addEventListener('visibilitychange', look);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', look);
    };
  }, [on]);
  const news = useStore(resetNewsStore);
  return on ? news : null;
};

/** Forgets the news (tests). */
export const dropResetNews = (): void => {
  nextAt = 0;
  asking = null;
  resetNewsStore.set(null);
};
