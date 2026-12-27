import { useEffect, useState } from 'react';
import { netStore, onBackOnline } from '@/next/offline/net';

// Keep the card and the position in its gallery after a failed read. A new img
// retries the original URL (including signed URLs) without altering its query.
const DELAYS = [1500, 5000] as const;

export function useImageRetry(src: string | null) {
  const [state, set] = useState({ src, round: 0, broken: false });
  if (state.src !== src) set({ src, round: 0, broken: false });
  const { round, broken } = state;
  useEffect(() => {
    if (!broken || !src || /^(blob:|data:)/.test(src)) return;
    const again = () =>
      set((current) => (current === state ? { src, round: round + 1, broken: false } : current));
    const stop = onBackOnline(again);
    const timer =
      round < DELAYS.length && netStore.get().online
        ? setTimeout(() => {
            if (netStore.get().online) again();
          }, DELAYS[round])
        : undefined;
    return () => {
      clearTimeout(timer);
      stop();
    };
  }, [state, broken, round, src]);
  return {
    broken,
    round,
    fail: () => set({ src, round, broken: true }),
    retry: () => set({ src, round: round + 1, broken: false }),
  };
}
