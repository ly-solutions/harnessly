// The card of the chat's live session (ARKLUAL-18): a warm model session of the runtime steps through the person's
// computer for the chat's agent, and this card is its nested log under the chat. It shows the goal, the batches of
// actions with their status, the question the session waits on, the outcome, the time and the spend: text only, no
// terminal and no screen frames (the runtime keeps none). A correction typed here goes into the running turn; Stop
// interrupts it and cancels what runs on the device.
import { useEffect, useState } from 'react';
import Icon from '@/next/ui/icon';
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
  return words === key ? t('next.liveSession.stopped', { reason: task.reason ?? '' }) : words;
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

const normalized = (text?: string) => text?.trim().replace(/\s+/gu, ' ');

// The runtime records the current question twice: once in the journal and
// once on the task. Repeated failed retries may also have identical wording.
function journal(task: LiveTask, question?: string) {
  const entries: LiveEntry[] = [];
  for (const entry of task.entries ?? []) {
    if (entry.kind === 'goal' || entry.kind === 'outcome') continue;
    if (question && entry.kind === 'ask' && normalized(entry.text) === normalized(question)) continue;
    const previous = entries.at(-1);
    if (
      entry.kind === 'error' &&
      previous?.kind === 'error' &&
      normalized(previous.text) === normalized(entry.text)
    )
      continue;
    entries.push(entry);
  }
  return entries;
}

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
  const [expanded, setExpanded] = useState(false);
  const question = task.state === 'needs_input' ? task.question?.trim() : undefined;
  const entries = journal(task, question);
  const last = entries.at(-1);
  // Only an outstanding device approval is urgent. A later action or
  // response closes it. Past requests remain in the journal.
  const approval = running && last?.kind === 'approval' ? last : undefined;
  if (approval) entries.pop();
  const errors: string[] = [];
  while (entries.at(-1)?.kind === 'error') {
    const error = entries.pop()?.text;
    if (error) errors.push(error);
  }
  errors.reverse();
  const batch = entries.at(-1);
  // A failed action still needs a visible reason when the log is closed.
  if (!expanded && batch?.kind === 'batch') {
    for (const action of batch.actions ?? []) {
      if (!action.error && !['failed', 'refused', 'unknown'].includes(actionState(action))) continue;
      const message = action.error || action.op;
      if (normalized(message) !== normalized(errors.at(-1))) errors.push(message);
    }
  }
  const failure = task.state === 'stopped' && task.reason !== 'cancelled';
  const summary = !running && (failure || expanded) ? task.summary?.trim() : undefined;
  const label = t(question ? 'next.liveSession.answer' : 'next.liveSession.correct');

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
    <article className="hx-live" data-state={task.state} data-expanded={expanded}>
      <div className="hx-live__bar">
        <button
          type="button"
          className="hx-live__head"
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          <span className="hx-live__dot" aria-hidden />
          <span className="hx-live__state">{outcome(task)}</span>
          {task.app && <span className="hx-live__app">{task.app}</span>}
          <Icon name="chevron-down" size="sm" className="hx-live__chev" />
        </button>
        {running && (
          <button
            type="button"
            className="hx-live__stop"
            disabled={busy}
            onClick={() => void post({ action: 'stop' })}
          >
            {t('next.liveSession.stop')}
          </button>
        )}
      </div>
      {(!question || normalized(task.goal) !== normalized(question)) && (
        <p className="hx-live__goal">{task.goal}</p>
      )}
      {expanded && (
        <div className="hx-live__details">
          <p className="hx-live__meta">
            {elapsed(task, now)} · {t('next.liveSession.steps', { n: task.steps })} ·{' '}
            {t('next.liveSession.tokens', { n: tokens(task) })}
          </p>
          <p className="hx-live__payer">{payerText(task)}</p>
          {entries.length > 0 && (
            <ol className="hx-live__log" aria-label={t('next.liveSession.log')}>
              {entries.map((entry, i) => (
                <Entry key={`${entry.at}:${i}`} entry={entry} />
              ))}
            </ol>
          )}
        </div>
      )}
      {errors.map(
        (error, i) =>
          error &&
          normalized(error) !== normalized(summary) && (
            <p key={i} className="hx-live__err">
              {error}
            </p>
          ),
      )}
      {approval && (
        <p className="hx-live__question" role="status">
          {t('next.liveSession.approval', { what: approval.text ?? '' })}
        </p>
      )}
      {question && (
        <p className="hx-live__question" role="status">
          {question}
        </p>
      )}
      {summary && <p className={failure ? 'hx-live__err' : 'hx-live__summary'}>{summary}</p>}
      {failed && (
        <p className="hx-live__err" role="alert">
          {t('next.liveSession.failed')}
        </p>
      )}
      {running && (
        <form
          className="hx-live__steer"
          onSubmit={(event) => {
            event.preventDefault();
            if (!busy && text.trim()) void post({ action: 'steer', text: text.trim() });
          }}
        >
          <input
            className="hx-live__input"
            value={text}
            maxLength={4000}
            disabled={busy}
            placeholder={label}
            aria-label={label}
            onChange={(event) => setText(event.target.value)}
          />
          <button type="submit" className="hx-gate__btn" disabled={busy || !text.trim()}>
            {t('next.liveSession.send')}
          </button>
        </form>
      )}
    </article>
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

  // Recent completions must not push an outstanding question or a Stop
  // button out of the three most recent cards.
  const current = tasks.filter(active);
  const recent = tasks
    .filter((task) => !active(task) && now - (task.endedAt ?? 0) < KEEP_ENDED_MS)
    .sort((a, b) => b.startedAt - a.startedAt)
    .slice(0, Math.max(0, 3 - current.length));
  const shown = [...recent, ...current].sort((a, b) => a.startedAt - b.startedAt);
  if (shown.length === 0) return null;
  return (
    <section className="hx-live-tasks" aria-label={t('next.liveSession.title')}>
      {shown.map((task) => (
        <LiveTaskCard
          key={`${task.id}:${active(task)}`}
          machine={machine}
          conv={conversation}
          task={task}
          now={now}
        />
      ))}
    </section>
  );
}
