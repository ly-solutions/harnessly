// A chat goes on with another agent, account or vendor in place: which it can go to, how the new one gets what was said,
// and what the person can do while the change waits. The runtime owns the change (conversation.pendingModel); a runtime
// without the feature model-transfer moves only a chat at rest between Claude and Codex, and cannot be told how.
import { useMemo, useState } from 'react';
import { switchModelHere } from '@/next/commands';
import { failureText } from '@/next/bindings/outcome';
import { pickerAgents, type IPickerAgent } from '@/next/features/composer/agents';
import { refusalReason } from '@/next/features/chat/model-switch';
import type { ConvId, Conversation, Effort, MachineId, ModelCarry, TransferWait } from '@/next/protocol/v2';
import { useConnection } from '@/next/stores/connection';
import { conversationsStore } from '@/next/stores/conversations';
import { useMachine } from '@/next/stores/machines';
import { t } from '@/next/i18n';

export interface ISeatSwitch {
  /** The agents the chat can go on with, the one it has left out. */
  agents: readonly IPickerAgent[];
  /** The runtime takes how the history goes over, a change of mind and «now». */
  carries: boolean;
  /** Nothing can be asked at the moment: no connection, or a change is under way that cannot be replaced. */
  disabled: boolean;
  busy: boolean;
  /** Settles once the runtime took the change; rejects with the reason in words. */
  apply: (target: IPickerAgent, model: string, effort: Effort | null, carry?: ModelCarry) => Promise<void>;
  /** Of a change that waits: do it now, call it off; null where it cannot be done. */
  now: (() => Promise<void>) | null;
  cancel: (() => Promise<void>) | null;
}

/** The agent the chat has ran out of its limit: it can write no summary, and the new one reads the chat by a link. */
export const outOfLimit = (
  record: Pick<Conversation, 'limited' | 'terminalFailure' | 'queue'> | undefined,
): boolean =>
  !!record && (!!record.limited || !!record.terminalFailure || record.queue.paused?.reason === 'limited');

/** What a waiting change can be hurried out of. A message on its way and an agent that starts settle by themselves. */
const HURRIED: ReadonlySet<TransferWait | undefined> = new Set<TransferWait>([
  'turn',
  'question',
  'permission',
  'background',
  'input',
]);

export const useSeatSwitch = (
  machine: MachineId,
  conv: ConvId,
  record: Conversation | undefined,
): ISeatSwitch | null => {
  const view = useMachine(machine);
  const live = useConnection(machine)?.k === 'live';
  const [busy, setBusy] = useState(false);
  const carries = view?.features.includes('model-transfer') ?? false;
  const listed = view?.machine.agents;
  const provider = record?.provider;
  const profile = record?.model?.profile ?? null;
  const possible = useMemo(() => {
    if (!provider || !view?.features.includes('model-switch')) return null;
    const all = pickerAgents(listed ?? []);
    if (!carries) {
      const own = all.find((a) => a.provider === provider && (a.profile ?? null) === profile);
      if (provider === 'antigravity' || own?.canSwitch !== true) return null;
    }
    return all.filter(
      (a) =>
        a.available &&
        a.canSwitch &&
        (carries || a.provider !== 'antigravity') &&
        (a.provider !== provider || (a.profile ?? null) !== profile),
    );
  }, [listed, view?.features, provider, profile, carries]);
  if (!record || !possible) return null;

  const pending = record.pendingModel;
  const ask = async (...args: Parameters<typeof switchModelHere>) => {
    setBusy(true);
    const result = await switchModelHere(...args).done.finally(() => setBusy(false));
    if (result.k === 'failed')
      throw new Error(
        result.failure.r === 'refused' ? refusalReason(result.failure.code) : failureText(result.failure),
      );
  };
  const waits = carries && live && !busy && pending?.phase === 'waiting';
  return {
    agents: possible,
    carries,
    disabled: !live || (!carries && !!pending),
    busy,
    apply: async (target, model, effort, carry) => {
      const current = conversationsStore.get(conv);
      const offer = possible
        .find((a) => a.provider === target.provider && a.profile === target.profile && a.name === target.name)
        ?.models.find((m) => m.id === model);
      if (
        !current ||
        (!carries && current.pendingModel) ||
        current.provider !== record.provider ||
        (current.model?.profile ?? null) !== profile ||
        !offer ||
        (effort && !offer.efforts.includes(effort)) ||
        !live ||
        busy
      )
        throw new Error(t('next.picker.switchUnavailable'));
      await ask(
        machine,
        conv,
        target.provider,
        target.profile ?? null,
        model,
        effort,
        carries ? { carry } : {},
      );
    },
    now:
      waits && pending.provider && HURRIED.has(pending.wait)
        ? () =>
            ask(machine, conv, pending.provider!, pending.profile ?? null, pending.id, pending.effort, {
              carry: pending.carry,
              now: true,
            })
        : null,
    // A change is called off by naming the agent the chat has.
    cancel:
      waits && record.model
        ? () =>
            ask(
              machine,
              conv,
              record.provider,
              record.model!.profile ?? null,
              record.model!.id,
              record.model!.effort,
            )
        : null,
  };
};
