// The cluster's own copy of the person's chats: the list of a machine that is switched off still comes from
// here, and a chat of such a machine is read from here, read-only. A machine that is live answers for itself; this
// copy never overrides it.
import { savingData } from '@/next/core/net/data-saver';
import { batch, createStore, useStore } from '@/next/core/store';
import { forgetResume } from '@/next/core/realtime/cursors';
import { gatewayPath } from '@/next/core/net/machine';
import { getPage, getPageIfChanged, type PageOutcome } from '@/next/core/net/http';
import { connectionStore } from '@/next/stores/connection';
import { keepRead, keptRead, onReadsRestored } from '@/next/stores/kept-reads';
import { convsCachedStore, convsLoadedStore } from '@/next/stores/conversations';
import { FROM_CENTRAL, mergeConversation, veilConversation } from '@/next/stores/conversation-merge';
import { showsTestChats } from '@/next/features/sidebar/test-chats';
import {
  CAPS_QUERY,
  parseCentral,
  type CentralChat,
  type CentralList,
  type Conversation,
  type MachineId,
  type Ms,
} from '@/next/protocol/v2';

const TIMEOUT_MS = 15_000;

export interface CentralView {
  /** The copy is on for this person. */
  enabled: boolean;
  /** Machines the cluster sees switched off. */
  off: ReadonlySet<MachineId>;
  /** The chats continued on another machine, by `movedKey`: the one list shows where they went on, not them. */
  moved: ReadonlySet<string>;
  /** The person's machines by the cluster's names, for a chat of a machine the page has no record of. */
  names: ReadonlyMap<MachineId, string>;
  /** The person's own machines the copy is on for: only their chats join the one list (their moves are the ones
   *  known). A machine the person reaches as an administrator is never here (#57). */
  on: ReadonlySet<MachineId>;
}

const NONE: CentralView = {
  enabled: false,
  off: new Set(),
  moved: new Set(),
  names: new Map(),
  on: new Set(),
};

export const movedKey = (machine: MachineId, conv: string): string => `${machine}/${conv}`;
export const centralStore = createStore<CentralView>(NONE);

/** Whether the machine is off by the cluster's word and the page has no live link to it. */
export function isMachineOff(m: MachineId | null): boolean {
  if (m === null) return false;
  const c = centralStore.get();
  return c.enabled && c.off.has(m) && connectionStore.get(m)?.k !== 'live';
}

/**
 * HRN-879, spec v10: whether the cluster keeps this machine's chats, so their history (the feed, older pages, a turn's
 * steps) is read from it whether the machine is on, off, starting or hung. The machine answers only for what the copy
 * does not have yet.
 */
export function keepsHistory(m: MachineId | null): boolean {
  if (m === null) return false;
  const c = centralStore.get();
  return c.enabled && c.on.has(m);
}

export const useCentral = (): CentralView => useStore(centralStore);

/** A chat of a switched-off machine is shown stopped and not resumable: nothing there can run it. */
export const asOffline = (c: Conversation): Conversation => ({
  ...c,
  state: { k: 'stopped', since: c.lastActivityAt as Ms, resumable: false },
  queue: { count: 0, paused: null },
  gate: null,
});

const looksOffline = (c: Conversation): boolean =>
  c.state.k === 'stopped' &&
  !c.state.resumable &&
  c.queue.count === 0 &&
  c.queue.paused === null &&
  c.gate === null;

/** The list as the cluster last gave it, with its entity tag: an answer that nothing changed carries no body. */
let held: { tag: string; includeTests: boolean; value: CentralList } | null = null;

/** The number of the last request for the list: only its answer is applied. */
let asked = 0;
let session = 0;
/** A merge anew was asked by a request whose answer was not applied; the next applied answer owes it. */
let remergeOwed = false;

/** Forgets the held list: the next request asks for the whole one. */
export function forgetCentralList(): void {
  // A request of the previous fleet or session may still be in flight.
  asked += 1;
  held = null;
  remergeOwed = false;
}

/** A new session starts from nothing: the copy is on again only by the cluster's word to it. */
export function resetCentral(): void {
  answered = false;
  session += 1;
  for (const { controller } of newestInFlight.values()) controller.abort();
  newestInFlight.clear();
  forgetCentralList();
  centralStore.set(NONE);
}

/**
 * Asks the cluster for the list, naming the one held. A list that has not changed is not applied again, unless
 * `remerge`: what the list is merged with on the page (the links) has changed, so the held one is merged anew.
 *
 * Only the answer to the last request is applied: one that comes after a later request was made describes an older
 * moment (the machines were live then, a chat had not moved yet) and is dropped, whatever it says.
 */
export async function refreshCentral(remerge = false): Promise<void> {
  asked += 1;
  const mine = asked;
  if (remerge) remergeOwed = true;
  const includeTests = showsTestChats();
  const res = await getPageIfChanged(
    gatewayPath(includeTests ? '/history/conversations?tests=1' : '/history/conversations'),
    parseCentral.list,
    TIMEOUT_MS,
    held && held.includeTests === includeTests ? held.tag : null,
  );
  if (mine !== asked) return;
  if ('same' in res) {
    const owed = remergeOwed;
    remergeOwed = false;
    if (owed && held) applyCentral(held.value);
    return;
  }
  if (!('ok' in res)) return;
  // A copy that was on does not go off within a session by one answer: the cluster answered so for a moment
  // it could not list the person's machines, and the page dropped to one machine's list, projects and favorites and
  // came back with the next answer. The answer is not kept, so the next ask is a full one.
  if (!res.value.enabled && centralStore.get().enabled) return;
  remergeOwed = false;
  held = res.tag ? { tag: res.tag, includeTests, value: res.value } : null;
  answered = true;
  applyCentral(res.value);
  // Kept on the device: offline, or before the hub answers, the sidebar draws the person's chats from it.
  keepRead(KEPT, res.value);
}

const KEPT = 'central-list';
/** The hub answered this page: what the device kept gives way for good. */
let answered = false;

/** The list the last page kept, drawn until the hub's own answer comes (and offline, instead of it). */
function seedKept(): void {
  if (answered) return;
  const raw = keptRead<unknown>(KEPT);
  if (raw === undefined) return;
  try {
    applyCentral(parseCentral.list(raw));
  } catch {
    // A kept answer this page cannot read is no answer.
  }
}
onReadsRestored(seedKept);

function applyCentral(list: CentralList): void {
  const { enabled, machines, conversations, moved = [], others = [] } = list;
  // #57: the machines the person administers are named and stated, but only the person's own are `on`.
  const named = [...machines, ...others];
  const off = new Set(named.filter((m) => m.state === 'offline').map((m) => m.id));
  batch(() => {
    centralStore.set({
      enabled,
      off,
      moved: new Set(moved.map((m) => movedKey(m.machineId, m.convId))),
      names: new Map(named.map((m) => [m.id, m.name])),
      on: new Set(machines.map((m) => m.id)),
    });
    if (!enabled) return;
    const byMachine = new Map<MachineId, Conversation[]>();
    for (const c of conversations) {
      if (!drawsFromCopy(c.machineId, off)) continue;
      let bucket = byMachine.get(c.machineId);
      if (!bucket) {
        bucket = [];
        byMachine.set(c.machineId, bucket);
      }
      bucket.push(c);
    }
    for (const [machine, list] of byMachine) {
      // Stopped only where nothing can run them; a machine that is starting or live keeps the copy's look until its list.
      const stopped = off.has(machine) && connectionStore.get(machine)?.k !== 'live';
      // A replay of convs can be empty, with no trailing snapshot. The machine must undo the stopped
      // state (and restore the queue and gate) even when no events were missed.
      if (stopped) forgetResume(machine, 'convs');
      for (const c of list) {
        // The copy only draws the chat until the machine speaks: by the rule of the merge any word of the machine
        // replaces it, and the copy does not replace what the machine said unless it knows of later activity. It is
        // kept at rev 0, since the rev the cluster holds is not one the machine's next word is compared with.
        const shown = mergeConversation({ ...c, rev: 0 }, FROM_CENTRAL);
        // With nothing to run it the chat is drawn stopped, whichever record stood; that look is the page's, so the
        // machine's list replaces it when the machine is back, even at the same rev.
        if (stopped && shown.machineId === machine)
          veilConversation(c.id, (have) => (looksOffline(have) ? have : asOffline(have)));
      }
      if (!convsLoadedStore.has(machine)) convsCachedStore.set(machine, true);
    }
  });
}

/** Whether a machine's chats are drawn from the copy: it is off by the cluster's word, or its own list has not come
 *  on this page yet (a machine that is starting, hung or only just switched off, which the cluster names offline
 *  45 s later). A live link's list is the machine's own word and replaces the copy as it comes. */
const drawsFromCopy = (m: MachineId, off: ReadonlySet<MachineId>): boolean => {
  if (connectionStore.get(m)?.k === 'live' && convsLoadedStore.has(m)) return false;
  return off.has(m) || !convsLoadedStore.has(m);
};

export function loadCentralChat(
  conv: string,
  before?: string,
  limit?: number,
  reader?: AbortSignal,
): Promise<PageOutcome<CentralChat>> {
  if (reader?.aborted) return Promise.resolve({ r: 'failed', code: 'network', status: null });
  const compact = savingData();
  const q = new URLSearchParams({ limit: String(limit ?? (compact ? 8 : 33)) });
  if (compact) q.set('saveData', '1');
  if (before) q.set('before', before);
  const mine = session;
  const read = async (controller: AbortController): Promise<PageOutcome<CentralChat>> => {
    // Headers can arrive in time while the body stalls. Bound the whole read so another visit
    // cannot keep joining a dead request. An explicit reload also aborts its predecessor.
    const timer = setTimeout(() => controller.abort(), TIMEOUT_MS);
    try {
      const result = await getPage(
        gatewayPath(`/history/conversations/${encodeURIComponent(conv)}?${q}&${CAPS_QUERY}`),
        parseCentral.chat,
        TIMEOUT_MS,
        controller.signal,
      );
      if (mine !== session) return { r: 'failed', code: 'network', status: null };
      if (controller.signal.aborted) return { r: 'failed', code: 'timeout', status: null };
      return result;
    } finally {
      clearTimeout(timer);
    }
  };
  if (before || limit !== undefined) return read(new AbortController());
  // The feed and its channel share the newest page until it finishes or the person asks again.
  const have = newestInFlight.get(conv);
  if (have && !have.controller.signal.aborted) return shareNewest(conv, have, reader);
  const controller = new AbortController();
  const promise = read(controller).finally(() => {
    if (newestInFlight.get(conv)?.controller === controller) newestInFlight.delete(conv);
  });
  const pending: NewestRead = { controller, promise, readers: 0 };
  newestInFlight.set(conv, pending);
  return shareNewest(conv, pending, reader);
}

interface NewestRead {
  controller: AbortController;
  promise: Promise<PageOutcome<CentralChat>>;
  readers: number;
}

const newestInFlight = new Map<string, NewestRead>();

// A caller without a signal needs the result until completion. A mounted
// screen and its channel can leave independently. Allow a synchronous
// remount to join before aborting the last reader's transfer.
function shareNewest(conv: string, pending: NewestRead, reader?: AbortSignal) {
  pending.readers += 1;
  if (reader) {
    const release = () => {
      pending.readers -= 1;
      if (pending.readers === 0)
        queueMicrotask(() => {
          if (pending.readers === 0 && newestInFlight.get(conv) === pending) cancelCentralChatRead(conv);
        });
    };
    reader.addEventListener('abort', release, { once: true });
    const detach = () => reader.removeEventListener('abort', release);
    void pending.promise.then(detach, detach);
  }
  return pending.promise;
}

export const cancelCentralChatRead = (conv: string): void => {
  newestInFlight.get(conv)?.controller.abort();
  newestInFlight.delete(conv);
};
