// The hint of the next message in a chat's empty field. The chat's record carries it (nextPrompt): Claude Code's own
// suggestion, or one a small model of the chat's provider made because this page asked. The page asks once a turn, only
// for the chat on the screen, with an empty field and nothing that asks or waits; the machine decides whether a hint is
// worth a call (its setting, the plan's limit, the pace) and may give none.
import { useEffect, useMemo } from 'react';
import { suggestPrompt } from '@/next/commands';
import { machineNow } from '@/next/core/clock';
import { createKeyedStore, useKey } from '@/next/core/store';
import type { IComposerSuggestion } from '@/next/features/composer/suggestion';
import type { Conversation } from '@/next/protocol/v2';

/** The machine makes no hint for a turn that ended longer ago (internal/convo/suggest.go, hintFresh). */
const FRESH_MS = 30 * 60_000;
/** A person who goes on writing at once needs no hint: it is asked for after this. */
export const ASK_AFTER_MS = 1500;
/** While the agent is working, wait a little longer so very quick turns do not spend an extra call. */
export const ASK_AFTER_WORKING_MS = 4000;

/** The turns this page asked about, and the ones whose hint was taken or put away: neither comes back. */
const asked = new Set<string>();
const doneStore = createKeyedStore<string, true>();

/** A machine that makes no hints for an agent (its setting, or a runtime from before them) is not asked for this long. */
export const MUTE_MS = 10 * 60_000;
/** Until when, by the page's clock, a machine and an agent are left alone. */
const muted = new Map<string, number>();
const muteKey = (c: Pick<Conversation, 'machineId' | 'provider'>) => `${c.machineId}:${c.provider}`;

const REST: ReadonlySet<string> = new Set(['idle', 'ready', 'stopped']);

/** The chat's last turn as the hint's key, if the chat stands where a hint may be shown; null otherwise. */
export const hintTurnOf = (c: Conversation | undefined): string | null => {
  const turn = c?.lastTurn;
  if (!c || !turn || c.gate !== null || c.queue.count > 0) return null;
  if (c.limited || c.terminalFailure || c.parentId || c.test) return null;
  if (turn.status === 'live' && c.state.k === 'working') return `${c.id}:${turn.id}:working`;
  if (turn.status === 'done' && turn.endedAt !== null && REST.has(c.state.k) && (c.bgAgents ?? 0) === 0)
    return `${c.id}:${turn.id}`;
  return null;
};

/** What of the record a hint depends on (useConversationOn). */
export const hintView = (c: Conversation) => [hintTurnOf(c), c.nextPrompt];

/**
 * The hint to show in the chat's field, null when there is none. `free`: the field is empty and nothing of the page's
 * own (a question, a message on its way) stands over it. `mayAsk`: the machine is there and the person's own, so a call
 * made for them is on their plan.
 */
export const useNextPrompt = (
  record: Conversation | undefined,
  free: boolean,
  mayAsk: boolean,
): IComposerSuggestion | null => {
  const key = hintTurnOf(record);
  const working = key?.endsWith(':working') ?? false;
  const done = useKey(doneStore, key) === true;
  const hint = record?.nextPrompt;
  const text = key !== null && hint && hint.turnId === record?.lastTurn?.id ? hint.text : null;

  const machine = record?.machineId ?? null;
  const conv = record?.id ?? null;
  const mute = record ? muteKey(record) : '';
  const turnId = record?.lastTurn?.id ?? null;
  const endedAt = record?.lastTurn?.endedAt ?? null;
  const wanted = free && mayAsk && !done && key !== null && (text === null || (!working && !asked.has(key)));
  useEffect(() => {
    if (!wanted || key === null || !machine || !conv || !turnId) return undefined;
    if (!working && endedAt === null) return undefined;
    if (asked.has(key)) return undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const delay = working ? ASK_AFTER_WORKING_MS : ASK_AFTER_MS;
    // A page nobody looks at asks for nothing until it is looked at.
    const arm = () => {
      clearTimeout(timer);
      if (document.visibilityState === 'hidden') return;
      timer = setTimeout(() => {
        if (asked.has(key)) return;
        if (!working && endedAt !== null && machineNow(machine) - endedAt > FRESH_MS) return;
        if ((muted.get(mute) ?? 0) > Date.now()) return;
        asked.add(key);
        void suggestPrompt(machine, conv, turnId).done.then((end) => {
          if (end.k !== 'failed') return;
          const { failure } = end;
          const never =
            failure.r === 'refused'
              ? failure.code === 'unsupported'
              : failure.code === 'http' && !end.retryable;
          if (never) muted.set(mute, Date.now() + MUTE_MS);
        });
      }, delay);
    };
    arm();
    document.addEventListener('visibilitychange', arm);
    return () => {
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', arm);
    };
  }, [wanted, key, working, machine, conv, turnId, endedAt, mute]);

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
  muted.clear();
  for (const key of [...doneStore.keys()]) doneStore.delete(key);
};
