// The «работа раннера» widget, live: a chat that took work — started by the hub's assistant for a task,
// or delegated from a chat — is drawn as the `work` primitive from what its machine says of it (POST
// <platform>/runner-work: the plan of TodoWrite / update_plan, the step at work, the last call in words, since when).
// It is read again on every step of the runner — the chat's record moves on the convs channel — not on a timer of the
// feed. Done, the same place shows the result. A runner the machine does not know is never drawn as at work.
import { useEffect, useMemo, useRef, useState } from 'react';
import { interrupt } from '@/next/commands';
import { platformPath } from '@/next/core/net/machine';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { shortModelName } from '@/next/features/composer/agents';
import { openConversation } from '@/next/features/app-views/agents';
import { useConversationOn } from '@/next/stores/conversations';
import { useMachine } from '@/next/stores/machines';
import type { ConvId, Conversation, MachineId } from '@/next/protocol/v2';
import { WidgetTree, type IWidgetAction, type TWidgetNode } from './widget-tree';
import type { IWWorkProps } from './primitives.gen';

/** What the machine answers of a runner. */
export interface IRunnerWork {
  title: string;
  state: 'working' | 'waiting' | 'done' | 'failed' | 'stopped';
  startedAt: number;
  endedAt?: number;
  model?: string;
  plan: { text: string; state: 'done' | 'now' | 'next' }[];
  action?: string;
  /** The agent's last words, first sentence: the step when it keeps no plan. */
  said?: string;
  /** No plan kept: the steps are the agent's calls grouped into stages. */
  derived?: boolean;
  result?: string;
  tools: number;
}

export interface IRunnerWorkProps {
  machine: MachineId;
  conv: ConvId;
  /** The task it works on, when there is one. */
  task?: string;
  area?: 'work' | 'life';
  /** «Откуда: …» — what the work was taken by. */
  source?: string;
  /** «Напишу, когда выкачу». */
  until?: string;
}

/** The moments a runner's record moves for: its state, its steps, its background work. */
const stepOf = (c: Conversation) => [c.state.k, c.lastTurn?.toolCount, c.lastTurn?.status, c.bgAgents ?? 0];

/** The widget tree of a runner's work: the work primitive and its keys while it goes. */
export function runnerWorkTree(
  w: IRunnerWork | null,
  p: Omit<IRunnerWorkProps, 'machine' | 'conv'> & { runner?: string },
): TWidgetNode {
  const props: IWWorkProps = {
    state: w?.state ?? 'stopped',
    area: p.area,
    runner: [p.runner, w?.model ? shortModelName(w.model) : ''].filter(Boolean).join(' · ') || undefined,
    task: p.task,
    source: p.source,
    until: p.until,
  };
  if (!w) {
    props.result = 'Раннер не отвечает: его машина не на связи или чат удалён';
  } else {
    props.started = new Date(w.startedAt).toISOString();
    if (w.endedAt) props.ended = new Date(w.endedAt).toISOString();
    props.steps = w.plan.slice(0, 20);
    props.action = w.action?.slice(0, 200) || undefined;
    if (w.state === 'waiting') props.now = 'Ждёт твоего ответа в чате';
    else if ((w.derived || !w.plan.some((s) => s.state === 'now')) && w.said)
      props.now = w.said.slice(0, 160);
    if (w.result) props.result = w.result.slice(0, 240);
    // No words and no plan: the last action is the step itself, said once.
    if (!props.now && !w.plan.some((s) => s.state === 'now') && props.action) {
      props.now = props.action[0].toUpperCase() + props.action.slice(1);
      props.action = undefined;
    }
  }
  const going = props.state === 'working' || props.state === 'waiting';
  const keys = [{ label: 'Открыть чат раннера', action: 'reply' as const, text: 'open', primary: !going }];
  if (going) keys.push({ label: 'Остановить', action: 'reply' as const, text: 'stop', primary: false });
  return {
    type: 'card',
    children: [{ type: 'work', props }, ...(w ? [{ type: 'keys' as const, props: { items: keys } }] : [])],
  } as TWidgetNode;
}

export function RunnerWork({ machine, conv, task, area = 'work', source, until }: IRunnerWorkProps) {
  const record = useConversationOn(conv, stepOf);
  const node = useMachine(machine);
  const [work, setWork] = useState<IRunnerWork | null | undefined>(undefined);
  const step = record ? JSON.stringify(stepOf(record)) : '';
  const last = useRef(0);
  useEffect(() => {
    let live = true;
    // A burst of steps reads once; the last of them still comes.
    const wait = Math.max(0, 1500 - (Date.now() - last.current));
    const t = window.setTimeout(() => {
      last.current = Date.now();
      runtimeJson<IRunnerWork>(machine, platformPath('/runner-work'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ conversationId: conv }),
      })
        .then((w) => live && setWork(w))
        .catch(() => live && setWork(null));
    }, wait);
    return () => {
      live = false;
      window.clearTimeout(t);
    };
  }, [machine, conv, step]);
  const tree = useMemo(
    () => runnerWorkTree(work ?? null, { task, area, source, until, runner: node?.machine.name }),
    [work, task, area, source, until, node?.machine.name],
  );
  if (work === undefined) return null;
  const onAction = (a: IWidgetAction) => {
    if (a.text === 'open') openConversation(conv);
    if (a.text === 'stop') interrupt(machine, conv);
  };
  return <WidgetTree node={tree} onAction={onAction} />;
}
