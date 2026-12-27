import { useSyncExternalStore } from 'react';

// Only an explicit toggle changes the pinned sidebar. Hover, route and the right pane are independent.
const KEY = 'hx-sidebar-collapsed';
const OLD_FULL_KEY = 'hx-sidebar-collapsed-full';
const listeners = new Set<() => void>();
let folded: boolean | undefined;

const read = (): boolean => {
  try {
    // Prefer the chat setting on upgrade. Keep a design-only choice when there was no chat setting.
    return (localStorage.getItem(KEY) ?? localStorage.getItem(OLD_FULL_KEY)) === '1';
  } catch {
    return false;
  }
};

const snapshot = () => (folded ??= read());

const notify = () => {
  for (const listener of [...listeners]) listener();
};

const onStorage = (event: StorageEvent) => {
  if (event.key !== KEY && event.key !== OLD_FULL_KEY && event.key !== null) return;
  folded = read();
  notify();
};

const subscribe = (listener: () => void) => {
  if (listeners.size === 0) window.addEventListener('storage', onStorage);
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) window.removeEventListener('storage', onStorage);
  };
};

export const toggleRail = () => {
  folded = !snapshot();
  try {
    localStorage.setItem(KEY, folded ? '1' : '0');
  } catch {
    // Keep the choice in this window when storage is unavailable.
  }
  notify();
};

export const useRail = (): boolean => useSyncExternalStore(subscribe, snapshot, () => false);
