// «Перенести чат» of a chat on the page: the dialog that asks the hub where the chat can go and moves it, the
// line over the field of a move that waits for the agent, and what a chat that already went on elsewhere shows instead
// of its field. The new chat opens when it is there; any failure leaves this chat as it was. A chat of another machine
// than the picked one needs no move to be written to: the page talks to every machine of the person, and the chat's
// field goes to its own machine.
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  fetchMoveStatus,
  fetchMoveTargets,
  readSleepMove,
  setSleepMove,
  type IMoveAgent,
  type IMoved,
} from '@/next/features/chat-move/api';
import MoveSheet, { type IMoveChoice, type IMoveFacts } from '@/next/features/chat-move/move-sheet';
import type { ICurrentModel } from '@/next/features/chat-move/plan';
import {
  arrive,
  atWork,
  carryChat,
  carryLater,
  dropCarry,
  movedStore,
  WAIT,
  waitingStore,
  type ICarry,
} from '@/next/bindings/chat-move-carry';
import { settled } from '@/next/bindings/outcome';
import { useMachineLimits } from '@/next/bindings/use-limits';
import { interrupt } from '@/next/commands';
import { useKey } from '@/next/core/store';
import { modelName, pickerAgents, chatAgent } from '@/next/features/composer/agents';
import { useProviderMedia } from '@/next/features/composer/provider-media';
import { leftOf, limitsOfOwner, limitsOwnerOf, modelLimits, windowsOf } from '@/next/features/limits/model';
import { useNow } from '@/next/features/limits/use-now';
import { goTo, ROUTE } from '@/next/routes/routes';
import { useConversationOn } from '@/next/stores/conversations';
import { machinesStore, useMachine } from '@/next/stores/machines';
import { useMoveEnabled, useMoveVmRequest } from '@/next/stores/chat-move';
import type { Conversation, ConvId, MachineAgent, MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';
import { t } from '@/next/i18n';

/** A move that waits, as the line over the field says it. */
export interface IMoveLine {
  text: string;
  /** Opens the dialog again after a failure. */
  again: (() => void) | null;
  /** Calls it off, or takes the failure away; null while the chat is on its way. */
  drop: (() => void) | null;
}

export interface IChatMove {
  /** Where this chat went on, when it did: its field gives way to a note. */
  moved: IMoved | null;
  /** Opens the chat it went on in. */
  openMoved: () => void;
  line: IMoveLine | null;
  sheet: ReactNode;
}

const NO_AGENTS: readonly MachineAgent[] = [];
/** What the dialog reads of the chat's record. */
const moveView = (c: Conversation) => [c.provider, c.model?.id, c.model?.profile, atWork(c.state.k)];

const hostOf = (machineId: string): string | null => machinesStore.get(machineId)?.machine.host || null;

interface ISheetOfProps {
  machine: MachineId;
  conv: string;
  open: boolean;
  onClose: () => void;
}

const SheetOf = ({ machine, conv, open, onClose }: ISheetOfProps) => {
  const record = useConversationOn(conv as ConvId, moveView);
  const view = useMachine(machine);
  const [target, setTarget] = useState<string | null>(null);
  const picked = open ? target : null;
  const there = useMachine(picked);
  const media = useProviderMedia(picked);
  const limits = useMachineLimits(picked);
  const now = Math.floor(useNow() / 1000);
  const shown = useRef(open);
  useEffect(() => {
    shown.current = open;
  }, [open]);

  const provider = record?.provider;
  const profile = record?.model?.profile ?? null;
  const id = record?.model?.id ?? null;
  const here = view?.machine.agents ?? NO_AGENTS;
  const current = useMemo<ICurrentModel | null>(
    () =>
      provider
        ? { provider, profile, id, label: modelName(chatAgent(here, provider, profile ?? undefined), id) }
        : null,
    [provider, profile, id, here],
  );

  const agents = there?.machine.agents ?? NO_AGENTS;
  const facts = useMemo<IMoveFacts>(
    () => ({
      agents: pickerAgents(agents),
      media,
      left: (agent: IMoveAgent, model: string) => {
        const owner = limitsOwnerOf({ provider: agent.provider, profile: agent.profile || null });
        if (!limits || !owner) return null;
        const windows = windowsOf(modelLimits(limitsOfOwner(limits, owner), owner.provider, model), now);
        return windows.length > 0 ? Math.min(...windows.map((w) => leftOf(w.window))) : null;
      },
    }),
    [agents, media, limits, now],
  );

  const load = useCallback(async () => {
    const targets = await fetchMoveTargets(machine, conv);
    if (!targets.source.sleepMove) return targets;
    const sleepTarget = await readSleepMove(machine, conv).catch(() => '');
    return { ...targets, source: { ...targets.source, sleepTarget } };
  }, [machine, conv]);
  const carryOf = useCallback(
    (choice: IMoveChoice): ICarry => ({
      opId: choice.opId,
      machine,
      conv,
      target: choice.target.machineId,
      called: choice.called,
      provider: choice.agent.provider,
      profile: choice.agent.profile,
      model: choice.model.id,
      files: choice.withoutFiles ? 'none' : 'all',
    }),
    [machine, conv],
  );
  const onMove = useCallback(
    async (choice: IMoveChoice) => {
      // The chat goes now: what waited for its agent is this same wish.
      dropCarry(conv);
      try {
        const moved = await carryChat(carryOf(choice), choice.target, choice.withChanges === true);
        void arrive(conv, moved, choice.called);
      } catch (failure) {
        // The dialog was closed meanwhile: nobody would read the reason there.
        if (!shown.current)
          toast(t('next.moveVm.waitFailed', { machine: choice.called }), {
            tone: 'error',
            description: failure instanceof Error ? failure.message : undefined,
          });
        throw failure;
      }
    },
    [conv, carryOf],
  );
  const onWait = useCallback((choice: IMoveChoice) => carryLater(carryOf(choice)), [carryOf]);
  const onStop = useCallback(() => settled(interrupt(machine, conv as ConvId)), [machine, conv]);
  const onSleep = useCallback(
    (choice: IMoveChoice | null) =>
      setSleepMove(
        machine,
        conv,
        choice
          ? {
              targetMachineId: choice.target.machineId,
              provider: choice.agent.provider,
              ...(choice.agent.profile ? { profile: choice.agent.profile } : {}),
              model: { id: choice.model.id },
            }
          : null,
      ),
    [machine, conv],
  );

  return (
    <MoveSheet
      open={open}
      onClose={onClose}
      load={load}
      onMove={onMove}
      onWait={onWait}
      onStop={onStop}
      onSleep={onSleep}
      current={current}
      here={view?.machine.name}
      hostOf={hostOf}
      working={atWork(record?.state.k)}
      facts={facts}
      onTarget={setTarget}
    />
  );
};

export function useChatMove(machine: MachineId, conv: string): IChatMove {
  const enabled = useMoveEnabled(machine);
  const [open, setOpen] = useState(false);
  const moved = useKey(movedStore, conv) ?? null;
  const waiting = useKey(waitingStore, conv);

  // Where the chat went, asked once the switch is known to be on for its machine (a machine without it has no moves).
  useEffect(() => {
    if (!enabled) return;
    let alive = true;
    void fetchMoveStatus(machine, conv).then((status) => {
      if (alive) movedStore.set(conv, status.moved);
    });
    return () => {
      alive = false;
    };
  }, [enabled, machine, conv]);

  const show = useCallback(() => setOpen(true), []);
  useMoveVmRequest(conv, show);

  const line = useMemo<IMoveLine | null>(() => {
    if (!waiting) return null;
    const drop = () => dropCarry(conv);
    if (waiting.state === WAIT.moving)
      return { text: t('next.moveVm.movingLine', { machine: waiting.called }), again: null, drop: null };
    if (waiting.state === WAIT.failed)
      return {
        text: `${t('next.moveVm.waitFailed', { machine: waiting.called })}. ${waiting.reason ?? ''}`.trim(),
        again: () => {
          drop();
          setOpen(true);
        },
        drop,
      };
    return { text: t('next.moveVm.waitLine', { machine: waiting.called }), again: null, drop };
  }, [waiting, conv]);

  return {
    moved,
    openMoved: () => {
      if (moved) goTo({ kind: ROUTE.chat, id: moved.toConv });
    },
    line,
    sheet: enabled ? (
      <SheetOf machine={machine} conv={conv} open={open} onClose={() => setOpen(false)} />
    ) : null,
  };
}
