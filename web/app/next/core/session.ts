// What a person's session on this page holds, and how it is let go: when the account changes or signs out, nothing of
// the previous person stays in memory (stores, cursors, chat cache) and no socket of theirs stays open.

import { resetResumes } from '@/next/core/realtime/cursors';
import { resetLinkGrace } from '@/next/core/realtime/grace';
import { hub } from '@/next/core/realtime/hub';
import { batch, flush, type KeyedStore } from '@/next/core/store';
import { resetCache } from '@/next/stores/cache';
import { connectionStore } from '@/next/stores/connection';
import {
  backgroundStore,
  entryStore,
  feedStore,
  gatesStore,
  nowStore,
  queueStore,
  turnStore,
} from '@/next/stores/conversation';
import { conversationsStore, convsCachedStore, convsLoadedStore } from '@/next/stores/conversations';
import { favoritesStore } from '@/next/stores/favorites';
import { quotesStore } from '@/next/stores/quotes';
import { carriedNotesStore } from '@/next/stores/carried-notes';
import { designNotesStore } from '@/next/stores/design-notes';
import { fileSelectionStore } from '@/next/stores/file-selection';
import { draftsStore } from '@/next/stores/drafts';
import { stashStore } from '@/next/stores/stash';
import { resetLibraryViews } from '@/next/stores/library-views';
import { videoStore } from '@/next/stores/video';
import { deckStore } from '@/next/stores/deck';
import { scene3dStore } from '@/next/stores/scene3d';
import { draftBaseStore } from '@/next/stores/draft-sync';
import {
  activeMachineStore,
  homeMachineStore,
  machineOrderStore,
  machinesStore,
} from '@/next/stores/machines';
import { meStore } from '@/next/stores/me';
import { convMessagesStore, messagesStore } from '@/next/stores/messages';
import { opsStore } from '@/next/stores/ops';
import { defaultCwdStore, projectsStore } from '@/next/stores/projects';
import { resetProfileSidebar } from '@/next/stores/profile-sidebar';
import { resetCentral } from '@/next/stores/central';
import {
  automationIntents,
  newChatChoiceStore,
  newChatMachineStore,
  newChatProjectStore,
} from '@/next/stores/new-chat';
import { mentionsStore } from '@/next/stores/mentions';
import { forgetReads } from '@/next/stores/kept-reads';

const clear = <K, V>(s: KeyedStore<K, V>) => {
  for (const k of [...s.keys()]) s.delete(k);
};

/** Closes the sockets and empties every store of the core. IndexedDB is not touched: it is the person's own. */
export function clearPersonData(): void {
  hub.stop();
  batch(() => {
    for (const s of [
      machinesStore,
      connectionStore,
      conversationsStore,
      convsLoadedStore,
      convsCachedStore,
      projectsStore,
      defaultCwdStore,
      feedStore,
      turnStore,
      entryStore,
      nowStore,
      gatesStore,
      queueStore,
      backgroundStore,
      messagesStore,
      convMessagesStore,
      opsStore,
      draftsStore,
      favoritesStore,
      quotesStore,
      carriedNotesStore,
      designNotesStore,
      fileSelectionStore,
      videoStore,
      deckStore,
      scene3dStore,
      stashStore,
      mentionsStore,
      automationIntents,
      draftBaseStore,
    ] as KeyedStore<unknown, unknown>[]) {
      clear(s);
    }
    machineOrderStore.set(null);
    activeMachineStore.set(null);
    homeMachineStore.set(null);
    newChatMachineStore.set(null);
    newChatChoiceStore.set(null);
    newChatProjectStore.set(null);
    meStore.set({ k: 'loading' });
    resetResumes();
    resetLinkGrace();
    resetCache();
    resetProfileSidebar();
    resetCentral();
    resetLibraryViews();
    forgetReads();
  });
  // Forgetting cached reads can dirty stores too. Deliver the entire reset
  // before the next identity subscribes, even if the old tab lost its frame.
  flush();
}
