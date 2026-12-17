import { flush, useKey } from '@/next/core/store';
import { CHAT_KIND, setChatKind } from '@/next/features/composer/kind-switch';
import { goTo, HOME } from '@/next/routes/routes';
import { NEW_CHAT, type DraftKey } from '@/next/stores/drafts';
import {
  automationIntents,
  newChatMachineStore,
  newChatProjectStore,
  resetHome,
} from '@/next/stores/new-chat';

export { automationIntents };
export const useAutomationIntent = (key: DraftKey) => {
  const intent = useKey(automationIntents, key);
  return {
    intent,
    toggle: () => {
      automationIntents.patch(key, (current) => (current ? undefined : {}));
      flush();
    },
  };
};

export const startAutomationChat = (task?: { id: string; name: string }) => {
  newChatProjectStore.set(null);
  newChatMachineStore.set(null);
  resetHome();
  setChatKind(CHAT_KIND.task);
  automationIntents.set(NEW_CHAT, { task });
  goTo(HOME);
};
