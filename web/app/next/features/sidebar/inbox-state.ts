import { useSyncExternalStore } from 'react';
import { followStorage, notePrefWrite } from '@/next/core/pref-write';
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
  return () => {
    listeners.delete(listener);
  };
}
export const useInboxMarks = () => useSyncExternalStore(subscribe, snapshot, () => empty);

/** Marks several chats in one write; 0 takes a mark off. False when it could not be kept: then nothing changed. */
export function markChats(marks: Marks) {
  const next = new Map(snapshot());
  for (const [id, mark] of marks) {
    next.delete(id);
    if (mark) next.set(id, mark);
  }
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

export const markChat = (id: string, mark: number) => markChats(new Map([[id, mark]]));

type TPlace = 'active' | 'archived' | 'later';

/** What keeps a delegated chat in sight when the chat above it is put away: it works, or asks the person. */
const BUSY: ReadonlySet<ISidebarChat['status']> = new Set([
  'thinking',
  'background',
  'delegated',
  'limited',
  'waiting-machine',
  'question',
  'perm',
  'plan',
] as const);

/** The chat is in the archive by itself: it cannot go on. A pinned one stays where the person put it. */
export const isGone = (chat: ISidebarChat): boolean => !!chat.gone && !chat.pinned;

/**
 * The chats still in the list, the archived and the snoozed. A chat goes where the person marked it, and one that cannot
 * go on goes to the archive by itself. The chats it delegated go with it, under it (`kids`), unless they are busy: on
 * their own they would come up in the list as new rows.
 */
export function partitionInbox(chats: readonly ISidebarChat[], marks: Marks, now: number) {
  const active: ISidebarChat[] = [];
  const archived: ISidebarChat[] = [];
  const later: ISidebarChat[] = [];
  const due = new Set<string>();
  const kids = new Map<string, ISidebarChat[]>();
  const byId = new Map(chats.map((chat) => [chat.id, chat]));
  const parentOf = (chat: ISidebarChat) =>
    chat.parentId === undefined ? undefined : byId.get(chat.parentId);
  const places = new Map<string, TPlace>();
  const marked = (chat: ISidebarChat): TPlace | null => {
    const mark = marks.get(chat.id) ?? 0;
    const activity = Math.max(chat.lastActivityAt, chat.lastPromptAt);
    if (mark < 0 && activity <= -mark) return 'archived';
    if (mark > now && chat.lastPromptAt < mark) return 'later';
    if (mark > 0 && activity < mark) due.add(chat.id);
    return due.has(chat.id) ? 'active' : null;
  };
  const placeOf = (chat: ISidebarChat): TPlace => {
    const known = places.get(chat.id);
    if (known) return known;
    places.set(chat.id, 'active'); // a parent that names its own child ends here
    const parent = parentOf(chat);
    let place = marked(chat);
    if (place === null && parent) place = BUSY.has(chat.status) ? 'active' : placeOf(parent);
    place ??= isGone(chat) ? 'archived' : 'active';
    places.set(chat.id, place);
    return place;
  };
  for (const chat of chats) {
    const place = placeOf(chat);
    const parent = parentOf(chat);
    if (place === 'active') active.push(chat);
    else if (parent && placeOf(parent) === place) kids.set(parent.id, [...(kids.get(parent.id) ?? []), chat]);
    else (place === 'archived' ? archived : later).push(chat);
  }
  later.sort((a, b) => (marks.get(a.id) ?? 0) - (marks.get(b.id) ?? 0));
  // What the person put away last is first; what went by itself follows, the newest first.
  const order = new Map([...marks.keys()].map((id, i) => [id, i + 1]));
  archived.sort(
    (a, b) => (order.get(b.id) ?? 0) - (order.get(a.id) ?? 0) || b.lastActivityAt - a.lastActivityAt,
  );
  for (const list of kids.values()) list.sort((a, b) => a.createdAt - b.createdAt);
  return { active, archived, later, due, kids };
}

export function wakeTimes(now: number) {
  const d = new Date(now);
  const at = (days: number, hour: number) =>
    new Date(d.getFullYear(), d.getMonth(), d.getDate() + days, hour).getTime();
  return [now + 3600000, at(d.getHours() >= 19 ? 1 : 0, 19), at(1, 9), at((8 - d.getDay()) % 7 || 7, 9)];
}

followStorage(
  (key) => key === KEY || key === null,
  () => {
    cached = undefined;
    for (const listener of [...listeners]) listener();
  },
);
