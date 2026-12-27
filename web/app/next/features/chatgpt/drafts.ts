// A plain chat unmounts on a tab switch. Keep its field in this window only, scoped to the signed-in
// session and machine. Files (which may contain private data) never go into the shared tab list.
import { useCallback, useState, useSyncExternalStore } from 'react';
import { gptTabKey, type IGptUpload } from '@/next/features/chatgpt/model';
import type { ComposerAttachment } from '@/next/features/composer/types';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import type { MachineId } from '@/next/protocol/v2';

export interface IPicked extends ComposerAttachment {
  upload: IGptUpload | null;
}

interface Draft {
  text: string;
  picked: readonly IPicked[];
  auto: boolean;
  pending: symbol | null;
}

const EMPTY: Draft = { text: '', picked: [], auto: false, pending: null };
const drafts = new Map<string, Draft>();
const listeners = new Map<string, Set<() => void>>();
const get = (key: string) => drafts.get(key) ?? EMPTY;

function put(key: string, value: Draft) {
  if (value.text || value.picked.length || value.pending) drafts.set(key, value);
  else drafts.delete(key);
  // Controlled inputs need the new value synchronously, before the next animation frame.
  for (const listener of listeners.get(key) ?? []) listener();
}

onReadsForgotten(() => {
  drafts.clear();
  for (const group of listeners.values()) for (const notify of group) notify();
  listeners.clear();
});

export const forgetGptDraft = (machine: MachineId, id: string) => put(gptTabKey(id, machine), EMPTY);

/** A runtime may reuse an empty chat. Never auto-send its pre-existing local draft or attachments. */
export function carryDraft(machine: MachineId, id: string, text: string, send = false) {
  if (!text.trim()) return;
  const key = gptTabKey(id, machine);
  const old = get(key);
  put(key, { ...old, text: [old.text, text].filter(Boolean).join('\n'), auto: send && old === EMPTY });
}

export function useGptDraft(machine: MachineId, id: string) {
  const key = gptTabKey(id, machine);
  const [generation] = useState(readGeneration);
  const subscribe = useCallback(
    (listener: () => void) => {
      const group = listeners.get(key) ?? new Set<() => void>();
      listeners.set(key, group);
      group.add(listener);
      return () => {
        group.delete(listener);
        if (!group.size && listeners.get(key) === group) listeners.delete(key);
      };
    },
    [key],
  );
  const current = () => generation === readGeneration();
  const read = () => (current() ? get(key) : EMPTY);
  const draft = useSyncExternalStore(subscribe, read, read);
  const setText = useCallback(
    (text: string) => {
      const previous = get(key);
      if (generation === readGeneration() && previous.text !== text)
        put(key, { ...previous, text, auto: false });
    },
    [generation, key],
  );
  const setPicked = (change: (was: readonly IPicked[]) => readonly IPicked[]) => {
    if (!current()) return;
    const was = get(key);
    put(key, { ...was, picked: change(was.picked), auto: false });
  };

  // A second screen can mount before the POST has answered. Only that request can unlock its field,
  // and a late refusal must not replace what the new screen has already typed.
  const begin = () => {
    if (!current() || get(key) !== draft || draft.pending) return null;
    const pending = Symbol();
    put(key, { ...EMPTY, pending });
    return (outcome: 'sent' | 'refused' | 'away') => {
      const now = get(key);
      if (!current() || now.pending !== pending) return false;
      const restore = outcome === 'refused' || (outcome === 'away' && !now.text && !now.picked.length);
      put(key, {
        text: restore ? [draft.text, now.text].filter(Boolean).join('\n') : now.text,
        picked: restore ? [...draft.picked, ...now.picked] : now.picked,
        auto: false,
        pending: null,
      });
      return true;
    };
  };
  return { ...draft, setText, setPicked, begin };
}
