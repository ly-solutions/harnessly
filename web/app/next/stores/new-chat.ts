// Where the next new chat starts: the project picked with «+» on a project of the sidebar, and the machine picked under
// the greeting. The start page shows both; the project clears with a click, the machine goes back to the
// default one (the machine picked in the sidebar) once the chat is made. Opening «Новый диалог» from the sidebar's top
// clears both. null: the usual folder, the default machine.

import type { IAutomationIntent } from '@/next/features/composer/automation-context';
import type { DraftKey } from '@/next/stores/drafts';
import { createKeyedStore, createStore, useStore } from '@/next/core/store';
import type { IModelChoice } from '@/next/features/composer/agents';
import type { MachineId } from '@/next/protocol/v2';

// Only the next home composer on this machine consumes the explicit Settings selection.
export const newChatChoiceStore = createStore<{ machine: MachineId; choice: IModelChoice } | null>(null);
export const newChatProjectStore = createStore<string | null>(null);
export const newChatMachineStore = createStore<MachineId | null>(null);

export const useNewChatProject = () => useStore(newChatProjectStore);
export const useNewChatMachine = () => useStore(newChatMachineStore);

// «Новый диалог» asked again while the start page is already shown: the page stays, but what it had open (a thing
// of the day opened from «Главная») closes, so the person is back at a clean start page. The day watches this count.
export const homeResetStore = createStore(0);
export const useHomeReset = () => useStore(homeResetStore);
export const automationIntents = createKeyedStore<DraftKey, IAutomationIntent>();
export const resetHome = (): void => {
  automationIntents.delete('new');
  homeResetStore.update((n) => n + 1);
};
