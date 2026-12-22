// The hint of the next message in a chat's empty field. The chat's record carries it (nextPrompt): Claude Code's own
// suggestion, or one a small model of the chat's provider made because this page asked. The page asks once a turn, only
// for the chat on the screen, with an empty field and nothing that asks or waits; the machine decides whether a hint is
// worth a call (its setting, the plan's limit, the pace) and may give none.
import { useEffect, useMemo } from 'react';
import { suggestPrompt } from '@/next/commands';
import { createKeyedStore, useKey } from '@/next/core/store';
import type { IComposerSuggestion } from '@/next/features/composer/suggestion';
import type { Conversation } from '@/next/protocol/v2';

/** The machine makes no hint for a turn that ended longer ago (internal/convo/suggest.go, hintFresh). */
const FRESH_MS = 30 * 60_000;
/** A person who goes on writing at once needs no hint: it is asked for after this. */
export const ASK_AFTER_MS = 1500;

/** The turns this page asked about, and the ones whose hint was taken or put away: neither comes back. */
const asked = new Set<string>();
const doneStore = createKeyedStore<string, true>();

const REST: ReadonlySet<string> = new Set(['idle', 'ready', 'stopped']);

/** The chat's last turn as the hint's key, if the chat stands where a hint may be shown; null otherwise. */
export const hintTurnOf = (c: Conversation | undefined): string | null => {
  const turn = c?.lastTurn;
  if (!c || !turn || turn.status !== 'done' || turn.endedAt === null) return null;
  if (!REST.has(c.state.k) || c.gate !== null || c.queue.count > 0 || (c.bgAgents ?? 0) > 0) return null;
  if (c.limited || c.terminalFailure || c.parentId || c.test) return null;
  return `${c.id}:${turn.id}`;
};

/** What of the record a hint depends on (useConversationOn). */
export const hintView = (c: Conversation) => [hintTurnOf(c), c.nextPrompt];

/**
 * The hint to show in the chat's field, null when there is none. `free`: the field is empty and nothing of the page's
 * own (a question, a message on its way) stands over it. `online`: the machine can be asked.
 */
export const useNextPrompt = (
  record: Conversation | undefined,
  free: boolean,
  online: boolean,
): IComposerSuggestion | null => {
  const key = hintTurnOf(record);
  const done = useKey(doneStore, key) === true;
  const hint = record?.nextPrompt;
  const text = key !== null && hint && hint.turnId === record?.lastTurn?.id ? hint.text : null;

  const machine = record?.machineId ?? null;
  const conv = record?.id ?? null;
  const turnId = record?.lastTurn?.id ?? null;
  const endedAt = record?.lastTurn?.endedAt ?? null;
  const wanted = free && online && !done && text === null && key !== null;
  useEffect(() => {
    if (!wanted || key === null || !machine || !conv || !turnId || endedAt === null) return undefined;
    if (asked.has(key)) return undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // A page nobody looks at asks for nothing until it is looked at.
    const arm = () => {
      clearTimeout(timer);
      if (document.visibilityState === 'hidden') return;
      timer = setTimeout(() => {
        if (asked.has(key) || Date.now() - endedAt > FRESH_MS) return;
        asked.add(key);
        suggestPrompt(machine, conv, turnId);
      }, ASK_AFTER_MS);
    };
    arm();
    document.addEventListener('visibilitychange', arm);
    return () => {
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', arm);
    };
  }, [wanted, key, machine, conv, turnId, endedAt]);

  return useMemo(
    () =>
      free && !done && key !== null && text !== null
        ? { key, text, onDone: () => doneStore.set(key, true) }
        : null,
    [free, done, key, text],
  );
};

/** For tests: this page has asked and put away nothing. */
export const forgetHints = () => {
  asked.clear();
  for (const key of [...doneStore.keys()]) doneStore.delete(key);
};
