// The list of ChatGPT conversations of a machine, shared by the sidebar and the screens: loaded once, read again when
// a screen or the machine says it changed (a new chat, a rename, a delete, an answer kept).
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { watchFleet } from '@/next/core/fleet-watch';
import { createKeyedStore, useAll, useKey } from '@/next/core/store';
import { chatEventsUrl, loadChats, loadState, refusalCode, renameChat } from '@/next/features/chatgpt/api';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import { connectionStore } from '@/next/stores/connection';
import type { IGptChatSummary } from '@/next/features/chatgpt/model';
import type { MachineId } from '@/next/protocol/v2';

type List = readonly IGptChatSummary[];
const lists = createKeyedStore<MachineId, List>();
const denied = createKeyedStore<MachineId, true>();
const watchers = new Map<
  MachineId,
  { refs: number; read: () => void; block: () => void; stop: () => void }
>();
const listeners = new Set<() => void>();

export const useGptSession = () => useSyncExternalStore(onReadsForgotten, readGeneration, readGeneration);

// These are the machine's page guard codes. Quota, plan and provider
// failures (also HTTP 401/403) do not revoke access to saved history.
export function guardGptFailure(machine: MachineId, failure: unknown) {
  if (!['Unauthorized', 'Forbidden'].includes(refusalCode(failure))) return false;
  watchers.get(machine)?.block();
  return true;
}

export const useGptDenied = (machine: MachineId | null) => useKey(denied, machine) === true;
export const useGptDeniedMachines = () => useAll(denied, (store) => new Set(store.keys()));

/** One subscription per machine, shared by the sidebar, the open chat and the voice layer. */
function watchChats(machine: MachineId) {
  let pending: AbortController | null = null;
  const read = () => {
    pending?.abort();
    const request = new AbortController();
    pending = request;
    void loadChats(machine, request.signal).then(
      (list) => {
        if (request.signal.aborted) return;
        denied.delete(machine);
        // A newer detail or an acknowledged PATCH can outrun the list, even on a subsequent GET.
        // Keep only rows the machine still lists. Equal timestamps can carry a new running bit.
        const previous = new Map(lists.get(machine)?.map((row) => [row.id, row]));
        lists.set(
          machine,
          list.map((row) => {
            const old = previous.get(row.id);
            return old && old.createdAt === row.createdAt && old.updatedAt > row.updatedAt ? old : row;
          }),
        );
      },
      (failure: unknown) => {
        if (request.signal.aborted) return;
        // A network gap can keep the last list. A revoked page cannot.
        guardGptFailure(machine, failure);
      },
    );
  };
  read();
  const stream = watchFleet({ url: chatEventsUrl(machine), event: 'changed', refresh: read });
  const unlisten = connectionStore.subscribeKey(machine, () => {
    if (connectionStore.get(machine)?.k !== 'live' || document.visibilityState === 'hidden') return;
    // A rollout can close EventSource for good with a 502. Re-open it when the machine answers again.
    stream.nudge();
    read();
  });
  return {
    refs: 0,
    read,
    block: () => {
      pending?.abort();
      denied.set(machine, true);
      lists.delete(machine);
    },
    stop: () => {
      unlisten();
      stream.stop();
      pending?.abort();
      lists.delete(machine);
    },
  };
}

/** A local action may change both the chats and the available accounts. */
export const gptChatsChanged = (machine?: MachineId) => {
  if (machine !== undefined) return watchers.get(machine)?.read();
  for (const watcher of watchers.values()) watcher.read();
  for (const listener of listeners) listener();
};

/** The detail request may be the first to see a new name. Never insert a row the list has removed. */
export function noteGptDetail(
  machine: MachineId,
  chat: Pick<IGptChatSummary, 'id' | 'title' | 'updatedAt' | 'createdAt'>,
  running: boolean,
) {
  const list = lists.get(machine);
  const old = list?.find((row) => row.id === chat.id);
  if (!list || !old || old.createdAt !== chat.createdAt || old.updatedAt >= chat.updatedAt) return;
  lists.set(
    machine,
    list.map((row) =>
      row === old ? { ...row, title: chat.title, updatedAt: chat.updatedAt, running } : row,
    ),
  );
}

/** Both rename menus use the server's normalized title, then reconcile with the list (also on older runtimes). */
export async function renameGptChat(machine: MachineId, id: string, title: string): Promise<void> {
  const generation = readGeneration();
  const watcher = watchers.get(machine);
  const before = lists.get(machine)?.find((c) => c.id === id);
  const saved = await renameChat(machine, id, title).catch((failure: unknown) => {
    if (generation === readGeneration() && watcher === watchers.get(machine))
      guardGptFailure(machine, failure);
    throw failure;
  });
  const current = watchers.get(machine);
  if (!current || generation !== readGeneration()) return;
  const { title: kept, updatedAt } = saved;
  if (
    current === watcher &&
    saved.ok &&
    saved.id === id &&
    typeof kept === 'string' &&
    typeof updatedAt === 'number'
  ) {
    lists.patch(machine, (list) =>
      list?.map((row) =>
        row.id === id && (updatedAt > row.updatedAt || (row === before && updatedAt === row.updatedAt))
          ? { ...row, title: kept, updatedAt }
          : row,
      ),
    );
  }
  current.read();
}

function holdList(machine: MachineId) {
  const watcher = watchers.get(machine) ?? watchChats(machine);
  watchers.set(machine, watcher);
  watcher.refs += 1;
  return () => {
    watcher.refs -= 1;
    if (watcher.refs === 0 && watchers.get(machine) === watcher) {
      watchers.delete(machine);
      watcher.stop();
    }
  };
}

/** The machine's ChatGPT chats, newest first; null until read (and on a machine that has no such integration). */
export const useGptChats = (machine: MachineId | null, shellSession?: number): List | null => {
  const [owner] = useState(readGeneration);
  const generation = shellSession ?? owner;
  const own = generation === readGeneration() ? machine : null;
  useEffect(() => (own ? holdList(own) : undefined), [own, generation]);
  return useKey(lists, own) ?? null;
};

/** Keep background tabs current after a machine switch. Each machine has just one list even with many tabs. */
export function useGptTabMachines(machines: ReadonlySet<MachineId>): void {
  const session = useGptSession();
  const held = useRef(new Map<MachineId, () => void>());
  useEffect(() => {
    for (const [m, release] of held.current) {
      if (machines.has(m)) continue;
      release();
      held.current.delete(m);
    }
    for (const m of machines) if (!held.current.has(m)) held.current.set(m, holdList(m));
  }, [machines, session]);
  useEffect(() => {
    const all = held.current;
    return () => {
      for (const release of all.values()) release();
      all.clear();
    };
  }, [session]);
}

/** The tab strip reads all the lists already held by the page without opening any extra streams. */
export const useGptLists = () => useAll(lists, (s) => [...s.keys()].map((m) => [m, s.get(m)!] as const));

/** A ChatGPT account of the machine is signed in and may use its plan: the sidebar offers «ChatGPT» then. */
export const useGptSignedIn = (machine: MachineId | null): boolean => {
  const generation = useGptSession();
  const denied = useGptDenied(machine);
  const [on, setOn] = useState<{ machine: MachineId; on: boolean; generation: number } | null>(null);
  useEffect(() => {
    if (!machine || denied) return undefined;
    let asked = 0;
    const read = () => {
      const mine = ++asked;
      loadState(machine).then(
        (state) => {
          if (mine === asked && generation === readGeneration())
            setOn({ machine, generation, on: (state.accounts ?? []).some((a) => a.signedIn && a.planUse) });
        },
        () => {
          // A machine without the integration offers nothing.
        },
      );
    };
    read();
    listeners.add(read);
    return () => {
      asked += 1;
      listeners.delete(read);
    };
  }, [machine, generation, denied]);
  return !denied && on !== null && on.generation === generation && on.machine === machine && on.on;
};

// clearPersonData forgets the old account before React unmounts its last tabs.
// Abort their reads now. A later cleanup must leave the next account's watcher alone.
onReadsForgotten(() => {
  for (const watcher of watchers.values()) watcher.stop();
  watchers.clear();
  for (const machine of [...denied.keys()]) denied.delete(machine);
  listeners.clear();
});
