import { locale, t } from '@/next/i18n';
import type { IModelChoice, IRoutine, IRun, IRunDot, IRoutinePatch } from './api';

export const tr = (key: string, params?: Record<string, string | number>) =>
  t('next.routines.' + key, params);
export const dateText = (iso?: string, short = false) => {
  if (!iso) return '';
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return '';
  const today = new Date();
  const time = { hour: '2-digit', minute: '2-digit' } as const;
  return d.toLocaleString(
    locale(),
    short && d.toDateString() === today.toDateString()
      ? time
      : {
          day: 'numeric',
          month: 'short',
          ...(short ? {} : time),
          ...(today.getFullYear() !== d.getFullYear() ? { year: 'numeric' } : {}),
        },
  );
};
export const join = (...items: (string | undefined | false)[]) => items.filter(Boolean).join(' · ');
export const providerName = { claude: 'Claude', codex: 'Codex', antigravity: 'Antigravity', qwen: 'Qwen' };
export const modelKey = ({ provider, model, effort }: IModelChoice) =>
  JSON.stringify([provider, model, effort || '']);
export const modelName = (m: IModelChoice) => [m.model, m.effort].filter(Boolean).join(' ');
export const modelsOf = (r: IRoutine): IModelChoice[] =>
  r.routine.modelChain ??
  (r.model && r.model !== 'default' && r.model !== 'auto'
    ? [{ model: r.model, provider: 'claude' as const }]
    : []);
export const modelText = (r: IRoutine, defaultModel: string, full = false) => {
  const chain = modelsOf(r);
  const first = chain[0];
  if (!first) return r.routine.workflow ? tr('auto') : join(tr('auto'), defaultModel);
  return full
    ? chain.map((m) => join(modelName(m), providerName[m.provider])).join(' → ')
    : join(modelName(first), providerName[first.provider]) +
        (chain.length > 1 ? ' +' + (chain.length - 1) : '');
};
export const modeOf = (r: IRoutine) =>
  r.routine.workflow?.execution === 'script'
    ? 'script'
    : (r.routine.workflow?.session ?? (r.routine.context === 'continue' ? 'persistent' : 'fresh'));
export const triggerOf = (r: IRoutine) => {
  const { words, workflow } = r.routine;
  const { schedule, source } = r.trigger;
  return (
    words ||
    join(schedule?.cron, schedule?.tz) ||
    join(workflow?.listen?.connection, workflow?.listen?.types?.join(', ')) ||
    source ||
    tr('event')
  );
};
export const glyph = (r: IRoutine) =>
  modeOf(r) === 'script'
    ? 'code-xml'
    : r.routine.workflow?.listen
      ? 'message-square'
      : r.trigger.schedule
        ? 'clock'
        : 'workflow';
export const scopeOf = (r: IRoutine) => {
  const w = r.routine.workflow;
  const names = [
    ...new Set(
      [
        w?.listen?.connection,
        ...(w?.grants ?? []).map((g) => g.connection),
        ...(r.routine.gateConnections ?? []),
      ].filter(Boolean),
    ),
  ];
  return (
    names.join(', ') ||
    w?.sources?.map((s) => s.label).join(', ') ||
    tr('autonomy.' + (r.routine.autonomy || 'read'))
  );
};
export const summaryOf = (r: IRoutine) =>
  (r.routine.workflow?.description || r.promptTemplate || '')
    .trim()
    .split(/\n\s*\n|\x60{3}|~{3}/)[0]
    .replace(/^#+\s+|\*\*/g, '')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1');
export const safeHref = (value?: string) => {
  if (!value || !/^https?:\/\//i.test(value) || /[\s\\]/.test(value)) return;
  try {
    const url = new URL(value);
    if (!url.username && !url.password) return url.href;
  } catch {
    return;
  }
};

type TSignal = Pick<IRunDot, 'status' | 'outcome'> &
  Partial<Pick<IRun, 'workerStatus' | 'errorCode' | 'retryAt'>>;
export const needsReview = (run: TSignal) =>
  [run.status, run.workerStatus, run.errorCode].some(
    (v) =>
      v &&
      /unknown|uncertain|unconfirmed|ambiguous|needs_attention|awaiting_approval|delivery_gap|reconcile/i.test(
        v,
      ),
  );
export const runKind = (run: TSignal) => {
  if (needsReview(run)) return 'review';
  if (run.status === 'skipped' || run.workerStatus === 'skipped') return 'skipped';
  if (run.status === 'failed' || run.status === 'rejected' || run.outcome === 'failed') return 'failed';
  if (run.outcome === 'quiet' || run.outcome === 'ok') return run.outcome;
  if (run.status === 'done' || run.status === 'approved' || run.status === 'merged') return 'ok';
  if (
    run.retryAt ||
    run.status === 'queued' ||
    run.workerStatus === 'wait_route' ||
    run.workerStatus === 'retry_wait'
  )
    return 'queued';
  return run.status === 'running' || run.status === 'dispatched' ? 'running' : 'review';
};
export const marks = {
  ok: ['g', 'circle-check', 'good'],
  quiet: ['q', 'circle-dashed', ''],
  skipped: ['q', 'circle-dashed', ''],
  review: ['w', 'triangle-alert', 'warn'],
  failed: ['r', 'circle-alert', 'fail'],
  running: ['b', 'clock', ''],
  queued: ['b', 'clock', ''],
} as const;
/** The list can already know about a new run while the detailed history still shows its predecessor. */
export const isCurrentRun = (last: IRun, dot?: IRunDot) =>
  !dot || dot.id === last.id || Date.parse(last.createdAt) >= Date.parse(dot.at);

export const statusOf = (r: IRoutine, last?: IRun) => {
  const dot = r.last?.[0];
  const latest = last && isCurrentRun(last, dot) ? last : dot;
  const kind = latest && runKind(latest);
  const busy = kind === 'running' || kind === 'queued';
  const review = kind === 'review';
  const issue = review || kind === 'failed' || Boolean(r.pausedReason) || (!busy && !!r.failStreak);
  const listening = !!r.routine.workflow?.listen && r.enabled && !issue && !busy;
  const text = review
    ? tr('review')
    : !r.enabled
      ? r.pausedReason || tr('paused')
      : busy
        ? tr(kind)
        : issue
          ? tr('failed')
          : listening
            ? tr('listening', { name: r.routine.workflow?.listen?.connection || triggerOf(r) })
            : dateText(r.next?.[0]) || triggerOf(r);
  return {
    busy,
    review,
    issue,
    listening,
    text,
    tone: review ? 'warn' : issue ? 'fail' : '',
    icon: review ? 'triangle-alert' : issue ? 'circle-alert' : !r.enabled ? 'pause' : busy ? 'clock' : '',
  };
};

// A pre-workflow rule that continues a chat or uses a shell gate cannot
// accept a chain. A capable hub still checks its revision on scalar changes.
export const scalarOnly = (r: IRoutine, capable: boolean) =>
  !capable || r.routine.context === 'continue' || !!r.routine.gate;
export const modelPatch = (r: IRoutine, choices: IModelChoice[], capable: boolean): IRoutinePatch => ({
  ...(scalarOnly(r, capable) ? { model: choices[0]?.model || 'default' } : { modelChain: choices }),
  ...(capable ? { expectedUpdatedAt: r.updatedAt } : {}),
});
export const moveChoice = (choices: IModelChoice[], from: number, to: number) => {
  if (from < 0 || from >= choices.length || to < 0 || to >= choices.length || from === to) return choices;
  const next = choices.slice();
  next.splice(to, 0, ...next.splice(from, 1));
  return next;
};
export const restriction = (code: string) => {
  const key = 'restriction.' + code;
  const label = tr(key);
  return label === 'next.routines.' + key ? code : label;
};
