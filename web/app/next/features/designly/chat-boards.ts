// The boards of a design the agent wrote in a chat: every finished turn says which pages of the design it wrote
// (TurnOutput.pages). The board switcher lists them as «В этом чате» and marks them with a dot; «Макет» →
// «Страницы» marks them the same way. Only the turns the page has loaded are looked at.
import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react';
import { feedStore, key, turnStore } from '@/next/stores/conversation';
import type { ConvId } from '@/next/protocol/v2';

const NONE: ReadonlySet<string> = new Set();

/** The pages written by the loaded turns of a chat, in the order they were last written. */
export const boardsOfChat = (conv: ConvId, design: string): string[] => {
  const found = new Set<string>();
  for (const row of feedStore.get(conv)?.rows ?? []) {
    if (row.k !== 'turn') continue;
    for (const output of turnStore.get(key(conv, row.id))?.turn?.outputs ?? []) {
      if (output.kind !== 'design' || output.ref !== design) continue;
      for (const page of output.pages ?? []) {
        found.delete(page);
        found.add(page);
      }
    }
  }
  return [...found];
};

export const useChatBoards = (conv: ConvId | null, design: string): ReadonlySet<string> => {
  // The feed loads only the latest turns on return. Remember confirmed edits
  // separately per chat and project, never a mere selection or a claim.
  const historyKey = JSON.stringify(['hx-board-edits', conv, design]);
  const memo = useRef<{ sign: string; set: ReadonlySet<string> }>({ sign: '', set: NONE });
  const subscribe = useCallback(
    (changed: () => void) => {
      if (conv === null) return () => undefined;
      const feed = feedStore.subscribeKey(conv, changed);
      const turns = turnStore.subscribeAll((keys) => {
        const prefix = key(conv, '');
        for (const k of keys) if (k.startsWith(prefix)) return changed();
      });
      return () => {
        feed();
        turns();
      };
    },
    [conv],
  );
  const previous = useRef<{ key: string; pages: string[] } | null>(null);
  const get = () => {
    if (previous.current?.key !== historyKey) {
      let pages: string[] = [];
      try {
        const raw: unknown = JSON.parse(localStorage.getItem(historyKey) ?? '[]');
        if (Array.isArray(raw)) pages = raw.filter((v): v is string => typeof v === 'string').slice(-256);
      } catch {
        /* Storage disabled. */
      }
      previous.current = { key: historyKey, pages };
    }
    const pages = conv === null ? [] : boardsOfChat(conv, design);
    const recent = new Set(pages);
    pages.unshift(...previous.current.pages.filter((p) => !recent.has(p)));
    const sign = pages.join('\n');
    if (memo.current.sign !== sign) memo.current = { sign, set: pages.length > 0 ? new Set(pages) : NONE };
    return memo.current.set;
  };
  const result = useSyncExternalStore(subscribe, get, () => NONE);
  useEffect(() => {
    if (!conv || result.size === 0) return;
    const pages = [...result].slice(-256);
    previous.current = { key: historyKey, pages };
    try {
      localStorage.setItem(historyKey, JSON.stringify(pages));
    } catch {
      /* Optional cache. */
    }
  }, [historyKey, conv, result]);
  return result;
};
