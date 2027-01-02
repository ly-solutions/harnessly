// HRN-879, spec v10: reading goes through the hub, the machine is only for what is live. A chat opened on a machine
// whose chats the cluster keeps, with nothing of it kept in the page, is drawn from the cluster's copy first; the
// machine's channel is asked only after it, from the copy's newest entry (a snapshot "after"), not for its whole tail.

import { noteLastEntry, resumeOf } from '@/next/core/realtime/cursors';
import { batch } from '@/next/core/store';
import { isMachineOff, keepsHistory, loadCentralChat } from '@/next/stores/central';
import { feedStore, importCentralFeed, reloadStore } from '@/next/stores/conversation';
import { conversationsStore } from '@/next/stores/conversations';
import { readGeneration } from '@/next/stores/kept-reads';
import { hasFeature } from '@/next/stores/machines';
import type { CentralChat, Channel, ConvId, MachineId } from '@/next/protocol/v2';

/** How long the machine's channel waits for the copy: past it, the machine sends its whole snapshot as before. */
export const CENTRAL_FIRST_MS = 3_000;

/** Reopening a live feed resumes its own socket. The copy cannot improve that
 * feed, even when it is empty and therefore has no last entry id. */
export function hasLiveFeed(m: MachineId, conv: ConvId): boolean {
  const feed = feedStore.get(conv);
  return feed?.machineId === m && feed.loaded && feed.source === 'live';
}

/** Recheck the destination after the GET. A move can happen while its body is in flight. */
export function ownsCentralPage(m: MachineId, conv: ConvId, page: CentralChat): boolean {
  const record = conversationsStore.get(conv);
  const feed = feedStore.get(conv);
  return (
    keepsHistory(m) &&
    page.machineId === m &&
    page.conversation.id === conv &&
    (!record || record.machineId === m) &&
    (!feed || feed.machineId === m)
  );
}

/**
 * Whether the machine's channel of the chat waits for the copy: it keeps the machine's chats, the page nothing of it,
 * and the machine's snapshot after an entry carries the turns from that entry's on (snapshot-after). An older runtime
 * sends only the turns later entries touch: a turn the copy saw running would stay running on the page, so such a
 * machine sends its whole snapshot as before.
 */
export function waitsForCentral(m: MachineId, conv: ConvId): boolean {
  return (
    keepsHistory(m) &&
    hasFeature(m, 'snapshot-after') &&
    !hasLiveFeed(m, conv) &&
    !resumeOf(m, `conv:${conv}` as Channel).lastEntryId
  );
}

/**
 * Reads the chat's page from the copy (the same request the chat's feed makes) and notes its newest entry as where the
 * machine's channel goes on from. A copy that does not answer in time, has nothing, or a machine that is off notes
 * nothing: the channel then asks for the whole snapshot.
 */
export async function noteCentralCursor(
  m: MachineId,
  conv: ConvId,
  waitMs = CENTRAL_FIRST_MS,
  signal?: AbortSignal,
): Promise<void> {
  if (signal?.aborted) return;
  const generation = readGeneration();
  const reload = reloadStore.get(conv);
  const reader = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let stop!: () => void;
  const late = new Promise<null>((resolve) => {
    stop = () => resolve(null);
    timer = setTimeout(stop, waitMs);
    signal?.addEventListener('abort', stop, { once: true });
  });
  try {
    const res = await Promise.race([loadCentralChat(conv, undefined, undefined, reader.signal), late]);
    if (
      !res ||
      !('ok' in res) ||
      signal?.aborted ||
      generation !== readGeneration() ||
      reload !== reloadStore.get(conv) ||
      !ownsCentralPage(m, conv, res.value) ||
      isMachineOff(m)
    )
      return;
    const ch = `conv:${conv}` as Channel;
    if (resumeOf(m, ch).lastEntryId) return;
    const last = res.value.entries.findLast((e) => !e.id.startsWith('live:'));
    if (!last) return;
    // Voice and background channels can be opened without a mounted feed.
    // A snapshot "after" is safe only when its base is actually present.
    batch(() => {
      if (importCentralFeed(conv, m, res.value)) noteLastEntry(m, ch, last.id);
    });
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', stop);
    // At the deadline the mounted feed can still use the body, even if the
    // socket already proceeded with a full snapshot.
    reader.abort();
  }
}
