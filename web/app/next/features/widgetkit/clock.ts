// Live time of widgets: one shared clock that ticks every 15 s and on returning to the tab, so «через
// 12 мин», «идёт, ещё 8 мин» and «закончилась» change by themselves without a new message.
import { createContext, useContext, useSyncExternalStore } from 'react';

const listeners = new Set<() => void>();
let now = Date.now();
let timer: number | undefined;

function tick() {
  now = Date.now();
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  if (timer === undefined) {
    tick();
    timer = window.setInterval(tick, 15_000);
    document.addEventListener('visibilitychange', tick);
  }
  return () => {
    listeners.delete(listener);
    if (!listeners.size) {
      window.clearInterval(timer);
      timer = undefined;
      document.removeEventListener('visibilitychange', tick);
    }
  };
}

export const VirtualWidgetTime = createContext<number | undefined>(undefined);

const subscribeVirtual = () => () => {};

export function useWidgetClock(): number {
  const virtual = useContext(VirtualWidgetTime);
  return useSyncExternalStore(virtual === undefined ? subscribe : subscribeVirtual, () => virtual ?? now);
}

const MINUTE = 60_000;

export function parseTime(iso?: string): number | null {
  if (!iso) return null;
  const at = Date.parse(iso);
  return Number.isNaN(at) ? null : at;
}

/** «10:30» today, «вт 10:30» this week, «12 дек, 10:30» later. */
export function clockTime(at: number, current: number): string {
  const d = new Date(at);
  const hm = d.toLocaleTimeString('ru', { hour: '2-digit', minute: '2-digit' });
  const days = Math.abs(at - current) / (24 * 60 * MINUTE);
  if (new Date(current).toDateString() === d.toDateString()) return hm;
  if (days < 6) return `${d.toLocaleDateString('ru', { weekday: 'short' })} ${hm}`;
  return `${d.toLocaleDateString('ru', { day: 'numeric', month: 'short' })}, ${hm}`;
}

function plural(n: number, one: string, few: string, many: string) {
  const m10 = n % 10;
  const m100 = n % 100;
  if (m10 === 1 && m100 !== 11) return one;
  if (m10 >= 2 && m10 <= 4 && (m100 < 10 || m100 >= 20)) return few;
  return many;
}

/** «через 12 мин», «через 2 ч», «5 мин назад», «только что». */
export function relativeTime(at: number, current: number): string {
  const near = Math.round((at - current) / MINUTE);
  // What is still ahead is never «только что».
  const mins = at > current ? Math.max(1, near) : near;
  if (Math.abs(mins) < 1) return 'только что';
  const abs = Math.abs(mins);
  const text =
    abs < 60
      ? `${abs} мин`
      : abs < 24 * 60
        ? `${Math.round(abs / 60)} ч`
        : `${Math.round(abs / 1440)} ${plural(Math.round(abs / 1440), 'день', 'дня', 'дней')}`;
  return mins > 0 ? `через ${text}` : `${text} назад`;
}

export type TMeetingPhase = 'soon' | 'live' | 'past';

export function meetingState(
  start: number,
  end: number,
  current: number,
): { phase: TMeetingPhase; label: string } {
  if (current < start) return { phase: 'soon', label: relativeTime(start, current) };
  if (current < end)
    return { phase: 'live', label: `идёт, ещё ${Math.max(1, Math.round((end - current) / MINUTE))} мин` };
  return { phase: 'past', label: 'закончилась' };
}
