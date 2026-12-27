// Window by turn. Even folded answers can contain tables, code and link cards.
// Keep measured spacers above and below the visible turns.

export const VIRTUAL_FROM = 64;
export const OVERSCAN = 16;
/** Move the window only when the viewport is getting close to its edge. */
export const RESERVE = 8;

/** Reconnects and rewinds can replace either edge of a kept window. A
 * missing key must not turn a small window into the entire transcript. */
export function rangeForKeys(
  keys: readonly string[],
  range: { startKey: string; endKey: string | null },
  positions?: ReadonlyMap<string, number>,
) {
  const locate = (key: string) => (positions ? (positions.get(key) ?? -1) : keys.indexOf(key));
  const first = locate(range.startKey);
  const last = range.endKey === null ? keys.length : locate(range.endKey) + 1;
  if (first >= 0 && last > first) return { start: first, end: last };
  if (first >= 0) return { start: first, end: Math.min(keys.length, first + 2 * OVERSCAN) };
  const end = last || keys.length;
  return { start: Math.max(0, end - 2 * OVERSCAN), end };
}
/** A folded turn with a short answer, before it is measured. */
export const ESTIMATED_TURN_PX = 160;

export interface IFeedWindow {
  start: number;
  end: number; // exclusive
  top: number; // px above the first drawn turn
  bottom: number; // px below the last drawn turn
  first: number; // the first turn in the viewport
  last: number; // the last turn in the viewport
}

export const FULL_WINDOW = (count: number): IFeedWindow => ({
  start: 0,
  end: count,
  top: 0,
  bottom: 0,
  first: 0,
  last: Math.max(0, count - 1),
});

const heightOf = (heights: ReadonlyMap<string, number>, key: string): number =>
  heights.get(key) ?? ESTIMATED_TURN_PX;

/** One height map per feed. Measurements invalidate only the suffix beginning at
 * the changed row. An order change rebuilds the key index, retaining known heights. */
export class HeightCache {
  private heights = new Map<string, number>();
  private keys: readonly string[] = [];
  private positions = new Map<string, number>();
  private offsets = [0];

  get(key: string) {
    return this.heights.get(key);
  }

  set(key: string, height: number) {
    if (this.get(key) === height) return;
    this.heights.set(key, height);
    const at = this.positions.get(key);
    if (at !== undefined && at + 1 < this.offsets.length) this.offsets.length = at + 1;
  }

  layout(keys: readonly string[]) {
    if (keys !== this.keys) {
      this.keys = keys;
      this.positions = new Map();
      for (let i = 0; i < keys.length; i++) if (!this.positions.has(keys[i])) this.positions.set(keys[i], i);
      this.offsets = [0];
    }
    for (let i = this.offsets.length - 1; i < keys.length; i++)
      this.offsets.push(this.offsets[i] + (this.get(keys[i]) ?? ESTIMATED_TURN_PX));
    return { positions: this.positions, offsets: this.offsets };
  }

  spacers(keys: readonly string[], range: { startKey: string; endKey: string | null } | null) {
    const { positions, offsets } = this.layout(keys);
    const { start, end } = range
      ? rangeForKeys(keys, range, positions)
      : { start: Math.max(0, keys.length - 2 * OVERSCAN), end: keys.length };
    return { start, end, top: offsets[start], bottom: offsets[keys.length] - offsets[end] };
  }

  /** Only discard retired keys after React commits the new order. */
  retain(keys: readonly string[]) {
    const { positions } = this.layout(keys);
    for (const key of this.heights.keys()) if (!positions.has(key)) this.heights.delete(key);
  }
}

/** First boundary strictly beyond the top, or at/after the bottom. */
const boundary = (offsets: readonly number[], pixel: number, strict: boolean) => {
  let lo = 0;
  let hi = offsets.length;
  while (lo < hi) {
    const mid = Math.floor((lo + hi) / 2);
    if (offsets[mid] < pixel || (strict && offsets[mid] === pixel)) lo = mid + 1;
    else hi = mid;
  }
  return lo;
};

export const indexedWindow = (
  offsets: readonly number[],
  scrollTop: number,
  viewport: number,
  offset = 0,
): IFeedWindow => {
  const count = offsets.length - 1;
  if (count < VIRTUAL_FROM) return FULL_WINDOW(count);
  const from = Math.max(0, scrollTop - offset);
  const first = Math.min(count - 1, boundary(offsets, from, true) - 1);
  const last = Math.max(first, Math.min(count - 1, boundary(offsets, from + viewport, false) - 1));
  const start = Math.max(0, first - OVERSCAN);
  const end = Math.min(count, last + OVERSCAN + 1);
  return { start, end, top: offsets[start], bottom: offsets[count] - offsets[end], first, last };
};

/** Standalone calculation for a snapshot without an incremental cache. */
export const feedWindow = (
  keys: readonly string[],
  heights: ReadonlyMap<string, number>,
  scrollTop: number,
  viewport: number,
  offset = 0,
): IFeedWindow => {
  if (keys.length < VIRTUAL_FROM) return FULL_WINDOW(keys.length);
  const offsets = [0];
  for (const key of keys) offsets.push(offsets[offsets.length - 1] + heightOf(heights, key));
  return indexedWindow(offsets, scrollTop, viewport, offset);
};

/** The drawn range [start, end) still has RESERVE turns on each side of the viewport (or reaches the list's edge). */
export const coversWindow = (start: number, end: number, next: IFeedWindow, count: number): boolean =>
  // An open end follows each appended turn. Without a high-water mark it can
  // cover the viewport forever while retaining every row since the chat opened.
  (end !== count || end - start <= next.end - next.start + 2 * OVERSCAN) &&
  (start === 0 || next.first - start >= RESERVE) &&
  (end === count || end - 1 - next.last >= RESERVE);

/** A new window is worth a render only when the drawn range changes. */
export const sameWindow = (a: IFeedWindow, b: IFeedWindow): boolean =>
  a.start === b.start && a.end === b.end && Math.abs(a.top - b.top) < 1 && Math.abs(a.bottom - b.bottom) < 1;

/** The window that keeps the newest turns drawn: where a feed opens (at its bottom). */
export const bottomWindow = (keys: readonly string[], heights: ReadonlyMap<string, number>): IFeedWindow => {
  const count = keys.length;
  if (count < VIRTUAL_FROM) return FULL_WINDOW(count);
  const start = Math.max(0, count - OVERSCAN * 2);
  let top = 0;
  for (let index = 0; index < start; index += 1) top += heightOf(heights, keys[index]);
  return { start, end: count, top, bottom: 0, first: count - 1, last: count - 1 };
};
