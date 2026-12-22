// The card of the chat's live session (ARKLUAL-18): a warm model session of the runtime steps through the person's
// computer for the chat's agent, and this card is its nested log under the chat. It shows the goal, the batches of
// actions with their status, the question the session waits on, the outcome, the time and the spend: text only, no
// terminal and no screen frames (the runtime keeps none). A correction typed here goes into the running turn; Stop
// interrupts it and cancels what runs on the device.
import { useEffect, useState } from 'react';
import { deviceId } from '@/next/core/device';
import { calmPoll } from '@/next/core/net/calm-poll';
import { machineApi } from '@/next/core/net/machine';
import { t } from '@/next/i18n';
import { DEVICE_HEADER, type ConvId, type MachineId } from '@/next/protocol/v2';
import '@/next/styles/live-session.css';

type LiveAction = { op: string; target?: string; execution?: string; effect?: string; error?: string };
type LiveEntry = {
  at: number;
  kind: string;
  text?: string;
  status?: string;
  batch?: string;
  actions?: LiveAction[];
};
type LiveTask = {
  id: string;
  device: string;
  goal: string;
  app?: string;
  state: 'running' | 'needs_input' | 'completed' | 'stopped';
  reason?: string;
  summary?: string;
  question?: string;
  steps: number;
  payer: { provider: string; model?: string; account?: string; fallback?: boolean; slow?: boolean };
  usage: { calls: number; input: number; output: number; cacheRead: number; cacheWrite: number };
  entries: LiveEntry[] | null;
  startedAt: number;
  endedAt?: number;
};

/** A window event: the card changed a task (asks the poll for a look at once). */
export const LIVE_CHANGED = 'live-session-changed';

/** How long an ended task stays on the card. */
const KEEP_ENDED_MS = 30 * 60_000;

const active = (task: LiveTask) => task.state === 'running' || task.state === 'needs_input';

const route = (conv: ConvId, task?: string): `/${string}` =>
  `/conversations/${encodeURIComponent(conv)}/computer/live${task ? `/${encodeURIComponent(task)}` : ''}`;

const elapsed = (task: LiveTask, now: number): string => {
  const seconds = Math.max(0, Math.round(((task.endedAt || now) - task.startedAt) / 1000));
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
};

const tokens = (task: LiveTask): string => {
  const sum = task.usage.input + task.usage.output + task.usage.cacheRead + task.usage.cacheWrite;
  return sum >= 1000 ? `${(sum / 1000).toFixed(sum >= 100_000 ? 0 : 1)}k` : String(sum);
};

const outcome = (task: LiveTask): string => {
  if (task.state === 'running') return t('next.liveSession.running');
  if (task.state === 'needs_input') return t('next.liveSession.waiting');
  if (task.state === 'completed') return t('next.liveSession.completed');
  const key = `next.liveSession.reason.${task.reason ?? 'cancelled'}`;
  const words = t(key);
  return t('next.liveSession.stopped', { reason: words === key ? (task.reason ?? '') : words });
};

const payerText = (task: LiveTask): string => {
  const who = task.payer.account || task.payer.provider;
  const parts = [t('next.liveSession.payer', { who, model: task.payer.model ?? task.payer.provider })];
  if (task.payer.fallback) parts.push(t('next.liveSession.fallback'));
  if (task.payer.slow) parts.push(t('next.liveSession.slow'));
  return parts.join(' · ');
};

const actionState = (action: LiveAction): string => {
  if (action.error) return 'failed';
  if (action.effect === 'confirmed') return 'done';
  return action.execution ?? 'pending';
};

function Entry({ entry }: { entry: LiveEntry }) {
  if (entry.kind === 'batch') {
    return (
      <li className="hx-live__entry" data-kind="batch" data-status={entry.status ?? 'running'}>
        <ul className="hx-live__acts">
          {(entry.actions ?? []).map((action, i) => (
            <li key={i} className="hx-live__act" data-state={actionState(action)}>
              <span className="hx-live__op">{action.op}</span>
              {action.target && <span className="hx-live__target">{action.target}</span>}
              {action.error && <span className="hx-live__err">{action.error}</span>}
            </li>
          ))}
        </ul>
      </li>
    );
  }
  if (!entry.text) return null;
  const words = entry.kind === 'approval' ? t('next.liveSession.approval', { what: entry.text }) : entry.text;
  return (
    <li className="hx-live__entry" data-kind={entry.kind}>
      {entry.kind === 'look' ? <span className="hx-live__look">{words}</span> : words}
    </li>
  );
}

function LiveTaskCard({
  machine,
  conv,
  task,
  now,
}: {
  machine: MachineId;
  conv: ConvId;
  task: LiveTask;
  now: number;
}) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const running = active(task);
  const entries = (task.entries ?? []).filter((entry) => entry.kind !== 'goal' && entry.kind !== 'outcome');

  async function post(body: { action: 'steer' | 'stop'; text?: string }) {
    setBusy(true);
    setFailed(false);
    try {
      const response = await fetch(machineApi(machine).http(route(conv, task.id)), {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json', [DEVICE_HEADER]: deviceId() },
        body: JSON.stringify(body),
        signal: AbortSignal.timeout(15_000),
      });
      if (!response.ok && response.status !== 409) throw new Error('live session refused');
      if (body.action === 'steer') setText('');
      window.dispatchEvent(new Event(LIVE_CHANGED));
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <details className="hx-live" data-state={task.state} open={running || undefined}>
      <summary className="hx-live__head">
        <span className="hx-live__dot" aria-hidden />
        <span className="hx-live__goal">{task.goal}</span>
        <span className="hx-live__meta">
          {outcome(task)} · {elapsed(task, now)} · {t('next.liveSession.steps', { n: task.steps })} ·{' '}
          {t('next.liveSession.tokens', { n: tokens(task) })}
        </span>
      </summary>
      <p className="hx-live__payer">{payerText(task)}</p>
      {entries.length > 0 && (
        <ol className="hx-live__log" aria-label={t('next.liveSession.log')}>
          {entries.map((entry, i) => (
            <Entry key={`${entry.at}:${i}`} entry={entry} />
          ))}
        </ol>
      )}
      {task.state === 'needs_input' && task.question && (
        <p className="hx-live__question" role="status">
          {task.question}
        </p>
      )}
      {!running && task.summary && <p className="hx-live__summary">{task.summary}</p>}
      {failed && <p role="alert">{t('next.liveSession.failed')}</p>}
      {running && (
        <form
          className="hx-live__steer"
          onSubmit={(event) => {
            event.preventDefault();
            if (text.trim()) void post({ action: 'steer', text: text.trim() });
          }}
        >
          <input
            className="hx-live__input"
            value={text}
            maxLength={4000}
            disabled={busy}
            placeholder={t(
              task.state === 'needs_input' ? 'next.liveSession.answer' : 'next.liveSession.correct',
            )}
            aria-label={t('next.liveSession.correct')}
            onChange={(event) => setText(event.target.value)}
          />
          <button type="submit" className="hx-gate__btn" disabled={busy || !text.trim()}>
            {t('next.liveSession.send')}
          </button>
          <button
            type="button"
            className="hx-gate__btn"
            data-variant="danger"
            disabled={busy}
            onClick={() => void post({ action: 'stop' })}
          >
            {t('next.liveSession.stop')}
          </button>
        </form>
      )}
    </details>
  );
}

export default function ChatLiveSession({
  machine,
  conversation,
}: {
  machine: MachineId;
  conversation: ConvId;
}) {
  const [tasks, setTasks] = useState<LiveTask[]>([]);
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const lifetime = new AbortController();
    let last = '';
    const stop = calmPoll({
      base: 2000,
      max: 15000,
      wakeOn: LIVE_CHANGED,
      look: async () => {
        const response = await fetch(machineApi(machine).http(route(conversation)), {
          credentials: 'same-origin',
          headers: { [DEVICE_HEADER]: deviceId() },
          signal: AbortSignal.any([lifetime.signal, AbortSignal.timeout(12_000)]),
        });
        if (!response.ok) return false;
        const body = (await response.json()) as { tasks: LiveTask[] | null };
        const list = body.tasks ?? [];
        const snapshot = JSON.stringify(list);
        const changed = snapshot !== last;
        if (!lifetime.signal.aborted && changed) {
          last = snapshot;
          setTasks(list);
        }
        setNow(Date.now());
        return changed || list.some(active);
      },
    });
    return () => {
      stop();
      lifetime.abort();
    };
  }, [machine, conversation]);

  const shown = tasks
    .filter((task) => active(task) || now - (task.endedAt ?? 0) < KEEP_ENDED_MS)
    .sort((a, b) => a.startedAt - b.startedAt)
    .slice(-3);
  if (shown.length === 0) return null;
  return (
    <section className="hx-live-tasks" aria-label={t('next.liveSession.title')}>
      {shown.map((task) => (
        <LiveTaskCard key={task.id} machine={machine} conv={conversation} task={task} now={now} />
      ))}
    </section>
  );
}
