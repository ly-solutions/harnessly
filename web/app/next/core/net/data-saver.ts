// Device-local, outside synced preferences: a laptop on in-flight Wi-Fi and a phone can use different links.
import { createStore, useStore } from '@/next/core/store';

const KEY = 'hx-data-saver';

function read(): boolean {
  try {
    const saved = window.localStorage.getItem(KEY);
    if (saved !== null) return saved === '1';
  } catch {
    // A private window can still change its own mode.
  }
  if (typeof navigator === 'undefined') return false;
  return (navigator as Navigator & { connection?: { saveData?: boolean } }).connection?.saveData === true;
}

const mode = createStore(read());

export const savingData = mode.get;
export const useDataSaver = () => useStore(mode);

export function setDataSaver(on: boolean): void {
  mode.set(on);
  try {
    window.localStorage.setItem(KEY, on ? '1' : '0');
  } catch {
    // Keep this page's choice.
  }
}

if (typeof window !== 'undefined')
  window.addEventListener('storage', (event) => {
    if (event.key === KEY || event.key === null) mode.set(read());
  });
