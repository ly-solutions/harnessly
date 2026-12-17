// How fast the boards' animations go in Sinopia: one choice for every design, kept in this browser. The
// board's own script slows them (internal/design/texts/client.js, `tk:anim-speed`).
import { useSyncExternalStore } from 'react';

export const ANIM_SPEEDS = [1, 0.5, 0.25, 0.1] as const;

const KEY = 'hx-design-anim-speed';

const read = (): number => {
  try {
    const kept = Number(localStorage.getItem(KEY));
    return ANIM_SPEEDS.find((speed) => speed === kept) ?? 1;
  } catch {
    return 1;
  }
};

const listeners = new Set<() => void>();
let speed: number | null = null;
const snapshot = (): number => (speed ??= read());
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

export const setAnimSpeed = (next: number): void => {
  speed = next;
  try {
    if (next === 1) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, String(next));
  } catch {
    // Private mode or full storage: the choice holds for this page.
  }
  for (const listener of [...listeners]) listener();
};

export const useAnimSpeed = (): number => useSyncExternalStore(subscribe, snapshot, () => 1);
