// What survives F5 (spec §6): composer drafts, outgoing messages the runtime has not shown yet, and the last twelve
// chats (six turns each, enough to read them offline) with the sidebar's list of the active machine, so the
// first frame after a reload draws before the network, the list together with the feed. IndexedDB, every call in
// try/catch: in a private window or with storage blocked the page works the same, it only forgets on reload.

import { pageClock } from '@/next/core/clock';
import { onLibraryView, restoreLibraryView, type KeptLibraryView } from '@/next/stores/library-views';
import { onKeepRead, restoreReads } from '@/next/stores/kept-reads';
import { setResume } from '@/next/core/realtime/cursors';
import { batch } from '@/next/core/store';
import {
  onRecentChange,
  recentConversations,
  STORED_CHATS,
  STORED_TURNS,
  touchConversation,
} from '@/next/stores/cache';
import {
  backgroundStore,
  cachedResume,
  entryStore,
  gatesStore,
  queueStore,
  exportFeed,
  feedStore,
  importFeed,
  turnStore,
  type CachedFeed,
} from '@/next/stores/conversation';
import {
  conversationsStore,
  convsCachedStore,
  convsLoadedStore,
  byActivity,
} from '@/next/stores/conversations';
import { FROM_CACHE, mergeConversation } from '@/next/stores/conversation-merge';
import { draftsStore, emptyDraft, type Draft, type DraftKey } from '@/next/stores/drafts';
import { stashStore, type StashItem } from '@/next/stores/stash';
import { draftBaseStore, type DraftBase } from '@/next/stores/draft-sync';
import { defaultCwdStore, projectKey, projectsStore } from '@/next/stores/projects';
import {
  convMessagesStore,
  isTerminal,
  messagesStore,
  putLocal,
  type MessageView,
} from '@/next/stores/messages';
import { resumeOf } from '@/next/core/realtime/cursors';
import type { Conversation, ConvId, MachineId, Project } from '@/next/protocol/v2';

export type Area = 'drafts' | 'outbox' | 'feeds' | 'convs' | 'stash' | 'library' | 'reads';
const AREAS: Area[] = ['drafts', 'outbox', 'feeds', 'convs', 'stash', 'library', 'reads'];

/** A key-value store per area; never throws, a failure reads as nothing. */
export interface KV {
  get<T>(area: Area, key: string): Promise<T | undefined>;
  set(area: Area, key: string, value: unknown): Promise<void>;
  del(area: Area, key: string): Promise<void>;
  all<T>(area: Area): Promise<[string, T][]>;
  close?(): void;
}

export function memoryKV(): KV & { dump(): Record<Area, Map<string, unknown>> } {
  const data: Record<Area, Map<string, unknown>> = {
    drafts: new Map(),
    outbox: new Map(),
    feeds: new Map(),
    convs: new Map(),
    stash: new Map(),
    library: new Map(),
    reads: new Map(),
  };
  const clone = <T>(v: T): T => (v === undefined ? v : (JSON.parse(JSON.stringify(v)) as T));
  return {
    get: async (a, k) => clone(data[a].get(k)) as never,
    set: async (a, k, v) => void data[a].set(k, clone(v)),
    del: async (a, k) => void data[a].delete(k),
    all: async (a) => [...data[a].entries()].map(([k, v]) => [k, clone(v)]) as never,
    dump: () => data,
  };
}

/** The person whose browser data this is when the runtime does not name one (standalone). */
export const LOCAL_PERSON = 'local';

/** One IndexedDB per person: a drafts, outbox or cached chat of one account is never read as another's. */
export const dbNameOf = (person: string): string => `hx-next:${person}`;

export function idbKV(name = dbNameOf(LOCAL_PERSON)): KV {
  let db: Promise<IDBDatabase | null> | null = null;
  const open = () => {
    if (db) return db;
    const opening = new Promise<IDBDatabase | null>((resolve) => {
      try {
        const req = indexedDB.open(name, 5);
        req.onupgradeneeded = () => {
          for (const a of AREAS)
            if (!req.result.objectStoreNames.contains(a)) req.result.createObjectStore(a);
        };
        let blocked = false;
        req.onsuccess = () => {
          const connection = req.result;
          // A blocked upgrade may eventually succeed after we gave up.
          if (blocked) return connection.close();
          connection.onversionchange = () => {
            if (db === opening) db = null;
            connection.close();
          };
          resolve(connection);
        };
        req.onerror = () => resolve(null);
        req.onblocked = () => {
          blocked = true;
          resolve(null);
        };
      } catch {
        resolve(null);
      }
    });
    db = opening;
    // A transient failure must not disable later operations. Never clear a newer handle.
    void opening.then((connection) => {
      if (!connection && db === opening) db = null;
    });
    return opening;
  };
  const run = async <T>(area: Area, mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T>) => {
    const d = await open();
    if (!d) return undefined;
    return new Promise<T | undefined>((resolve) => {
      try {
        const req = fn(d.transaction(area, mode).objectStore(area));
        req.onsuccess = () => resolve(req.result);
        req.onerror = () => resolve(undefined);
      } catch {
        resolve(undefined);
      }
    });
  };
  return {
    get: (a, k) => run(a, 'readonly', (s) => s.get(k)),
    set: async (a, k, v) => void (await run(a, 'readwrite', (s) => s.put(v, k))),
    del: async (a, k) => void (await run(a, 'readwrite', (s) => s.delete(k))),
    async all<T>(a: Area) {
      const d = await open();
      if (!d) return [];
      // Another tab can replace one draft with another between two reads,
      // even when the row count stays the same. Take a single snapshot.
      return new Promise<[string, T][]>((resolve) => {
        try {
          const tx = d.transaction(a, 'readonly');
          const store = tx.objectStore(a);
          const keys = store.getAllKeys();
          const values = store.getAll();
          tx.oncomplete = () => {
            const rows = values.result as T[];
            resolve(
              keys.result.length === rows.length ? keys.result.map((k, i) => [String(k), rows[i]!]) : [],
            );
          };
          tx.onabort = tx.onerror = () => resolve([]);
        } catch {
          resolve([]);
        }
      });
    },
    close() {
      void db?.then((d) => d?.close());
      db = null;
    },
  };
}

export const DRAFT_DELAY_MS = 300;
/** The cached chats and the lists are written no more often than this; leaving the page writes them at once. */
export const FEEDS_DELAY_MS = 5000;
export const CONVS_DELAY_MS = 5000;
/** A cached chat nobody wrote for this long is let go, whichever window kept it. */
export const FEED_KEPT_MS = 14 * 24 * 3600_000;
/** How many cached chats IndexedDB holds at most, the most recently written ones (several windows keep their own). */
export const FEEDS_KEPT_MAX = STORED_CHATS * 4;
/** The kept chats are looked through for the old ones no more often than this. */
const FEEDS_SWEEP_MS = 10 * 60_000;
/** The sidebar's list is kept for this many chats, the most recent ones. */
export const STORED_LIST = 300;
/** How many cards of a machine's Sinopia library are kept for the next page, and how soon after it showed. */
export const STORED_LIBRARY = 500;
export const LIBRARY_DELAY_MS = 2000;
/** A kept read (stores/kept-reads.ts) is written this long after its last answer, and only up to READ_MAX_BYTES. */
export const READS_DELAY_MS = 1000;
export const READ_MAX_BYTES = 512 * 1024;

/** The sidebar's list of the active machine as its snapshot last showed it. */
export interface CachedList {
  machineId: MachineId;
  conversations: Conversation[];
  projects: Project[];
  defaultCwd: string | null;
}
/** The key of the one list an older page kept (the active machine's); now each machine's is under listKeyOf. */
const LIST_KEY = 'list';
const listKeyOf = (m: MachineId): string => `${LIST_KEY}:${m}`;

/** A draft as IndexedDB keeps it: the field and, once the machine has it, the revision its text came from. */
type KeptDraft = Draft & { base?: Omit<DraftBase, 'attachments'> & Partial<Pick<DraftBase, 'attachments'>> };

/** A cached chat with the messages the runtime has shown for it: their states live in the snapshot only, like the gates. */
type KeptFeed = CachedFeed & {
  /** Its place among the recent chats of the page that wrote it (an older page ordered by it). */
  rank: number;
  /** When it was written (unix ms); absent in what an older page kept. */
  at?: number;
  messages?: MessageView[];
};

/** The kept chats this page takes back: the STORED_CHATS written last, the least recent of them first. */
export const feedsToRestore = (kept: readonly KeptFeed[]): KeptFeed[] => {
  // What an older page kept has no time and is ordered by its rank, behind everything that has one.
  const order = (f: KeptFeed) => f.at ?? -1 - f.rank;
  return [...kept]
    .sort((a, b) => order(b) - order(a))
    .slice(0, STORED_CHATS)
    .reverse();
};

/**
 * The kept chats to let go: the ones past FEED_KEPT_MS and the ones beyond the FEEDS_KEPT_MAX written last. A record
 * without a time (an older page's) goes when this page does not keep that chat itself.
 */
export const feedsToDrop = (
  kept: readonly (readonly [string, Pick<KeptFeed, 'at'>])[],
  mine: readonly string[],
  now: number,
): string[] => {
  const drop = new Set<string>();
  for (const [k, f] of kept) {
    if (f.at === undefined ? !mine.includes(k) : now - f.at > FEED_KEPT_MS) drop.add(k);
  }
  const dated = kept.filter(([k, f]) => f.at !== undefined && !drop.has(k));
  dated.sort((a, b) => (b[1].at as number) - (a[1].at as number));
  for (const [k] of dated.slice(FEEDS_KEPT_MAX)) drop.add(k);
  return [...drop];
};

/** The runtime's messages of a chat that are not over: the queue and the steer in its input stand on them after F5. */
const keptMessages = (conv: ConvId): MessageView[] =>
  (convMessagesStore.get(conv) ?? [])
    .map((id) => messagesStore.get(id))
    .filter((m): m is MessageView => !!m && m.rev > 0 && !isTerminal(m.state));

/** What the outbox keeps: a message the runtime has not shown yet and that is still meant to go. */
export const keptInOutbox = (m: MessageView): boolean =>
  m.rev === 0 && (m.state.k === 'submitting' || m.state.k === 'failed' || m.state.k === 'uploading');

export interface PersistOptions {
  /** Whose data this is; an outbox record written for someone else is not taken back. */
  person?: string;
  /** false: drafts and chats only; the outbox waits for enableOutbox() (after the person is known). */
  outbox?: boolean;
  /** A hint is sufficient to read, but writes must wait for the same owner to be confirmed. */
  pendingOwner?: boolean;
  /** Fields edited or cleared before a late /me identified the database. */
  earlyDrafts?: ReadonlySet<DraftKey>;
}

/** An outbox record with the person it was written for. */
type KeptMessage = MessageView & { person?: string };

export interface Persistence {
  person: string;
  /** Resolves when what was kept is back in the stores. */
  ready: Promise<void>;
  /** Takes the outbox back into the stores and starts keeping it; once the person is confirmed. */
  enableOutbox(): Promise<void>;
  /** Writes everything pending now (tests, pagehide). */
  flushNow(): Promise<void>;
  stop(): void;
}

export function startPersistence(kv: KV, o: PersistOptions = {}): Persistence {
  const person = o.person ?? LOCAL_PERSON;
  const clock = pageClock();
  const draftTimers = new Map<DraftKey, unknown>();
  /** The fields changed before what IndexedDB kept was back: what it kept of them is older. */
  const touchedDrafts = new Set<DraftKey>(o.earlyDrafts);
  const deferredDrafts = new Set<DraftKey>(o.earlyDrafts);
  const deferredStash = new Set<DraftKey>();
  let writable = !o.pendingOwner;
  let draftsLoaded = false;
  let feedsTimer: unknown = null;
  let listTimer: unknown = null;
  /** The chats whose feed changed since it was written. */
  const dirtyFeeds = new Set<ConvId>();
  let sweptAt = Number.NEGATIVE_INFINITY;
  /** The machines whose list changed since it was written, and which machine each chat was last seen on. */
  const dirtyLists = new Set<MachineId>();
  const machineOfConv = new Map<ConvId, MachineId>();
  const pending = new Set<Promise<void>>();
  const track = (p: Promise<void>) => {
    pending.add(p);
    void p.finally(() => pending.delete(p));
  };

  let unOutbox: (() => void) | null = null;
  let stopped = false;
  let outboxLoaded: Promise<void> | null = null;

  const loadOutbox = async () => {
    const kept = await kv.all<KeptMessage>('outbox');
    if (stopped) return;
    batch(() => {
      for (const [, { person: owner, ...m }] of kept)
        // A record kept before the page noted when its state began counts from its making.
        if (owner === person && !messagesStore.has(m.clientId))
          putLocal({ ...m, stateAt: m.stateAt ?? m.createdAt });
    });
    if (stopped) return;
    unOutbox = messagesStore.subscribeAll((changed) => {
      for (const id of changed) {
        const m = messagesStore.get(id);
        track(m && keptInOutbox(m) ? kv.set('outbox', id, { ...m, person }) : kv.del('outbox', id));
      }
    });
  };

  const enableOutbox = () => {
    if (stopped) return Promise.resolve();
    if (!writable) {
      writable = true;
      for (const key of deferredDrafts) writeDraft(key);
      deferredDrafts.clear();
      for (const key of deferredStash) writeStash(key);
      deferredStash.clear();
      for (const key of readsShown.keys()) writeRead(key);
      for (const machine of libraryShown.keys()) writeLibrary(machine);
      if (dirtyFeeds.size) scheduleFeeds();
      if (dirtyLists.size) scheduleList();
    }
    return (outboxLoaded ??= loadOutbox().catch(() => {}));
  };

  const ready = (async () => {
    const [drafts, feeds, lists, stashed, libraries, reads] = await Promise.all([
      kv.all<KeptDraft>('drafts'),
      kv.all<KeptFeed>('feeds'),
      kv.all<CachedList>('convs'),
      kv.all<StashItem[]>('stash'),
      kv.all<KeptLibraryView>('library'),
      kv.all<unknown>('reads'),
    ]);
    if (stopped) return;
    if (writable && o.outbox !== false) await enableOutbox();
    if (stopped) return;
    draftsLoaded = true;
    batch(() => {
      for (const [k, { base, ...d }] of drafts) {
        const key = k as DraftKey;
        const now = draftBaseStore.get(key);
        // What was kept gives way to what happened since the page opened: a field changed or sent meanwhile (the read
        // of IndexedDB began before), or a draft the machine has moved past (its snapshot came first). Otherwise a
        // message sent in the first moments would come back into the field, files and all.
        const stale =
          touchedDrafts.has(key) || (base !== undefined && now !== undefined && base.rev < now.rev);
        if (!stale && !draftsStore.has(key) && !emptyDraft(d)) draftsStore.set(key, d);
        // A base kept before the files went with the text has none of them.
        if (base && (!now || now.rev < base.rev))
          draftBaseStore.set(key, { ...base, attachments: base.attachments ?? [] });
      }
      // The least recent first, so the most recent ends at the head of the cache as it was before the reload.
      for (const f of feedsToRestore(feeds.map(([, f]) => f))) {
        // A chat whose snapshot came first has the runtime's word on its messages: the cached ones would bring back
        // what the runtime has finished since, so they are taken only before it.
        const owner = conversationsStore.get(f.convId)?.machineId;
        if (owner !== undefined && owner !== f.machineId) continue;
        // The cursor and queued messages are valid only for the snapshot actually installed.
        if (!importFeed(f)) continue;
        for (const m of f.messages ?? []) if (!messagesStore.has(m.clientId)) putLocal(m);
        setResume(f.machineId, `conv:${f.convId}`, cachedResume(f));
        touchConversation(f.convId);
      }
      // Each machine's own key first; an older page's one list only for a machine that has none.
      for (const [k, l] of lists) if (k !== LIST_KEY && l?.machineId) importList(l);
      const legacy = lists.find(([k]) => k === LIST_KEY)?.[1];
      if (legacy?.machineId && !convsCachedStore.has(legacy.machineId)) importList(legacy);
      // A draft put aside before the page opened; one put aside since is the newer word.
      for (const [k, items] of stashed)
        if (!stashStore.has(k as DraftKey) && Array.isArray(items) && items.length > 0)
          stashStore.set(k as DraftKey, items);
      // Sinopia's library of each machine, as the last page showed it: the home draws it at once.
      for (const [machine, view] of libraries) restoreLibraryView(machine, view);
      // The reads a screen waits for: the machines, me, the sidebar's lists, the apps.
      restoreReads(reads);
    });
    touchedDrafts.clear();
  })().catch(() => {});

  // A library the page showed is written a moment later, the newest of each machine, at most STORED_LIBRARY cards.
  const libraryTimers = new Map<string, unknown>();
  const libraryShown = new Map<string, KeptLibraryView>();
  const writeLibrary = (machine: string) => {
    libraryTimers.delete(machine);
    const view = libraryShown.get(machine);
    libraryShown.delete(machine);
    if (view) track(kv.set('library', machine, { ...view, designs: view.designs.slice(0, STORED_LIBRARY) }));
  };
  const unLibrary = onLibraryView((machine, view, restored) => {
    if (restored || stopped) return;
    libraryShown.set(machine, view);
    if (!writable) return;
    const was = libraryTimers.get(machine);
    if (was) clock.clearTimeout(was);
    libraryTimers.set(
      machine,
      clock.setTimeout(() => writeLibrary(machine), LIBRARY_DELAY_MS),
    );
  });

  // A kept read is written a moment after its last answer; one too big to keep is dropped instead.
  const readTimers = new Map<string, unknown>();
  const readsShown = new Map<string, unknown>();
  const writeRead = (key: string) => {
    readTimers.delete(key);
    if (!readsShown.has(key)) return;
    const value = readsShown.get(key);
    readsShown.delete(key);
    let size = 0;
    try {
      size = value === undefined ? 0 : JSON.stringify(value).length;
    } catch {
      size = Infinity;
    }
    track(value === undefined || size > READ_MAX_BYTES ? kv.del('reads', key) : kv.set('reads', key, value));
  };
  const unReads = onKeepRead((key, value) => {
    if (stopped) return;
    readsShown.set(key, value);
    if (!writable) return;
    const was = readTimers.get(key);
    if (was) clock.clearTimeout(was);
    readTimers.set(
      key,
      clock.setTimeout(() => writeRead(key), READS_DELAY_MS),
    );
  });

  const writeDraft = (k: DraftKey) => {
    draftTimers.delete(k);
    const d = draftsStore.get(k);
    const base = draftBaseStore.get(k);
    // An empty field is kept while it has a base: the revision of a clear is what keeps an older text from coming back.
    let kept: KeptDraft | null = null;
    if (d) kept = base ? { ...d, base } : d;
    else if (base) kept = { text: '', attachments: [], base };
    track(kept ? kv.set('drafts', k, kept) : kv.del('drafts', k));
  };

  // Only the chats that changed are written, and only this page's recent ones. What another window keeps is left
  // alone: a kept chat goes by its age, not by being absent from this page's list.
  const writeFeeds = async () => {
    feedsTimer = null;
    const keep = recentConversations(STORED_CHATS);
    const changed = [...dirtyFeeds];
    dirtyFeeds.clear();
    const now = clock.now();
    for (const conv of changed) {
      if (stopped) return;
      const rank = keep.indexOf(conv);
      if (rank < 0) continue;
      const machine = feedStore.get(conv)?.machineId;
      const f = machine ? exportFeed(conv, STORED_TURNS, resumeOf(machine, `conv:${conv}`)) : null;
      if (f) await kv.set('feeds', conv, { ...f, messages: keptMessages(conv), rank, at: now });
    }
    if (stopped || now - sweptAt < FEEDS_SWEEP_MS) return;
    sweptAt = now;
    const have = await kv.all<KeptFeed>('feeds');
    for (const k of feedsToDrop(have, keep, now)) {
      if (stopped) return;
      await kv.del('feeds', k);
    }
  };

  const writeList = () => {
    listTimer = null;
    const lists = exportLists(dirtyLists);
    dirtyLists.clear();
    if (lists.length === 0) return;
    // One key per machine; the one list of an older page (the active machine's) goes once they are written.
    track(
      Promise.all([
        ...lists.map((l) => kv.set('convs', listKeyOf(l.machineId), l)),
        kv.del('convs', LIST_KEY),
      ]).then(() => undefined),
    );
  };
  const scheduleList = () => {
    if (!writable || listTimer !== null) return;
    listTimer = clock.setTimeout(writeList, CONVS_DELAY_MS);
  };
  // Only the lists of the machines something changed on are written.
  const unList = [
    conversationsStore.subscribeAll((changed) => {
      for (const id of changed) {
        const now = conversationsStore.get(id)?.machineId;
        const was = machineOfConv.get(id);
        if (was) dirtyLists.add(was);
        if (now) {
          dirtyLists.add(now);
          machineOfConv.set(id, now);
        } else machineOfConv.delete(id);
        // A chat removed before this page saw whose it was: any list may have held it.
        if (!was && !now) for (const m of convsLoadedStore.keys()) dirtyLists.add(m);
      }
      scheduleList();
    }),
    projectsStore.subscribeAll(() => {
      for (const m of convsLoadedStore.keys()) dirtyLists.add(m);
      scheduleList();
    }),
    convsLoadedStore.subscribeAll((changed) => {
      for (const m of changed) dirtyLists.add(m);
      scheduleList();
    }),
  ];

  const writeDraftLater = (k: DraftKey) => {
    if (!writable) {
      deferredDrafts.add(k);
      return;
    }
    clock.clearTimeout(draftTimers.get(k));
    draftTimers.set(
      k,
      clock.setTimeout(() => writeDraft(k), DRAFT_DELAY_MS),
    );
  };
  if (writable) {
    for (const key of deferredDrafts) writeDraftLater(key);
    deferredDrafts.clear();
  }
  const unDraftText = draftsStore.subscribeAll((changed) => {
    for (const k of changed) {
      if (!draftsLoaded) touchedDrafts.add(k);
      writeDraftLater(k);
    }
  });
  const writeStash = (k: DraftKey) => {
    const items = stashStore.get(k);
    track(items ? kv.set('stash', k, items) : kv.del('stash', k));
  };
  const unStash = stashStore.subscribeAll((changed) => {
    for (const k of changed) {
      if (writable) writeStash(k);
      else deferredStash.add(k);
    }
  });
  const unDraftBase = draftBaseStore.subscribeAll((changed) => changed.forEach(writeDraftLater));
  const unDrafts = () => {
    unDraftText();
    unDraftBase();
  };
  const scheduleFeeds = () => {
    if (!writable || feedsTimer !== null) return;
    feedsTimer = clock.setTimeout(() => track(writeFeeds()), FEEDS_DELAY_MS);
  };
  // A chat the person went to is written with the moment, so the next load knows it for the most recent one.
  const unRecent = onRecentChange(() => {
    const [head] = recentConversations(1);
    if (!head) return;
    dirtyFeeds.add(head);
    scheduleFeeds();
  });
  // A feed changes far more often than it needs saving: at most once in FEEDS_DELAY_MS, the changed ones of the six
  // recent.
  const unFeeds = feedStoreChanges((conv) => {
    if (!recentConversations(STORED_CHATS).includes(conv)) return;
    dirtyFeeds.add(conv);
    scheduleFeeds();
  });

  return {
    person,
    ready,
    enableOutbox,
    async flushNow() {
      if (!writable || stopped) return;
      for (const [k, t] of draftTimers) {
        clock.clearTimeout(t);
        writeDraft(k);
      }
      if (feedsTimer !== null) {
        clock.clearTimeout(feedsTimer);
        track(writeFeeds());
      }
      if (listTimer !== null) {
        clock.clearTimeout(listTimer);
        writeList();
      }
      for (const [machine, t] of [...libraryTimers]) {
        clock.clearTimeout(t);
        writeLibrary(machine);
      }
      for (const [key, t] of [...readTimers]) {
        clock.clearTimeout(t);
        writeRead(key);
      }
      while (pending.size > 0) await Promise.all([...pending]);
    },
    stop() {
      if (stopped) return;
      stopped = true;
      unDrafts();
      unStash();
      unOutbox?.();
      unRecent();
      unFeeds();
      unList.forEach((off) => off());
      unLibrary();
      for (const t of libraryTimers.values()) clock.clearTimeout(t);
      unReads();
      for (const t of readTimers.values()) clock.clearTimeout(t);
      for (const t of draftTimers.values()) clock.clearTimeout(t);
      if (feedsTimer !== null) clock.clearTimeout(feedsTimer);
      if (listTimer !== null) clock.clearTimeout(listTimer);
      kv.close?.();
    },
  };
}

/**
 * The lists to keep: every machine's whose machine itself has answered with it (a list that was only the cache is not
 * written back as if it were fresh). Every machine's, not only the active one's: a machine that is off next time still
 * draws its chats at once.
 */
function exportLists(dirty: ReadonlySet<MachineId>): CachedList[] {
  const lists = new Map<MachineId, CachedList>();
  for (const machineId of dirty) {
    if (!convsLoadedStore.has(machineId)) continue;
    lists.set(machineId, {
      machineId,
      conversations: [],
      projects: [],
      defaultCwd: defaultCwdStore.get(machineId) ?? null,
    });
  }
  if (!lists.size) return [];
  for (const c of conversationsStore.values()) lists.get(c.machineId)?.conversations.push(c);
  for (const p of projectsStore.values()) lists.get(p.machineId)?.projects.push(p);
  for (const { conversations } of lists.values()) {
    conversations.sort(byActivity);
    if (conversations.length > STORED_LIST) conversations.length = STORED_LIST;
  }
  return [...lists.values()];
}

/** Puts the kept list where the machine's snapshot will, marked as the cache's until that snapshot replaces it. */
function importList(list: CachedList): void {
  const { machineId } = list;
  if (convsLoadedStore.has(machineId) || !Array.isArray(list.conversations)) return;
  for (const c of list.conversations) mergeConversation(c, FROM_CACHE);
  for (const p of list.projects) {
    const key = projectKey(machineId, p.id);
    if (!projectsStore.has(key)) projectsStore.set(key, { ...p, machineId });
  }
  if (list.defaultCwd !== null && !defaultCwdStore.has(machineId))
    defaultCwdStore.set(machineId, list.defaultCwd);
  convsCachedStore.set(machineId, true);
}

/** Hears which conversations' feeds changed (rows, turns, entries or background tasks). */
function feedStoreChanges(fn: (conv: ConvId) => void): () => void {
  const of = (k: string) => k.slice(0, k.indexOf(' ')) as ConvId;
  const a = feedStore.subscribeAll((ks) => ks.forEach((k) => fn(k)));
  const d = backgroundStore.subscribeAll((ks) => ks.forEach((k) => fn(k)));
  // The queue, the gates and the messages are kept with the cursor (`now` is not: it ticks, and a replay brings it).
  const e = queueStore.subscribeAll((ks) => ks.forEach((k) => fn(k)));
  const g = gatesStore.subscribeAll((ks) => ks.forEach((k) => fn(k)));
  const m = messagesStore.subscribeAll((ks) => {
    for (const id of ks) {
      const conv = messagesStore.get(id)?.conversationId;
      if (conv) fn(conv);
    }
  });
  const b = turnStore.subscribeAll((ks) => new Set([...ks].map(of)).forEach(fn));
  const c = entryStore.subscribeAll((ks) => new Set([...ks].map(of)).forEach(fn));
  return () => {
    a();
    b();
    c();
    d();
    e();
    g();
    m();
  };
}
