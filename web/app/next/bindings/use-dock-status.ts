// What the server does by itself for the open chat, as the dock over the field shows it: the model change that waits
// for the agent (conversation.pendingModel) and the steps of an agent that starts for a message. Everything comes from
// the stores the runtime fills; nothing here asks the server again.
import { useEffect, useState } from 'react';
import { refusalReason } from '@/next/features/chat/model-switch';
import {
  AGENT_NAMES,
  chatAgent,
  effortLabel,
  modelName,
  type IPickerAgent,
} from '@/next/features/composer/agents';
import {
  pendingLine,
  WHEN,
  type ILaunchStep,
  type IPendingLine,
} from '@/next/features/composer/launch-chain';
import { useLaunchChain } from '@/next/features/composer/use-launch-chain';
import type {
  Conversation,
  MachineAgent,
  Model,
  PendingModel,
  Provider,
  TransferWait,
} from '@/next/protocol/v2';
import type { MessageView } from '@/next/stores/messages';
import { t } from '@/next/i18n';

/** Messages the agent has not taken yet: queued, being typed, in its box, or still going to the runtime. */
const NOT_TAKEN: ReadonlySet<string> = new Set(['queued', 'typing', 'in-input', 'submitting']);

export const countWaiting = (messages: readonly MessageView[]): number =>
  messages.filter((m) => NOT_TAKEN.has(m.state.k)).length;

/** «Sonnet 5.5 · effort High», or only «effort High» when the model stays; the depth is named as the picker names it. */
const target = (line: IPendingLine, agent: IPickerAgent | null): string => {
  const parts: string[] = [];
  if (line.model) parts.push(agent ? modelName(agent, line.model) : line.model);
  if (line.effort) parts.push(t('next.modelSwitch.effort', { effort: effortLabel(line.effort) }));
  if (line.ultracode !== null) parts.push(ultracodeWord(line.ultracode));
  if (line.fast != null) parts.push(t(line.fast ? 'next.modelSwitch.fastOn' : 'next.modelSwitch.fastOff'));
  if (line.permission)
    parts.push(
      t('next.modelSwitch.permission', {
        mode: t(`next.picker.permission.${line.permission}`).toLowerCase(),
      }),
    );
  return parts.join(' · ');
};

const ultracodeWord = (on: boolean): string =>
  t(on ? 'next.modelSwitch.ultracodeOn' : 'next.modelSwitch.ultracodeOff');

const ULTRACODE_SENTENCE = {
  launch: {
    on: 'next.modelSwitch.pendingLaunchUltracodeOn',
    off: 'next.modelSwitch.pendingLaunchUltracodeOff',
  },
  turn: { on: 'next.modelSwitch.pendingTurnUltracodeOn', off: 'next.modelSwitch.pendingTurnUltracodeOff' },
} as const;

/** The sentence for a change that waits: after the turn, or when the agent starts. */
export const pendingSentence = (line: IPendingLine, agent: IPickerAgent | null): string => {
  const to = target(line, agent);
  const launch = line.when === WHEN.launch;
  if (line.model)
    return t(launch ? 'next.modelSwitch.pendingLaunch' : 'next.modelSwitch.pendingTurn', { to });
  const otherModes = line.fast != null || !!line.permission;
  if (!line.effort && line.ultracode !== null && !otherModes)
    return t(ULTRACODE_SENTENCE[launch ? 'launch' : 'turn'][line.ultracode ? 'on' : 'off']);
  if (!line.effort && otherModes)
    return t(launch ? 'next.modelSwitch.pendingLaunchModes' : 'next.modelSwitch.pendingTurnModes', { to });
  return t(launch ? 'next.modelSwitch.pendingLaunchEffort' : 'next.modelSwitch.pendingTurnEffort', {
    effort: line.effort ? effortLabel(line.effort) : '',
  });
};

/** What a move to another agent waits for. */
const MOVE_WAITS: Record<TransferWait, string> = {
  turn: 'next.modelSwitch.pendingTurn',
  question: 'next.modelSwitch.waitQuestion',
  permission: 'next.modelSwitch.waitPermission',
  background: 'next.modelSwitch.waitBackground',
  input: 'next.modelSwitch.waitInput',
  message: 'next.modelSwitch.waitMessage',
  agent: 'next.modelSwitch.waiting',
} as const;

/** The sentence for a move to another agent: what it waits for, then the old agent's stop and the new one's start. */
const moveSentence = (request: PendingModel, to: string): string => {
  if (request.phase === 'closing') return t('next.modelSwitch.closing', { to });
  if (request.phase === 'starting') return t('next.modelSwitch.starting', { to });
  return t(request.wait ? MOVE_WAITS[request.wait] : 'next.modelSwitch.waiting', { to });
};

export interface IDockStatus {
  pending: string | null;
  steps: ILaunchStep[] | null;
  switching: boolean;
}

const describeTarget = (agents: readonly MachineAgent[], provider: Provider, model: Model) => {
  const agent = chatAgent(agents, provider, model.profile);
  return [
    AGENT_NAMES[provider].short,
    model.profile && agent.name,
    modelName(agent, model.id),
    model.effort && effortLabel(model.effort),
  ]
    .filter(Boolean)
    .join(' · ');
};

// Show only a new refusal. Old log entries stay in the feed when a chat is reopened.
const useRefusal = (record: Conversation | undefined) => {
  const last = record?.modelLog?.at(-1);
  const key = JSON.stringify([record?.id, last]);
  const [seen, setSeen] = useState({ key, chat: record?.id, visible: false });
  if (key !== seen.key || (record?.pendingModel && seen.visible)) {
    setSeen({
      key,
      chat: record?.id,
      visible: seen.chat === record?.id && !!last?.refused && !record?.pendingModel,
    });
  }
  useEffect(() => {
    if (!seen.visible) return;
    const timer = setTimeout(() => setSeen({ ...seen, visible: false }), 6000);
    return () => clearTimeout(timer);
  }, [seen]);
  return seen.visible ? last : undefined;
};

export const useDockStatus = (
  record: Conversation | undefined,
  messages: readonly MessageView[],
  agent: IPickerAgent | null,
  agents: readonly MachineAgent[],
): IDockStatus => {
  const waiting = countWaiting(messages);
  const request = record?.pendingModel;
  const steps = useLaunchChain({ agent: record?.state.k, pending: request, waiting });
  const refused = useRefusal(record);
  const last = record?.modelLog?.at(-1);
  const provider = request?.provider ?? record?.provider;
  const profile = request?.provider ? request.profile : record?.model?.profile;
  const cross = provider !== record?.provider || profile !== record?.model?.profile;
  const [since, setSince] = useState(request?.since);
  if (request && since !== request.since) setSince(request.since);

  if (record && request && provider) {
    const to = describeTarget(agents, provider, { ...request, profile });
    if (request.phase) return { pending: moveSentence(request, to), steps: null, switching: true };
    const line = pendingLine(request, record.state.k, record.model);
    let pending: string;
    if (request.applying) pending = t('next.modelSwitch.applying', { to });
    else if (!line) pending = t('next.modelSwitch.waiting', { to });
    else if (
      cross ||
      (!line.model && !line.effort && line.ultracode === null && line.fast == null && !line.permission)
    )
      pending = t(
        line.when === WHEN.launch ? 'next.modelSwitch.pendingLaunch' : 'next.modelSwitch.pendingTurn',
        { to },
      );
    else pending = pendingSentence(line, agent);
    return { pending, steps: null, switching: cross || request.applying || request.id !== record.model?.id };
  }
  if (record && refused?.refused) {
    const to = describeTarget(agents, refused.toProvider ?? record.provider, refused.to);
    return {
      pending: t('next.modelSwitch.refused', { to, reason: refusalReason(refused.refused) }),
      steps: null,
      switching: false,
    };
  }
  // Removing a pending request can also mean cancellation or refusal. Only a logged application
  // with the corresponding confirmed model earns a check mark.
  const confirmed =
    last &&
    !last.refused &&
    since !== undefined &&
    last.at >= since &&
    record?.model?.id === last.to.id &&
    record.model.effort === last.to.effort &&
    (!last.toProvider || last.toProvider === record.provider) &&
    last.to.profile === record.model.profile;
  const shown = confirmed ? steps : steps?.filter((step) => step.id !== 'model');
  return { pending: null, steps: shown?.length ? shown : null, switching: false };
};
