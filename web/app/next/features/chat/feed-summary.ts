import { docPathsOf } from '@/next/features/chat/refs';
import type { FeedItem } from '@/next/features/chat/types';

export const runs = (item: FeedItem): boolean =>
  item.kind === 'turn' && item.turn.status === 'live' && !item.settled;

const empty: readonly FeedItem[] = [];

/** A single snapshot per mounted feed. Check every row identity: a reconnect, rewind or tool
 * result can replace a row anywhere, even when both ends of the list stayed the same. */
export function createFeedSummary() {
  let previous = empty;
  let keys: readonly string[] = [];
  let running = 0;
  let docsKey = '';
  return (input: readonly FeedItem[] | null) => {
    const items = input ?? empty;
    let newKeys = items.length !== previous.length;
    let newDocs = newKeys;
    let count = newKeys ? 0 : running;
    for (let i = 0; i < items.length; i++) {
      const row = items[i];
      if (items.length !== previous.length) {
        if (runs(row)) count++;
        continue;
      }
      const old = previous[i];
      if (old === row) continue;
      count += Number(runs(row)) - Number(runs(old));
      if (row.key !== old.key) newKeys = true;
      const before = old.kind === 'turn' ? old.turn : undefined;
      const after = row.kind === 'turn' ? row.turn : undefined;
      if (
        (before?.files !== after?.files && (before?.files.length || after?.files.length)) ||
        (before?.outputs !== after?.outputs && (before?.outputs?.length || after?.outputs?.length))
      )
        newDocs = true;
    }
    if (newKeys) keys = items.map((item) => item.key);
    if (newDocs) docsKey = [...docPathsOf(items)].join('\n');
    previous = items;
    running = count;
    return { keys, docsKey, running: count > 0 };
  };
}
