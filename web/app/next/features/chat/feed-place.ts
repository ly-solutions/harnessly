// Where the reader stood in each chat's feed, so going to another chat and back returns them there. A place is a row
// (its key) and how far its top stood under the feed's top edge, not a scroll position: older turns that load above,
// pictures that come and lines that break anew move the pixels but not the row. At the bottom the place is the bottom:
// the feed opens there and follows what comes. Kept for the page's life and in this browser's localStorage, for a reload or a day later.

export const PLACE = { bottom: 'bottom', at: 'at' } as const;

export type TFeedPlace = { k: typeof PLACE.bottom } | { k: typeof PLACE.at; key: string; offset: number };

export const AT_BOTTOM: TFeedPlace = { k: PLACE.bottom };

const STORAGE_KEY = 'hx-feed-places';
/** The chats whose place is kept; the oldest goes first. */
export const MAX_PLACES = 200;

interface SavedPlace {
  place: TFeedPlace;
  machine?: string | null;
}

let places: Map<string, SavedPlace> | null = null;

export const isPlace = (raw: unknown): raw is TFeedPlace => {
  if (typeof raw !== 'object' || raw === null) return false;
  const p = raw as Record<string, unknown>;
  if (p.k === PLACE.bottom) return true;
  return p.k === PLACE.at && typeof p.key === 'string' && typeof p.offset === 'number';
};

const load = (): Map<string, SavedPlace> => {
  if (places) return places;
  places = new Map();
  try {
    const list: unknown = JSON.parse(window.localStorage.getItem(STORAGE_KEY) ?? '[]');
    if (Array.isArray(list))
      for (const item of list)
        if (Array.isArray(item) && typeof item[0] === 'string' && isPlace(item[1]))
          places.set(item[0], { place: item[1], machine: typeof item[2] === 'string' ? item[2] : null });
  } catch {
    // No storage or a broken entry: the places of this page only.
  }
  return places;
};

let saveTimer = 0;
const save = () => {
  window.clearTimeout(saveTimer);
  saveTimer = window.setTimeout(() => {
    try {
      // The first two fields are the format older pages know.
      window.localStorage.setItem(
        STORAGE_KEY,
        JSON.stringify([...load()].map(([id, v]) => [id, v.place, v.machine])),
      );
    } catch {
      // Private mode or a full storage: the places hold for this page.
    }
  }, 300);
};

/** The place the reader left `chat` at; the bottom for a chat not opened before. */
export const placeOf = (chat: string, machine?: string | null): TFeedPlace => {
  const saved = load().get(chat);
  if (!saved || (machine && saved.machine && saved.machine !== machine)) return AT_BOTTOM;
  return saved.place;
};

export const rememberPlace = (chat: string, place: TFeedPlace, machine?: string | null): void => {
  const map = load();
  const saved = map.get(chat);
  const was = saved?.place;
  if (
    was &&
    (!machine || saved?.machine === machine) &&
    was.k === place.k &&
    (place.k === PLACE.bottom || (was.k === PLACE.at && was.key === place.key && was.offset === place.offset))
  )
    return;
  // The latest chat goes last, so the oldest is the first to go.
  map.delete(chat);
  map.set(chat, { place, machine: machine ?? saved?.machine });
  while (map.size > MAX_PLACES) map.delete(map.keys().next().value as string);
  save();
};

/** Forgets every place (tests; a person who signs out). */
export const forgetPlaces = (): void => {
  places = new Map();
  try {
    window.clearTimeout(saveTimer);
    window.localStorage.removeItem(STORAGE_KEY);
  } catch {
    // Nothing to forget.
  }
};

export interface IRowBox {
  key: string;
  top: number;
  bottom: number;
}

/**
 * The reader's place among the drawn rows (in the order they stand), with the feed's top edge at `edge`: the first row
 * that reaches below the edge, and its top under it (negative when the row begins above). Null with no such row.
 */
export const placeAmong = (rows: Iterable<IRowBox>, edge: number): TFeedPlace | null => {
  for (const row of rows) if (row.bottom > edge) return { k: PLACE.at, key: row.key, offset: row.top - edge };
  return null;
};

/** How far to scroll so the row whose top is now at `rowTop` stands where the place says. */
export const scrollToPlace = (place: { offset: number }, rowTop: number, edge: number): number =>
  rowTop - edge - place.offset;
