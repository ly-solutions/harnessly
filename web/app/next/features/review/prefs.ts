// The review screen's view settings this browser remembers: two columns or one, and whether whitespace counts.
import { useSyncExternalStore } from 'react';
import { DIFF_LAYOUT, type TDiffLayout } from '@/next/features/pane/editor/diff-view';
import { followStorage } from '@/next/core/pref-write';

export interface IReviewPrefs {
  layout: TDiffLayout;
  ignoreWhitespace: boolean;
  /** The review column (card of the change, files, discussions): open or folded; null — the person never chose. */
  panel: boolean | null;
}

const KEY = 'hx.review.prefs';
export const DEFAULT_PREFS: IReviewPrefs = {
  layout: DIFF_LAYOUT.split,
  ignoreWhitespace: false,
  panel: null,
};

export const parsePrefs = (raw: string | null): IReviewPrefs => {
  if (!raw) return DEFAULT_PREFS;
  try {
    const value = JSON.parse(raw) as Partial<Record<keyof IReviewPrefs, unknown>>;
    return {
      layout: value.layout === DIFF_LAYOUT.inline ? DIFF_LAYOUT.inline : DIFF_LAYOUT.split,
      ignoreWhitespace: value.ignoreWhitespace === true,
      panel: typeof value.panel === 'boolean' ? value.panel : null,
    };
  } catch {
    return DEFAULT_PREFS;
  }
};

let current: IReviewPrefs | null = null;
const listeners = new Set<() => void>();

const read = (): IReviewPrefs => {
  if (current) return current;
  try {
    current = parsePrefs(window.localStorage.getItem(KEY));
  } catch {
    current = DEFAULT_PREFS;
  }
  return current;
};

export const setReviewPrefs = (patch: Partial<IReviewPrefs>) => {
  current = { ...read(), ...patch };
  try {
    window.localStorage.setItem(KEY, JSON.stringify(current));
  } catch {
    // Private mode or a full storage: the setting holds for this page.
  }
  for (const listener of [...listeners]) listener();
};

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

export const useReviewPrefs = (): IReviewPrefs => useSyncExternalStore(subscribe, read, () => DEFAULT_PREFS);

followStorage(
  (key) => key === KEY,
  () => {
    current = null;
    for (const listener of [...listeners]) listener();
  },
);
