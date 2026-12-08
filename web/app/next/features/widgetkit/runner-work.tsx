// The «работа раннера» widget, live: a chat that took work — started by the hub's assistant for a task,
// or delegated from a chat — is drawn as the `work` primitive from what its machine says of it (POST
// <platform>/runner-work: the plan of TodoWrite / update_plan, the step at work, the last call in words, since when).
// It is read again on every step of the runner — the chat's record moves on the convs channel — not on a timer of the
// feed. Done, the same place shows the result. A runner the machine does not know is never drawn as at work.
import { useEffect, useRef, useState } from 'react';
import { interrupt } from '@/next/commands';
import { platformPath } from '@/next/core/net/machine';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { shortModelName } from '@/next/features/composer/agents';
import { openConversation } from '@/next/features/app-views/agents';
import { useConversationOn } from '@/next/stores/conversations';
import { useMachine } from '@/next/stores/machines';
import type { ConvId, Conversation, MachineId } from '@/next/protocol/v2';
import { WidgetTree, type IWidgetAction, type TWidgetNode } from './widget-tree';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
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
  /** The agent's last words, used when there is no current step or action. */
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
  compact?: boolean;
}

/** The moments a runner's record moves for: its state, its steps, its background work. */
const stepOf = (c: Conversation) => [c.state.k, c.lastTurn?.toolCount, c.lastTurn?.status, c.bgAgents ?? 0];

type TWorkContext = Omit<IRunnerWorkProps, 'machine' | 'conv'> & { runner?: string };

function runnerWorkProps(w: IRunnerWork | null, p: TWorkContext): IWWorkProps {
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
    const current = w.plan.find((s) => s.state === 'now');
    if (w.state === 'waiting') props.now = 'Ждёт твоего ответа в чате';
    else if (current) props.now = current.text.slice(0, 160);
    else if (props.action) {
      props.now = (props.action[0].toUpperCase() + props.action.slice(1)).slice(0, 160);
      props.action = undefined;
    } else if (w.said) props.now = w.said.slice(0, 160);
    if (w.result) props.result = w.result.slice(0, 240);
  }
  return props;
}

/** The widget tree of a runner's work: the work primitive and its keys while it goes. */
export function runnerWorkTree(w: IRunnerWork | null, p: TWorkContext): TWidgetNode {
  const props = runnerWorkProps(w, p);
  const going = props.state === 'working' || props.state === 'waiting';
  const keys = [{ label: 'Открыть чат раннера', action: 'reply' as const, text: 'open', primary: !going }];
  if (going) keys.push({ label: 'Остановить', action: 'reply' as const, text: 'stop', primary: false });
  return {
    type: 'card',
    children: [{ type: 'work', props }, ...(w ? [{ type: 'keys' as const, props: { items: keys } }] : [])],
  } as TWidgetNode;
}

/** The live row inside a delegation card. Its summary and the chat header have separate actions. */
export function DelegationWork({ work, onStop }: { work: IRunnerWork | null; onStop: () => void }) {
  if (!work || (work.state !== 'working' && work.state !== 'waiting')) return null;
  const { plan, action } = work;
  const current = plan.findIndex((item) => item.state === 'now');
  const next = plan.findIndex((item) => item.state === 'next');
  const index = current >= 0 ? current : next;
  const step = plan[index];
  const label = step?.text || action || plan.at(-1)?.text;
  if (!label) return null;

  return (
    <details className="hx-deleg__work">
      <summary className="hx-deleg__work-summary">
        <Icon name="chevron-right" size="sm" />
        <strong className="hx-deleg__work-step" title={label}>
          {label}
        </strong>
        {plan.length > 0 && (
          <span className="hx-deleg__work-count">
            {t('next.apps.progressShort', { done: index >= 0 ? index + 1 : plan.length, total: plan.length })}
          </span>
        )}
      </summary>
      <div className="hx-deleg__work-body">
        {action && action !== label && <span className="hx-deleg__work-action">{action}</span>}
        {plan.length > 0 && (
          <ol className="hx-deleg__work-plan">
            {plan.map((item, index) => (
              <li key={index} data-state={item.state} aria-current={item === step ? 'step' : undefined}>
                {item.state === 'done' && <Icon name="check" size="sm" />}
                {item.text}
              </li>
            ))}
          </ol>
        )}
        <button type="button" className="hx-deleg__made" onClick={onStop}>
          {t('next.dockBar.stop')}
        </button>
      </div>
    </details>
  );
}

export function RunnerWork({ machine, conv, task, area = 'work', source, until, compact }: IRunnerWorkProps) {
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
  const context = { task, area, source, until, runner: node?.machine.name };
  if (work === undefined) return null;
  if (compact) return <DelegationWork work={work} onStop={() => interrupt(machine, conv)} />;
  const onAction = (a: IWidgetAction) => {
    if (a.text === 'open') openConversation(conv);
    if (a.text === 'stop') interrupt(machine, conv);
  };
  return <WidgetTree node={runnerWorkTree(work, context)} onAction={onAction} />;
}
