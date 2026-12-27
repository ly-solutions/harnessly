// The person's sidebar as the cluster keeps it (features/sidebar/profile-layout.ts): read with the chat list,
// written by a change made on the revision the page holds. A document changed meanwhile (another tab, another device)
// is not overwritten: the page takes the newer one and makes its change on it again; after a few such turns the change
// is refused with words, never written over the other.
import { createStore, useStore } from '@/next/core/store';
import { gatewayPath } from '@/next/core/net/machine';
import { getPage, sendBody } from '@/next/core/net/http';
import { EMPTY_PROFILE } from '@/next/features/sidebar/profile-layout';
import { parseCentral, type ProfileSidebar } from '@/next/protocol/v2';
import { t } from '@/next/i18n';
import { keepRead, keptRead, onReadsRestored } from '@/next/stores/kept-reads';

const TIMEOUT_MS = 15_000;
const PATH = '/history/sidebar';
const TRIES = 3;

export type ProfileSidebarView =
  | { k: 'loading' }
  /** The cluster keeps no sidebar for this person (its copy is off): each machine's own stands. */
  | { k: 'off' }
  | { k: 'ready'; rev: number; doc: ProfileSidebar };

const LOADING: ProfileSidebarView = { k: 'loading' };
/** The kept read of the person's sidebar (stores/kept-reads.ts): projects and favorites draw before the cluster answers. */
const KEPT = 'profile-sidebar';
export const profileSidebarStore = createStore<ProfileSidebarView>(LOADING);
export const useProfileSidebar = (): ProfileSidebarView => useStore(profileSidebarStore);

/** A newer revision than the page holds replaces it; an older answer (one that crossed a write) is dropped. */
const adopt = (rev: number, doc: ProfileSidebar | null): void => {
  const have = profileSidebarStore.get();
  if (have.k === 'ready' && have.rev > rev) return;
  profileSidebarStore.set({ k: 'ready', rev, doc: doc ?? EMPTY_PROFILE });
  keepRead(KEPT, { enabled: true, rev, doc });
};

// A reset also retires edits queued behind a slow write. A new person's
// first edit never has to wait for the previous person's request.
let session = { queue: Promise.resolve<unknown>(undefined) };

export async function refreshProfileSidebar(): Promise<void> {
  const owner = session;
  const res = await getPage(gatewayPath(PATH), parseCentral.sidebar, TIMEOUT_MS);
  if (owner !== session) return;
  if (!('ok' in res)) {
    // A gateway older than the person's sidebar has no such page.
    if ('r' in res && res.r === 'failed' && res.code === 'http' && res.status === 404)
      profileSidebarStore.set({ k: 'off' });
    return;
  }
  if (!res.value.enabled) {
    // Once the person's sidebar stood on this page, a «not kept» answer does not take it away until the next
    // session: the cluster said so for a moment it could not list the machines, and the page drew a machine's own
    // favorites for half a minute and then the person's again, so the favorites jumped between two orders.
    if (profileSidebarStore.get().k === 'ready') return;
    profileSidebarStore.set({ k: 'off' });
    return;
  }
  adopt(res.value.rev, res.value.doc);
}

function seedKept(): void {
  if (profileSidebarStore.get().k !== 'loading') return;
  const raw = keptRead<unknown>(KEPT);
  if (raw === undefined) return;
  try {
    const kept = parseCentral.sidebar(raw);
    if (kept.enabled) adopt(kept.rev, kept.doc);
  } catch {
    // A kept answer this page cannot read is no answer.
  }
}
onReadsRestored(seedKept);

async function attempt(
  owner: typeof session,
  edit: (doc: ProfileSidebar) => ProfileSidebar | null,
  tries: number,
): Promise<boolean> {
  const have = profileSidebarStore.get();
  if (owner !== session || have.k !== 'ready') throw new Error(t('next.profileSidebar.notReady'));
  const next = edit(have.doc);
  if (next === null) throw new Error(t('next.refuse.not-found'));
  if (next === have.doc) return false;
  const res = await sendBody(
    'PUT',
    gatewayPath(PATH),
    { baseRev: have.rev, doc: next },
    parseCentral.sidebarWrite,
    TIMEOUT_MS,
  );
  if (owner !== session || !('ok' in res)) throw new Error(t('next.profileSidebar.failed'));
  if (res.value.conflict) {
    adopt(res.value.rev, res.value.doc ?? null);
    if (tries <= 1) throw new Error(t('next.profileSidebar.conflict'));
    return attempt(owner, edit, tries - 1);
  }
  adopt(res.value.rev, next);
  return true;
}

/**
 * A change of the person's sidebar, made on the document the page holds and written on its revision; changes go one
 * after another. Resolves whether anything was written; rejects with words when it could not be.
 */
export function editProfileSidebar(edit: (doc: ProfileSidebar) => ProfileSidebar | null): Promise<boolean> {
  const owner = session;
  const run = owner.queue.then(() => attempt(owner, edit, TRIES));
  owner.queue = run.catch(() => undefined);
  return run;
}

/** A new session starts from nothing. */
export const resetProfileSidebar = (): void => {
  session = { queue: Promise.resolve<unknown>(undefined) };
  profileSidebarStore.set(LOADING);
};
