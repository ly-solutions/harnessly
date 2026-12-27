// The person's routines (docs/hub/routines.md): recurring agent tasks the hub keeps and runs. The page asks
// its runtime (`<platform>/routines`), the runtime's agent signs the call and the hub answers for the machine's owner.
import { useCallback, useEffect, useState } from 'react';
import { platformPath } from '@/next/core/net/machine';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { keepRead, keptRead } from '@/next/stores/kept-reads';

export type TOutcome = 'ok' | 'quiet' | 'failed';
export type TWhen = 'changed' | 'always' | 'failure' | 'never';
export type TAutonomy = 'read' | 'draft' | 'act';
export type TChannel = 'notice' | 'telegram' | 'messenger' | 'mail' | 'file' | 'doc';

export const MODELS = ['', 'sonnet', 'haiku', 'opus'] as const;

export interface ICheck {
  kind: 'contains' | 'regex' | 'artifact' | 'file' | 'fresh';
  value?: string;
  label?: string;
}

export interface IModelChoice {
  provider: 'claude' | 'codex' | 'antigravity' | 'qwen';
  model: string;
  effort?: string;
}

export interface IWorkflow {
  version: 1;
  description: string;
  steps: { title: string; detail: string }[];
  format?: string;
  example?: string;
  onFailure?: string;
  execution?: 'script' | 'agent';
  sources?: { label: string; url: string }[];
  grants?: { connection: string; tools: string[]; resources: string[] }[];
  session?: 'fresh' | 'persistent' | 'partitioned';
  listen?: { types: string[]; connection: string; threads: string[] };
}

export interface IRoutineSpec {
  workflow?: IWorkflow;
  modelChain?: IModelChoice[];
  context?: string;
  machine?: string;
  gate?: unknown;
  gateJs?: string;
  gateConnections?: string[];
  words?: string;
  autonomy?: TAutonomy;
  once?: boolean;
  until?: string;
  budgetUsd?: number;
  chatId?: string;
  delivery: { when?: TWhen; channels?: TChannel[]; file?: string };
  checks?: ICheck[];
}

export interface IRunDot {
  id: string;
  at: string;
  errorCode?: string;
  status: string;
  outcome?: TOutcome;
}

export interface IRoutine {
  id: string;
  name: string;
  promptTemplate: string;
  model: string;
  enabled: boolean;
  pausedReason?: string;
  state?: string;
  failStreak?: number;
  machineId?: string;
  createdAt: string;
  updatedAt: string;
  trigger: { source?: string; schedule?: { cron: string; tz?: string } };
  routine: IRoutineSpec;
  next: string[];
  last: IRunDot[];
  stats: { runs: number; ok: number; quiet: number; failed: number };
}

export interface IArtifact {
  kind: string;
  title: string;
  url?: string;
  meta?: string;
}

export interface ICheckResult {
  label: string;
  ok: boolean;
  out?: string;
}

export interface IRunResult {
  summary?: string;
  body?: string;
  artifacts?: IArtifact[];
  checks?: ICheckResult[];
  delivered?: string[];
  error?: string;
  model?: string;
  manual?: boolean;
  said?: TOutcome;
}

export interface IRun {
  id: string;
  ruleId: string;
  fingerprint: string;
  status: string;
  outcome?: TOutcome;
  eventPayload?: unknown;
  conversationId?: string;
  machineId?: string;
  summary?: string;
  error?: string;
  createdAt: string;
  dispatchedAt?: string;
  finishedAt?: string;
  result?: IRunResult;
  workerStatus?: string;
  sessionId?: string;
  deliveryStatus?: string;
  fallbackTrail?: { provider: string; model?: string; outcome?: string; reason?: string }[];
  retryAt?: string;
  attempts?: number;
  actualProvider?: string;
  actualModel?: string;
  errorCode?: string;
  errorHint?: string;
  costMicros?: number;
}

export interface IRoutinesList {
  routines: IRoutine[];
  defaultModel: string;
  capabilities?: {
    workflowVersion: number;
    features: string[];
    restrictions: string[];
    models: IModelChoice[];
  };
}

const base = () => platformPath('/routines');
const json = (body: unknown): RequestInit => ({
  headers: { 'content-type': 'application/json' },
  body: JSON.stringify(body),
});

// Older summaries can omit the spec or trigger. Apply the same defaults to
// persisted and live lists, without inventing a schedule, access or models.
const normalizeList = (list: IRoutinesList): IRoutinesList => ({
  ...list,
  defaultModel: list.defaultModel ?? '',
  routines: list.routines.map((r) => ({
    ...r,
    trigger: r.trigger ?? {},
    routine: r.routine ?? { delivery: {} },
    last: r.last ?? [],
    next: r.next ?? [],
  })),
});

const validRun = (run: IRunDot | IRun, at: string) =>
  typeof run?.id === 'string' &&
  !!run.id &&
  typeof run.status === 'string' &&
  !!run.status &&
  typeof at === 'string' &&
  Number.isFinite(Date.parse(at));

const validSummary = (r: IRoutine) =>
  typeof r?.id === 'string' &&
  !!r.id &&
  typeof r.name === 'string' &&
  typeof r.enabled === 'boolean' &&
  (r.last == null || (Array.isArray(r.last) && r.last.every((run) => validRun(run, run?.at)))) &&
  (r.next == null || Array.isArray(r.next));

export const listRoutines = async (m: MachineId, signal?: AbortSignal) => {
  const list = await runtimeJson<IRoutinesList>(m, base(), { signal });
  // Even an empty list has an explicit array. A different envelope is not a successful empty read.
  if (!Array.isArray(list?.routines) || !list.routines.every(validSummary)) {
    throw new Error(t('next.routines.offTitle'));
  }
  return normalizeList(list);
};

export const routineRuns = async (m: MachineId, id: string, limit = 60, signal?: AbortSignal) => {
  const history = await runtimeJson<{ runs: IRun[] }>(
    m,
    `${base()}/${encodeURIComponent(id)}/runs?limit=${limit}` as `/${string}`,
    { signal },
  );
  if (!Array.isArray(history?.runs)) throw new Error(t('next.routines.historyFailed'));
  // Only the scoped endpoint can supply a missing ruleId. Never reassign a different rule's report.
  const runs = history.runs.filter((run) => !run?.ruleId || run.ruleId === id);
  if (!runs.every((run) => validRun(run, run?.createdAt))) throw new Error(t('next.routines.historyFailed'));
  return { runs: runs.map((run) => (run.ruleId ? run : { ...run, ruleId: id })) };
};

export interface IRoutinePatch {
  modelChain?: IModelChoice[];
  expectedUpdatedAt?: string;
  enabled?: boolean;
  model?: string;
  state?: string;
  routine?: IRoutineSpec;
}

export const patchRoutine = (m: MachineId, id: string, patch: IRoutinePatch) =>
  runtimeJson<{ routine: IRoutine }>(m, `${base()}/${encodeURIComponent(id)}` as `/${string}`, {
    method: 'PATCH',
    ...json(patch),
  });

export const runRoutine = (m: MachineId, id: string) =>
  runtimeJson<{ queued: boolean; runId?: string; reason?: string }>(
    m,
    `${base()}/${encodeURIComponent(id)}/run` as `/${string}`,
    {
      method: 'POST',
    },
  );

type TLoad<T> = { k: 'loading' } | { k: 'ready'; v: T } | { k: 'failed'; error: string };

// A cached snapshot may be used for reading, never to authorize a write.
export const useRoutines = (m: MachineId) => {
  const [state, setState] = useState<TLoad<IRoutinesList>>(() => {
    const v = keptRead<IRoutinesList>(`routines:${m}`);
    return v && Array.isArray(v.routines) ? { k: 'ready', v: normalizeList(v) } : { k: 'loading' };
  });
  const [connection, setConnection] = useState<'checking' | 'online' | 'offline'>('checking');
  const [tick, setTick] = useState(0);
  const reload = useCallback(() => setTick((n) => n + 1), []);
  useEffect(() => {
    let live = true;
    let pending = false;
    let timer: number;
    const disconnect = () => setConnection('offline');
    const read = async () => {
      if (pending) return;
      pending = true;
      window.clearTimeout(timer);
      try {
        const v = await listRoutines(m);
        if (!live) return;
        keepRead(`routines:${m}`, v);
        setState({ k: 'ready', v });
        setConnection(navigator.onLine === false ? 'offline' : 'online');
      } catch (e) {
        if (!live) return;
        disconnect();
        setState((s) => (s.k === 'ready' ? s : { k: 'failed', error: String((e as Error)?.message ?? e) }));
      } finally {
        pending = false;
        if (live) timer = window.setTimeout(read, 30000);
      }
    };
    void read();
    window.addEventListener('focus', read);
    window.addEventListener('online', read);
    window.addEventListener('offline', disconnect);
    return () => {
      live = false;
      window.clearTimeout(timer);
      window.removeEventListener('focus', read);
      window.removeEventListener('online', read);
      window.removeEventListener('offline', disconnect);
    };
  }, [m, tick]);
  return { state, reload, connection };
};

export const useRunHistory = (m: MachineId, id: string | null, tick: unknown) => {
  const [got, setGot] = useState<{ machine: MachineId; id: string; runs: IRun[]; failed: boolean } | null>(
    null,
  );
  useEffect(() => {
    if (!id) return;
    let live = true;
    routineRuns(m, id).then(
      (v) =>
        live &&
        setGot({
          machine: m,
          id,
          runs: v.runs,
          failed: false,
        }),
      () =>
        live &&
        setGot((g) => ({
          machine: m,
          id,
          runs: g?.id === id && g.machine === m ? g.runs : [],
          failed: true,
        })),
    );
    return () => {
      live = false;
    };
  }, [m, id, tick]);
  return got && got.id === id && got.machine === m ? got : null;
};
