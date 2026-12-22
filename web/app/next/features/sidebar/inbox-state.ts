import { useSyncExternalStore } from 'react';
import { notePrefWrite } from '@/next/core/pref-write';
import type { ISidebarChat } from './types';

const KEY = 'hx-inbox';
// Positive = wake time, negative = archive through this activity timestamp.
type Marks = ReadonlyMap<string, number>;
const empty: Marks = new Map();
let cached: Marks | undefined;
const listeners = new Set<() => void>();
function snapshot(): Marks {
  if (cached) return cached;
  try {
    const rows: unknown = JSON.parse(localStorage.getItem(KEY) ?? '[]');
    cached = new Map(
      Array.isArray(rows)
        ? rows.filter(
            (row) => Array.isArray(row) && typeof row[0] === 'string' && Number.isSafeInteger(row[1]),
          )
        : [],
    );
  } catch {
    cached = empty;
  }
  return cached;
}
function subscribe(listener: () => void) {
  listeners.add(listener);
  const refresh = (e: StorageEvent) => {
    if (e.key !== KEY && e.key !== null) return;
    cached = undefined;
    listener();
  };
  window.addEventListener('storage', refresh);
  return () => {
    listeners.delete(listener);
    window.removeEventListener('storage', refresh);
  };
}
export const useInboxMarks = () => useSyncExternalStore(subscribe, snapshot, () => empty);

export function markChat(id: string, mark: number) {
  const next = new Map(snapshot());
  next.delete(id);
  if (mark) next.set(id, mark);
  const raw = JSON.stringify([...next]);
  // Do not silently drop older archives at the hub's per-preference limit.
  if (new TextEncoder().encode(raw).length > 32768) return false;
  try {
    localStorage.setItem(KEY, raw);
  } catch {
    return false;
  }
  cached = next;
  for (const listener of listeners) listener();
  notePrefWrite(KEY);
  return true;
}

export function partitionInbox(chats: readonly ISidebarChat[], marks: Marks, now: number) {
  const active: ISidebarChat[] = [];
  const archived: ISidebarChat[] = [];
  const later: ISidebarChat[] = [];
  const due = new Set<string>();
  for (const chat of chats) {
    const mark = marks.get(chat.id) ?? 0;
    const activity = Math.max(chat.lastActivityAt, chat.lastPromptAt);
    if (mark < 0 && activity <= -mark) archived.push(chat);
    else if (mark > now && chat.lastPromptAt < mark) later.push(chat);
    else {
      if (mark > 0 && activity < mark) due.add(chat.id);
      active.push(chat);
    }
  }
  later.sort((a, b) => (marks.get(a.id) ?? 0) - (marks.get(b.id) ?? 0));
  const order = new Map([...marks.keys()].map((id, i) => [id, i]));
  archived.sort((a, b) => (order.get(b.id) ?? 0) - (order.get(a.id) ?? 0));
  return { active, archived, later, due };
}

export function wakeTimes(now: number) {
  const d = new Date(now);
  const at = (days: number, hour: number) =>
    new Date(d.getFullYear(), d.getMonth(), d.getDate() + days, hour).getTime();
  return [now + 3600000, at(d.getHours() >= 19 ? 1 : 0, 19), at(1, 9), at((8 - d.getDay()) % 7 || 7, 9)];
}
