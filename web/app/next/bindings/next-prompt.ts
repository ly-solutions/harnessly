// The hint of the next message in a chat's empty field. The chat's record carries it (nextPrompt): Claude Code's own
// suggestion, or one a small model of the chat's provider made because this page asked. The page asks once a turn, only
// for the chat on the screen, with an empty field and nothing that asks or waits; the machine decides whether a hint is
// worth a call (its setting, the plan's limit, the pace) and may give none.
import { useEffect, useMemo, useState } from 'react';
import { suggestPrompt } from '@/next/commands';
import { machineNow } from '@/next/core/clock';
import { createKeyedStore, useKey } from '@/next/core/store';
import type { IComposerSuggestion } from '@/next/features/composer/suggestion';
import type { Conversation } from '@/next/protocol/v2';

/** The machine makes no hint for a turn that ended longer ago (internal/convo/suggest.go, hintFresh): a day, for a person
 *  who comes back to the answer hours later, from a notification on the phone. */
export const FRESH_MS = 24 * 60 * 60_000;
/** A person who goes on writing at once needs no hint: it is asked for after this. */
export const ASK_AFTER_MS = 1500;

/** The turns this page asked about, and the ones whose hint was taken or put away: neither comes back. */
const asked = new Set<string>();
/** The turns a machine refused to hint while background work went on: a runtime from before it was no hindrance. Each is
 *  asked about once more when that work ends. */
const heldBack = new Set<string>();
const doneStore = createKeyedStore<string, true>();

/** A machine that makes no hints for an agent (its setting, or a runtime from before them) is not asked for this long. */
export const MUTE_MS = 10 * 60_000;
/** Until when, by the page's clock, a machine and an agent are left alone. */
const muted = new Map<string, number>();
const muteKey = (c: Pick<Conversation, 'machineId' | 'provider'>) => `${c.machineId}:${c.provider}`;

const REST: ReadonlySet<string> = new Set(['idle', 'ready', 'stopped']);

/**
 * The chat's last turn as the hint's key, if the chat stands where a hint may be shown; null otherwise. Background work
 * that goes on does not hinder it: the agent has answered and the person may write.
 */
export const hintTurnOf = (c: Conversation | undefined): string | null => {
  const turn = c?.lastTurn;
  if (!c || !turn || turn.status !== 'done' || turn.endedAt === null) return null;
  if (!REST.has(c.state.k) || c.gate !== null || c.queue.count > 0) return null;
  if (c.limited || c.terminalFailure || c.parentId || c.test) return null;
  return `${c.id}:${turn.id}`;
};

/** What of the record a hint depends on (useConversationOn). */
export const hintView = (c: Conversation) => [hintTurnOf(c), c.nextPrompt, (c.bgAgents ?? 0) > 0];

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
  const done = useKey(doneStore, key) === true;
  const hint = record?.nextPrompt;
  const text = key !== null && hint && hint.turnId === record?.lastTurn?.id ? hint.text : null;

  const machine = record?.machineId ?? null;
  const conv = record?.id ?? null;
  const mute = record ? muteKey(record) : '';
  const turnId = record?.lastTurn?.id ?? null;
  const endedAt = record?.lastTurn?.endedAt ?? null;
  const background = (record?.bgAgents ?? 0) > 0;
  /** Asks held back so far: the answer may come after the background work has ended. */
  const [held, setHeld] = useState(0);
  const wanted = free && mayAsk && !done && text === null && key !== null;
  useEffect(() => {
    if (!wanted || key === null || !machine || !conv || !turnId || endedAt === null) return undefined;
    if (!background && heldBack.delete(key)) asked.delete(key);
    if (asked.has(key)) return undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // A page nobody looks at asks for nothing until it is looked at.
    const arm = () => {
      clearTimeout(timer);
      if (document.visibilityState === 'hidden') return;
      timer = setTimeout(() => {
        if (asked.has(key) || machineNow(machine) - endedAt > FRESH_MS) return;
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
          // The connection broke off (a phone put away): the turn is asked about again once the page is back.
          else if (failure.r !== 'refused') asked.delete(key);
          else if (background && failure.code === 'conflict') {
            heldBack.add(key);
            setHeld((n) => n + 1);
          }
        });
      }, ASK_AFTER_MS);
    };
    arm();
    document.addEventListener('visibilitychange', arm);
    return () => {
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', arm);
    };
  }, [wanted, key, machine, conv, turnId, endedAt, mute, background, held]);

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
  heldBack.clear();
  muted.clear();
  for (const key of [...doneStore.keys()]) doneStore.delete(key);
};
