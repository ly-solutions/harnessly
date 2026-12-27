// A new chat sent from the start page opens at once (`/c/new:<key>`): its first message and the agent starting, while
// the machine makes the chat. Once the machine has said the chat's id, the chat itself takes the address; a chat the
// machine refused leaves the screen for the start page, whose field still holds the text.
//
// Lives in this page only: a reload while the chat is being made opens the chat from the list once it is there.

import { uuidv7 } from '@/next/core/ids';
import { createStore, useStore } from '@/next/core/store';
import { onReadsForgotten } from '@/next/stores/kept-reads';
import type { ConvId } from '@/next/protocol/v2';

export interface StartingChat {
  key: string;
  /** The first message; '' for a chat that starts without one (a voice talk). */
  text: string;
  /** The chat the machine made; null until it said. */
  convId: ConvId | null;
  /** The machine refused the chat. */
  failed: boolean;
}

const startingChatsStore = createStore<ReadonlyMap<string, StartingChat>>(new Map());
onReadsForgotten(() => startingChatsStore.set(new Map()));
export const useStartingChat = (key: string): StartingChat | null =>
  useStore(startingChatsStore).get(key) ?? null;

const PREFIX = 'new:';
export const startingChatId = (key: string): string => `${PREFIX}${key}`;
export const startingKeyOf = (chatId: string): string | null =>
  chatId.startsWith(PREFIX) ? chatId.slice(PREFIX.length) : null;

const put = (key: string, change: (was: StartingChat) => StartingChat) => {
  const was = startingChatsStore.get().get(key);
  if (!was) return;
  const next = new Map(startingChatsStore.get());
  next.set(key, change(was));
  startingChatsStore.set(next);
};

/** A chat the page is about to ask the machine for; its key is the address the page opens. */
export const beginStartingChat = (text: string): string => {
  const key = uuidv7();
  const next = new Map(startingChatsStore.get());
  next.set(key, { key, text, convId: null, failed: false });
  startingChatsStore.set(next);
  return key;
};

export const startingChatMade = (key: string, id: ConvId) => put(key, (was) => ({ ...was, convId: id }));
export const startingChatFailed = (key: string) => put(key, (was) => ({ ...was, failed: true }));

/** The screen is done with it (the chat opened, or the page went home). */
export const forgetStartingChat = (key: string) => {
  if (!startingChatsStore.get().has(key)) return;
  const next = new Map(startingChatsStore.get());
  next.delete(key);
  startingChatsStore.set(next);
};
