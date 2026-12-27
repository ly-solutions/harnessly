import { clearDraft, draftsStore, NEW_CHAT } from '@/next/stores/drafts';
import { readGeneration } from '@/next/stores/kept-reads';
import { clearMentions, mentionsStore } from '@/next/stores/mentions';
import { automationIntents } from '@/next/stores/new-chat';

// The starting screen opens before creation is acknowledged. Another home
// field can already own NEW_CHAT, even when it contains the same words.
export function firstDraft(text: string) {
  const generation = readGeneration();
  const draft = draftsStore.get(NEW_CHAT);
  const mentions = mentionsStore.get(NEW_CHAT);
  const intent = automationIntents.get(NEW_CHAT);
  const current = () => generation === readGeneration();
  const unchanged = () =>
    current() &&
    (draft?.text ?? '') === text &&
    draftsStore.get(NEW_CHAT) === draft &&
    mentionsStore.get(NEW_CHAT) === mentions &&
    automationIntents.get(NEW_CHAT) === intent;
  return {
    current,
    unchanged,
    clear(resetUploads: () => void) {
      if (!unchanged()) return;
      automationIntents.delete(NEW_CHAT);
      clearDraft(NEW_CHAT);
      clearMentions(NEW_CHAT);
      resetUploads();
    },
  };
}
