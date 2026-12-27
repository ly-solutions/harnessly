// A single candidate per machine/chat/turn, shared by agent chats and plain ChatGPT.
// A known local follow-up needs no provider. Only an agent chat can ask its own runtime.
import { useEffect, useMemo } from 'react';
import { suggestPrompt } from '@/next/commands';
import { localPrompt, promptReply } from '@/next/bindings/prompt-reply';
import { dismissTarget, useTargetCandidate } from '@/next/bindings/target-prompt';
import { machineNow } from '@/next/core/clock';
import { createKeyedStore, useKey } from '@/next/core/store';
import type { IComposerSuggestion } from '@/next/features/composer/suggestion';
import type { Conversation, ConvId, MachineId, NextPromptBy } from '@/next/protocol/v2';
import { entryStore, feedStore, key as feedKey, turnStore } from '@/next/stores/conversation';
import { usePromptMode } from '@/next/stores/settings-bundle';
import { t } from '@/next/i18n';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import {
  markSuggestionDismissed,
  markSuggestionTaken,
  reportPromptSubmitted,
  observePrompt,
  promptKey,
  validPromptLine,
} from '@/next/bindings/prompt-telemetry';

export { localPrompt };

const FRESH_MS = 30 * 60_000;
const RETURN_MAX_MS = 7 * 24 * 60 * 60_000;
export const ASK_AFTER_MS = 1500;
export const MUTE_MS = 10 * 60_000;
const asked = new Set<string>();
const doneStore = createKeyedStore<string, true>();
// A late answer from another page cannot change what Tab is about to insert.
const displayed = createKeyedStore<string, 'local' | 'metis' | NextPromptBy>();
const muted = new Map<string, number>();
const finish = (key: string) => {
  if (doneStore.size >= 512) doneStore.delete(doneStore.keys().next().value!);
  doneStore.set(key, true);
  displayed.delete(key);
};
const REST: ReadonlySet<string> = new Set(['idle', 'ready', 'stopped']);

export const hintTurnOf = (c: Conversation | undefined): string | null => {
  const turn = c?.lastTurn;
  if (!c || !turn || turn.status !== 'done' || turn.endedAt === null) return null;
  if (c.pendingModel) return null;
  if (!REST.has(c.state.k) || c.gate !== null || c.queue.count > 0 || (c.bgAgents ?? 0) > 0) return null;
  if (c.limited || c.terminalFailure || c.parentId || c.test || c.lastPromptAt > turn.endedAt) return null;
  return `${c.id}:${turn.id}`;
};

export const hintContext = (c: Conversation | undefined) => {
  const change = c?.modelLog?.findLast(
    (m) => !m.refused && (m.from?.id !== m.to.id || m.from?.profile !== m.to.profile),
  );
  return JSON.stringify([c?.provider, c?.model?.id, c?.model?.profile, change?.at]);
};

export const hintView = (c: Conversation) => [
  c.machineId,
  hintContext(c),
  hintTurnOf(c),
  c.lastTurn?.startedAt,
  c.nextPrompt,
  c.lastTurn?.endedAt,
  c.lastTurn?.snippet,
];

const scopeOf = (machine: string, conv: string, turn: string, startedAt?: number, context?: string) =>
  JSON.stringify([readGeneration(), machine, conv, turn, startedAt, context]);

interface IHintTurn {
  machine: MachineId;
  conv: ConvId;
  turnId: string;
  startedAt?: number;
  context?: string;
  endedAt: number;
  reply: string;
  provider: string;
  model?: string;
  by?: NextPromptBy;
  text?: string;
}

const useTurnPrompt = (turn: IHintTurn | null, free: boolean, agent: boolean): IComposerSuggestion | null => {
  const generation = readGeneration();
  const machine = turn?.machine;
  const conv = turn?.conv;
  const turnId = turn?.turnId;
  const startedAt = turn?.startedAt;
  const endedAt = turn?.endedAt;
  const provider = turn?.provider;
  const model = turn?.model;
  const key =
    turn && machineNow(turn.machine) - turn.endedAt <= RETURN_MAX_MS
      ? scopeOf(turn.machine, turn.conv, turn.turnId, turn.startedAt, turn.context)
      : null;
  const done = useKey(doneStore, key) === true;
  const winner = useKey(displayed, key);
  const eligible = free && !!key && !done;
  const reply = turn?.reply;
  const local = useMemo(() => (eligible && reply ? localPrompt(reply) : null), [eligible, reply]);
  const surface =
    machine && endedAt !== undefined && machineNow(machine) - endedAt > FRESH_MS
      ? 'chat_return'
      : 'chat_reply';
  const returning = agent && surface === 'chat_return';
  const mode = usePromptMode(machine ?? null, eligible && (!!local || returning));
  const allow = eligible && mode !== 'off';
  const candidate =
    turn?.text &&
    validPromptLine(turn.text) &&
    !turn.text.startsWith('!') &&
    (turn.by === 'harness' ? provider === 'claude' : !turn.text.startsWith('/') && mode !== 'native') &&
    (!winner ||
      winner === turn.by ||
      (winner === 'local' && (!local || mode === 'native')) ||
      winner === 'metis')
      ? turn.text
      : null;
  // The chosen case may have expired while the chat was closed. Wait for its
  // lookup, then allow the runtime's ready answer when that case is gone.
  const checkCase = returning && mode === 'everywhere' && winner === 'metis';
  const { item, pending } = useTargetCandidate(
    allow && returning && mode === 'everywhere' && (checkCase || (!candidate && !local)) && !!conv,
    key ?? '',
    null,
    conv,
  );
  const remote = checkCase && (pending || item) ? null : candidate;
  const text = allow ? (remote ?? (mode === 'everywhere' ? (item?.text ?? local) : null)) : null;
  const by = remote ? turn?.by : item ? 'metis' : 'local';
  const mute = JSON.stringify([machine, provider, mode]);
  const wanted =
    agent && allow && !pending && !text && !turn?.text && (mode !== 'native' || provider === 'claude');

  useEffect(() => {
    if (!wanted || !key || !machine || !conv || !turnId || endedAt === undefined) return;
    const request = `${key}:${surface}:${mode === 'native' ? 'native' : 'auto'}`;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let live = true;
    let retried = false;
    const arm = () => {
      clearTimeout(timer);
      if (!live || document.visibilityState === 'hidden') return;
      timer = setTimeout(() => {
        if (
          generation !== readGeneration() ||
          asked.has(request) ||
          machineNow(machine) - endedAt > RETURN_MAX_MS
        )
          return;
        if ((muted.get(mute) ?? 0) > Date.now()) return;
        if (asked.size >= 512) asked.delete(asked.values().next().value!);
        asked.add(request);
        void suggestPrompt(machine, conv, turnId).done.then((end) => {
          if (generation !== readGeneration() || end.k !== 'failed') return;
          const { failure } = end;
          const never =
            failure.r === 'refused'
              ? failure.code === 'unsupported'
              : failure.code === 'http' && !end.retryable;
          if (never) {
            muted.set(mute, Date.now() + MUTE_MS);
            asked.delete(request);
          } else if (end.retryable || failure.code === 'conflict') {
            asked.delete(request);
            if (!retried) {
              retried = true;
              arm();
            }
          }
        });
      }, ASK_AFTER_MS);
    };
    arm();
    document.addEventListener('visibilitychange', arm);
    return () => {
      live = false;
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', arm);
    };
  }, [wanted, key, machine, conv, turnId, endedAt, mute, mode, surface, generation]);

  return useMemo(() => {
    if (!key || !text || !machine || !conv || !turnId || !by) return null;
    return {
      key: promptKey([key, by, item?.id, text]),
      text,
      source: by === 'model' ? undefined : t(`next.composer.hintSource.${by}`),
      onShow: () => {
        if (generation !== readGeneration()) return () => {};
        if (displayed.get(key) !== by) {
          if (displayed.size >= 512) displayed.delete(displayed.keys().next().value!);
          displayed.set(key, by);
        }
        return observePrompt(
          key,
          {
            id: item?.id ?? `chat:${startedAt ?? endedAt}:${by}`,
            machineId: machine,
            conversationId: conv,
            turnId,
            surface,
            source:
              item?.source ??
              (by === 'harness' ? 'harness_native' : by === 'model' ? 'small_model' : 'local'),
            sourceRef: item?.sourceRef,
            confidence: item?.confidence,
            safetyClass: item?.safetyClass,
            provider,
            model,
            generatedAt: item?.updatedAt ?? Date.now(),
          },
          text,
        );
      },
      onDone: () => {
        if (generation !== readGeneration()) return;
        if (item) dismissTarget(item.sourceRef);
        finish(key);
      },
      onTake: () => markSuggestionTaken(key),
      onDismiss: () => markSuggestionDismissed(key),
    };
  }, [key, text, by, item, conv, machine, turnId, startedAt, endedAt, provider, model, surface, generation]);
};

export const useNextPrompt = (
  record: Conversation | undefined,
  free: boolean,
  mayAsk: boolean,
): IComposerSuggestion | null => {
  const turn = record?.lastTurn;
  const ready = record && mayAsk && hintTurnOf(record) !== null;
  // Feed keys are conversation-local. During a move the old machine's
  // cached rows can outlive the new machine's conversation summary.
  const feed = useKey(feedStore, ready ? record.id : null);
  const ownFeed =
    ready && feed?.machineId === record.machineId && feed.source === 'live' && feed.loaded && !feed.error;
  const full = useKey(turnStore, ownFeed && turn ? feedKey(record.id, turn.id) : null)?.turn;
  const answer = useKey(
    entryStore,
    ready && full?.answerEntryId ? feedKey(record.id, full.answerEntryId) : null,
  );
  const hint = record?.nextPrompt;
  // The detailed feed can hear about a newer turn before the sidebar does.
  const newest = ownFeed ? feed.rows.findLast((row) => row.k === 'turn') : undefined;
  return useTurnPrompt(
    ready &&
      turn &&
      turn.endedAt !== null &&
      (!newest || newest.id === turn.id || newest.at < turn.startedAt) &&
      (!full ||
        (full.status === 'done' && full.startedAt === turn.startedAt && full.endedAt === turn.endedAt))
      ? {
          machine: record.machineId,
          conv: record.id,
          turnId: turn.id,
          startedAt: turn.startedAt,
          context: hintContext(record),
          endedAt: turn.endedAt,
          provider: record.provider,
          model: record.model?.id,
          reply: promptReply(turn, full, answer),
          ...(hint?.turnId === turn.id ? { text: hint.text, by: hint.by } : {}),
        }
      : null,
    free,
    true,
  );
};

export const useTalkPrompt = (turn: IHintTurn | null, free: boolean) => useTurnPrompt(turn, free, false);

export const reportChatPromptSent = (
  machine: MachineId,
  conv: string,
  turnId: string | undefined,
  text: string,
  startedAt?: number,
  context?: string,
) => {
  if (!turnId) return;
  const scope = scopeOf(machine, conv, turnId, startedAt, context);
  const ref = reportPromptSubmitted(scope, text, conv);
  if (ref) dismissTarget(ref);
  finish(scope);
};

export const forgetHints = () => {
  asked.clear();
  muted.clear();
  for (const key of [...displayed.keys()]) displayed.delete(key);
  for (const key of [...doneStore.keys()]) doneStore.delete(key);
};

onReadsForgotten(forgetHints);
