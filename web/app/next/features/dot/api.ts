import type { TWidgetNode } from '@/next/features/widgetkit/widget-tree';
import { appConfig, platformApi } from '@/platform/config';
import type { MachineId } from '@/next/protocol/v2';
import {
  listRoutines,
  routineRuns,
  type IRoutine,
  type IRoutineSpec,
  type IRun,
} from '@/next/features/routines/api';

export interface IDotAttachmentRow {
  label: string;
  value: string;
}

export interface IDotAttachment {
  kind: string;
  tone?: string;
  icon?: string;
  title: string;
  subtitle?: string;
  preview?: string;
  lines?: string[];
  detailCode?: string;
  detailRows?: IDotAttachmentRow[];
  meta?: Record<string, string>;
}

export interface IDotAction {
  id: string;
  label: string;
  primary?: boolean;
  kind?: string;
  done?: boolean;
  sending?: boolean;
  doneText?: string;
  payload?: string;
  /** The runner a start_task started: the feed draws its live work in place of «В работе». */
  chat?: { machine: string; conv: string; startedAt: number; key?: string };
}

export interface IDotDocumentPoint {
  title: string;
  meaning: string;
}

export interface IDotWatchResultRow {
  id: string;
  name: string;
  what: string;
}

export interface IDotWatchSelection {
  id: string;
  label: string;
  custom?: boolean;
  enabled: boolean;
  removed?: boolean;
  runId?: string;
  sourceId?: string;
  error?: string;
  /** Metis' state of a custom item: the message that carried it and where the answer is. */
  request?: string;
  note?: string;
}

export interface IDotWatchChoice {
  question: number;
  label: string;
  enabled: boolean;
  custom?: boolean;
  remove?: boolean;
}

export interface IDotMetric {
  series: { at: number; value: number }[];
  unit?: string;
  normal?: { min: number; max: number; label?: string };
  threshold?: { value: number; label?: string };
  deployment?: { at: number; label?: string };
  delta?: string;
  impact?: string;
}

export interface IDotProcess {
  stages?: { label: string; progress: number; weight: number }[];
  now?: string;
  etaAt?: number;
  startedAt?: number;
  preview?: { kind: 'frame' | 'log' | 'none'; url?: string; label?: string; lines?: string[] };
  meta?: { kind: 'machine' | 'cost' | 'time' | 'commits'; text: string }[];
}

export interface IDigestPointDraft {
  recipient: string;
  text: string;
  chatId?: string;
  actionId?: string;
}

export interface IDotResult {
  kind:
    | 'ticket'
    | 'deal'
    | 'issue'
    | 'mr'
    | 'metric'
    | 'alert'
    | 'doc'
    | 'message'
    | 'choice'
    | 'widget'
    | 'digest'
    | 'daily_digest'
    | 'watch'
    | 'process'
    | 'meeting'
    | 'agenda'
    | 'files'
    | 'media'
    | 'text'
    | 'file'
    | 'image'
    | 'tree';
  /** The widget of primitives: drawn by WidgetTree instead of the kind's own card. */
  tree?: TWidgetNode;
  sections?: {
    title: string;
    points: {
      label: string;
      text: string;
      area: 'life' | 'work';
      source: string;
      url: string;
      at: string;
      action: string;
      draft?: IDigestPointDraft;
      tree?: TWidgetNode;
    }[];
  }[];
  tone?: 'neutral' | 'ok' | 'warn' | 'danger' | 'info';
  relativeAt?: number;
  meeting?: IDotMeeting;
  agenda?: IDotAgendaEntry[];
  files?: IDotFile[];
  media?: IDotMedia[];
  process?: IDotProcess;
  added?: IDotWatchResultRow[];
  offer?: IDotWatchResultRow[];
  ask?: {
    name: string;
    question: string;
    options: string[];
    selections?: IDotWatchSelection[];
    /** `request`: the card's block for the person's own wish, answered by Metis. */
    kind?: string;
  }[];
  title?: string;
  subtitle?: string;
  text?: string;
  url?: string;
  from?: string;
  to?: string;
  departure?: string;
  arrival?: string;
  duration?: string;
  value?: string;
  status?: string;
  stages?: string[];
  stage?: number;
  points?: number[] | IDotDocumentPoint[];
  metric?: IDotMetric;
  period?: string;
  storyCount?: number;
  readingMinutes?: number;
  recipient?: string;
  choices?: string[];
  widgetId?: string;
  topics?: { title: string; lines: string[] }[];
}

export interface IDotCardTag {
  id: string;
  messageId: string;
  tag: string;
  layer: 'tag' | 'signal' | 'command';
  note?: string;
  createdAt: number;
}

export interface IDotPreparedAction {
  id?: string;
  kind: string;
  channel?: string;
  recipient?: string;
  recipientVerified?: boolean;
  subject?: string;
  draftBody?: string;
  summary?: string;
  idempotencyKey?: string;
  riskLevel?: string;
  requiresConfirm?: boolean;
  endpoint?: string;
  payload?: Record<string, unknown>;
}

export interface IDotMessage {
  caseVersion?: number;
  threadId?: string;
  result?: IDotResult;
  id: string;
  userId: string;
  role: 'dot' | 'user';
  body: string;
  stepNote?: string;
  replyTo?: string;
  pinned?: boolean;
  attachment?: IDotAttachment;
  actions?: IDotAction[];
  sourceKind: 'own' | 'external';
  watchItemId?: string;
  workerChatId?: string;
  workerMachineId?: string;
  telegramSentAt?: number;
  createdAt: number;
  /** work or life: the part of the person's life the message is about */
  area?: 'work' | 'life';
  /** 1 (noise, goes to the digest) to 5 (a person waits, money, prod, today's deadline); absent — not judged */
  importance?: number;
  /** one line of why it matters now */
  importanceWhy?: string;
  /** the person's mark on the card: a dislike's reason or «important» */
  feedback?: TDotFeedback;
  cardHidden?: boolean;
  cardAction?: string;
  preparedAction?: IDotPreparedAction;
  tags?: IDotCardTag[];
}

export type TDotFeedback =
  'important' | 'not_mine' | 'not_interesting' | 'duplicate' | 'known' | 'misread' | 'late' | 'missed';

export interface IDotItemLink {
  id: string;
  itemId: string;
  refKind: string;
  refId: string;
  title?: string;
  summary3Lines?: string;
  updatedAt: number;
}

export interface IDotWatchItem {
  paused?: boolean;
  id: string;
  kind: 'reminder' | 'case' | 'routine';
  parentId?: string;
  title: string;
  notes?: string;
  externalRef?: string;
  sourceKind: 'own' | 'external';
  status: string;
  wakeAt?: number;
  expiresAt?: number;
  expectation?: boolean;
  updatedAt: number;
  links?: IDotItemLink[];
}

export interface IDotSource {
  id: string;
  name: string;
  label: string;
  enabled: boolean;
  broken: boolean;
}

export type IDotReadCursor = Pick<IDotMessage, 'id' | 'createdAt'>;

export interface IDotState {
  readThrough?: IDotReadCursor;
  windowStart?: string;
  unreadAfterWindow?: number;
  threads?: IDotThreadSummary[];
  pinnedMessages?: IDotMessage[];
  activity?: string;
  sources?: IDotSource[];
  /** how many connections Metis hears from, polls and live ones alike; absent on an older hub */
  watched?: number;
  paused: boolean;
  activeSlots: number;
  maxSlots: number;
  messages: IDotMessage[];
  watchItems: IDotWatchItem[];
  rules?: IDotRule[];
  rulePresets?: IDotRulePreset[];
  workStepFloor?: number;
}

export interface IDotRule {
  id: string;
  title: string;
  instruction: string;
  scope: 'all' | 'triage' | 'investigate' | 'drafts';
  enabled: boolean;
  presetKey?: string;
  createdAt: number;
  updatedAt: number;
}

export interface IDotRulePreset {
  key: string;
  title: string;
  description: string;
  instruction: string;
  scope: 'all' | 'triage' | 'investigate' | 'drafts';
}

export interface IDotThreadSummary {
  id: string;
  count: number;
  last: string;
  lastByMetis?: boolean;
  user: boolean;
  dot: boolean;
}

export interface IDotThreadConversation {
  machineId: string;
  conversationId: string;
}

export const openDotThreadConversation = (id: string, topic?: number): Promise<IDotThreadConversation> =>
  request(
    `/api/dot/messages/${encodeURIComponent(id)}/thread/conversation${topic === undefined ? '' : `?topic=${topic}`}`,
    { method: 'POST' },
  );

export const publishDotThreadSummary = (id: string, topic?: number): Promise<void> =>
  request(
    `/api/dot/messages/${encodeURIComponent(id)}/thread/summary${topic === undefined ? '' : `?topic=${topic}`}`,
    { method: 'POST' },
  );

const baseUrl = (): string => (appConfig().hubUrl ?? '').replace(/\/$/, '');

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${baseUrl()}${path}`, {
    credentials: 'include',
    headers: { 'content-type': 'application/json', ...(init?.headers ?? {}) },
    ...init,
  });
  if (!res.ok) {
    throw new Error(`dot ${res.status}`);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export const fetchDotState = (window?: { from: string } | { tail: true }): Promise<IDotState> => {
  const query = !window ? '' : 'tail' in window ? '?tail=1' : `?from=${encodeURIComponent(window.from)}`;
  return request<IDotState>(`/api/dot/state${query}`, { method: 'GET' });
};

/** A line of «Сейчас важно»: a case that waits for the person, built on the hub from cases. */
export interface ICaseFocusItem {
  caseId: string;
  title: string;
  why: string;
  importance?: number;
  due?: number;
  dueLabel?: string;
  overdue?: boolean;
  cardMessageId?: string;
  area?: string;
  updatedAt: number;
}

export interface ICaseFocus {
  items: ICaseFocusItem[];
  /** how many more cases wait and are not listed */
  more?: number;
  /** Feed messages whose case is settled: message id → resolved | cancelled | stale. */
  settled?: Record<string, string>;
}

export const fetchCaseFocus = (): Promise<ICaseFocus> =>
  request<ICaseFocus>('/api/dot/cases/focus', { method: 'GET' });

export interface IRailArtifact {
  title: string;
  meta?: string;
  url?: string;
  messageId?: string;
}

export interface IRailPerson {
  name: string;
  role?: string;
  nick?: string;
  avatarUrl?: string;
}

export interface IRailLink {
  label: string;
  provider?: string;
  url: string;
}

export interface IRailAlert {
  caseId: string;
  title: string;
  sub: string;
  startedAt: number;
  text?: string;
  cardMessageId?: string;
  artifacts?: IRailArtifact[];
}

export interface IRailDayItem {
  id: string;
  caseId?: string;
  messageId?: string;
  kind: 'ev' | 'task' | 'now' | 'par';
  time?: string;
  startAt?: number;
  endAt?: number;
  title: string;
  duration?: string;
  past?: boolean;
  done?: boolean;
  sub: string;
  text?: string;
  link?: IRailLink;
  people?: IRailPerson[];
  artifacts?: IRailArtifact[];
}

export interface IDotRail {
  date?: string;
  tz?: string;
  isToday?: boolean;
  calendarPartial?: boolean;
  alerts: IRailAlert[];
  today: IRailDayItem[];
  focus: ICaseFocus;
}

export const fetchDotRail = (date?: string | null, tz?: string): Promise<IDotRail> => {
  const qs = new URLSearchParams();
  if (date) qs.set('date', date);
  if (tz) qs.set('tz', tz);
  const suffix = qs.toString();
  return request<IDotRail>(`/api/dot/rail${suffix ? `?${suffix}` : ''}`, { method: 'GET' });
};

/** The person's gesture on a focus/alert line: «уже ответил», «неактуально», or «не важно». */
export const dismissCaseFocus = (
  caseId: string,
  action: 'answered' | 'irrelevant' | 'not_alert',
): Promise<ICaseFocus> =>
  request<ICaseFocus>(`/api/dot/cases/${encodeURIComponent(caseId)}/attention`, {
    method: 'POST',
    body: JSON.stringify({ action }),
  });

/** Snooze an alert in the Focus rail until the given Unix millisecond timestamp. */
export const snoozeCaseAlert = (caseId: string, until: number): Promise<ICaseFocus> =>
  request<ICaseFocus>(`/api/dot/cases/${encodeURIComponent(caseId)}/attention`, {
    method: 'POST',
    body: JSON.stringify({ action: 'snooze', until }),
  });

export type IDotRoutineRun = Omit<IRun, 'fingerprint'>;
export type IDotRoutine = Pick<IRoutine, 'id' | 'name' | 'enabled' | 'pausedReason'> &
  Partial<Pick<IRoutine, 'next' | 'last' | 'trigger'>> & {
    routine?: Pick<IRoutineSpec, 'words' | 'workflow'>;
  };

export interface IDotRoutines {
  routines: IDotRoutine[];
  runs: IDotRoutineRun[];
  runsFailed: boolean;
}

const RAIL_RUNS_PER_ROUTINE = 8;

interface IRailReadOptions {
  signal?: AbortSignal;
  onList?: (value: IDotRoutines) => void;
  /** Only the previous answer from the same person and machine. */
  previous?: IDotRoutines | null;
}

function listedRuns(r: IRoutine): IDotRoutineRun[] {
  return r.last.slice(0, RAIL_RUNS_PER_ROUTINE).map(({ at, ...run }) => ({
    ...run,
    ruleId: r.id,
    createdAt: at,
  }));
}

// The two reads may straddle a new run, or the detailed response may have gaps in the middle.
// Prefer fresh reports. Carry a cached report across a gap only for the exact same confirmed state.
function mergeHistory(r: IRoutine, details: IRun[], previous?: IDotRoutines | null) {
  const byId = new Map<string, IDotRoutineRun>(details.map((run) => [run.id, run]));
  const missing = new Set<string>();
  for (const dot of listedRuns(r)) {
    if (byId.has(dot.id)) continue;
    missing.add(dot.id);
    const saved = previous?.runs.find(
      (run) =>
        run.ruleId === r.id &&
        run.id === dot.id &&
        run.createdAt === dot.createdAt &&
        run.status === dot.status &&
        run.outcome === dot.outcome &&
        run.errorCode === dot.errorCode,
    );
    byId.set(dot.id, saved ?? dot);
  }
  const runs = [...byId.values()]
    .sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))
    .slice(0, RAIL_RUNS_PER_ROUTINE);
  return { runs, failed: !details.length || runs.some((run) => missing.has(run.id)) };
}

/**
 * The routines of the Focus rail and their latest runs: the same source as the «Регулярные задачи» page —
 * the machine's runtime asks the hub (`<platform>/routines`). The list carries each routine's last runs; their texts
 * are read only for routines that have run. A failed list is an error, never «no routines».
 */
export const fetchDotRoutines = async (
  m: MachineId,
  { signal, onList, previous }: IRailReadOptions = {},
): Promise<IDotRoutines> => {
  signal?.throwIfAborted();
  const { routines } = await listRoutines(m, signal);
  signal?.throwIfAborted();
  const ran = routines.filter((r) => r.last.length || r.stats?.runs);
  if (!previous && ran.length) onList?.({ routines, runs: ran.flatMap(listedRuns), runsFailed: false });
  const histories = await Promise.all(
    ran.map(async (r) => {
      const history = await routineRuns(m, r.id, RAIL_RUNS_PER_ROUTINE, signal).catch(() => null);
      signal?.throwIfAborted();
      return mergeHistory(r, history?.runs ?? [], previous);
    }),
  );
  return {
    routines,
    runs: histories.flatMap((h) => h.runs),
    runsFailed: histories.some((h) => h.failed),
  };
};

export const markDotRead = (messageId: string, createdAt: number): Promise<void> =>
  request('/api/dot/read', {
    method: 'POST',
    body: JSON.stringify({ messageId, createdAt }),
    keepalive: true,
  });

export const sendDotMessage = (
  body: string,
  replyTo?: string,
  scope?: number | 'whole',
): Promise<{ message: IDotMessage; reply?: IDotMessage; runId: string }> =>
  request('/api/dot/messages', {
    method: 'POST',
    body: JSON.stringify({
      body,
      replyTo,
      replyTopic: typeof scope === 'number' ? scope : undefined,
      replyWhole: scope === 'whole' || undefined,
    }),
  });

export const runDotAction = (
  messageId: string,
  actionId: string,
  doneText?: string,
  draftText?: string,
): Promise<{ message: IDotMessage }> =>
  request(`/api/dot/messages/${encodeURIComponent(messageId)}/action`, {
    method: 'POST',
    body: JSON.stringify({ actionId, doneText, draftText }),
  });

export const updateDotWatchChoice = (
  id: string,
  choice: IDotWatchChoice,
): Promise<{ message: IDotMessage }> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}/watch-choice`, {
    method: 'POST',
    body: JSON.stringify(choice),
  });

export const setDotPaused = (paused: boolean): Promise<{ paused: boolean }> =>
  request('/api/dot/pause', { method: 'POST', body: JSON.stringify({ paused }) });

export const createDotWatchItem = (item: {
  kind: 'reminder' | 'case' | 'routine';
  title: string;
  notes?: string;
  wakeAt?: number;
  externalRef?: string;
}): Promise<IDotWatchItem> => request('/api/dot/watch', { method: 'POST', body: JSON.stringify(item) });

export const deleteDotWatchItem = (id: string): Promise<void> =>
  request(`/api/dot/watch/${encodeURIComponent(id)}`, { method: 'DELETE' });

export const pinDotMessage = (id: string, pinned: boolean): Promise<{ message: IDotMessage }> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify({ pinned }),
  });

/** Puts the person's mark on a card; null withdraws it (the history stays on the hub). */
export const markDotMessage = (id: string, reason: TDotFeedback | null): Promise<{ message: IDotMessage }> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}/feedback`, {
    method: reason ? 'POST' : 'DELETE',
    ...(reason ? { body: JSON.stringify({ reason }) } : {}),
  });

export const addDotCardTag = (
  id: string,
  tag: string,
  note?: string,
  idempotencyKey?: string,
): Promise<{ tag: IDotCardTag; tags: IDotCardTag[] }> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}/tags`, {
    method: 'POST',
    body: JSON.stringify({ tag, note, idempotencyKey }),
  });

export const removeDotCardTag = (id: string, tag: string): Promise<{ tags: IDotCardTag[] }> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}/tags/${encodeURIComponent(tag)}`, {
    method: 'DELETE',
  });

export const confirmDotPreparedAction = (
  id: string,
  idempotencyKey?: string,
  verifiedOverride?: boolean,
): Promise<{
  messageId: string;
  confirmed: boolean;
  executed?: boolean;
  status?: string;
  alreadyConfirmed?: boolean;
  preparedAction?: IDotPreparedAction;
}> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}/prepared-action/confirm`, {
    method: 'POST',
    body: JSON.stringify({ idempotencyKey, verifiedOverride }),
  });

export const openDotMessage = (id: string): Promise<{ conversationId: string }> =>
  request(`/api/dot/messages/${encodeURIComponent(id)}/open`, { method: 'POST' });

export const updateDotSource = (id: string, action: string): Promise<{ sources: IDotSource[] }> =>
  request(`/api/dot/sources/${encodeURIComponent(id)}`, { method: 'POST', body: JSON.stringify({ action }) });

export const pauseDotWatch = (id: string, paused: boolean): Promise<IDotWatchItem> =>
  request(`/api/dot/watch/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify({ paused }) });

export interface IDotMeeting {
  subject?: string;
  artifacts?: { kind: 'doc' | 'board' | 'draft'; title: string; details?: string; url: string }[];
  startsAt: number;
  endsAt?: number;
  location?: string;
  locationUrl?: string;
  joinUrl?: string;
  status?: string;
  participants?: { name: string; avatarUrl?: string; confirmed?: boolean }[];
  prep?: string[];
}

export interface IDotAgendaEntry {
  startsAt: number;
  endsAt?: number;
  title: string;
  subtitle?: string;
  tone?: 'meeting' | 'focus' | 'deadline';
}

export interface IDotFile {
  name: string;
  url: string;
  type?: string;
  size?: string;
  details?: string;
}

export interface IDotMedia {
  kind: 'image' | 'video';
  url: string;
  previewUrl?: string;
  title?: string;
}

export interface IDotReplayInfo {
  budgetUsd?: number;
  id: string;
  from: number;
  to: number;
  createdAt: number;
  version: string;
  dataset?: string;
  status: string;
  url: string;
}

export interface IDotReplayEvent {
  importance?: number;
  importanceWhy?: string;
  costUsd?: number;
  tools?: string[];
  simulated?: string[];
  reads?: 'current' | 'synthetic';
  threadOf?: string;
  question?: string;
  event: {
    id: string;
    at: string;
    type: string;
    source: string;
    ext?: string;
    facts?: Record<string, string>;
  };
  filter: string;
  status: string;
  context?: string;
  note?: string;
  stepNote?: string;
  durationMs?: number;
  message?: IDotMessage;
  expected?: {
    show: boolean;
    filter: string;
    widget?: string;
    text?: string;
    case?: string;
    parent?: string;
  };
}

export interface IDotReplay extends IDotReplayInfo {
  events: IDotReplayEvent[];
  cases?: IDotWatchItem[];
}

export const listDotReplays = (): Promise<IDotReplayInfo[]> => request('/api/dot/replays');

export const fetchDotReplay = (id: string): Promise<IDotReplay> =>
  request(`/api/dot/replays/${encodeURIComponent(id)}`);

export const startDotReplay = (body: { from: string; to: string; set?: string }): Promise<IDotReplayInfo> =>
  request('/api/dot/replays', { method: 'POST', body: JSON.stringify(body) });

export const compareDotReplay = (
  id: string,
  against: string,
): Promise<{
  added: string[];
  removed: string[];
  changed: { event: string; before: string; after: string }[];
}> => request(`/api/dot/replays/${encodeURIComponent(id)}/compare?against=${encodeURIComponent(against)}`);

export const sendReplayReply = (id: string, eventId: string, body: string): Promise<IDotReplay> =>
  request(`/api/dot/replays/${encodeURIComponent(id)}/reply`, {
    method: 'POST',
    body: JSON.stringify({ eventId, body }),
  });

export const simulateReplayAction = (
  id: string,
  eventId: string,
  label: string,
): Promise<{ simulated: string[] }> =>
  request(`/api/dot/replays/${encodeURIComponent(id)}/action`, {
    method: 'POST',
    body: JSON.stringify({ eventId, label }),
  });

export interface IDigestSettings {
  kind: 'morning' | 'evening';
  time: string;
  enabled: boolean;
}

const digestSettingsPath = () => `${platformApi()}/automations/daily-digests`;

export const fetchDigestSettings = () => request<IDigestSettings[]>(digestSettingsPath());

export const saveDigestSettings = (settings: IDigestSettings) =>
  request<IDigestSettings[]>(digestSettingsPath(), { method: 'PATCH', body: JSON.stringify(settings) });

export const fetchDotRules = (): Promise<{
  rules: IDotRule[];
  presets: IDotRulePreset[];
  workStepFloor: number;
}> => request('/api/dot/rules', { method: 'GET' });

export const createDotRule = (input: {
  presetKey?: string;
  title?: string;
  instruction?: string;
  scope?: IDotRule['scope'];
  enabled?: boolean;
}): Promise<{ rule: IDotRule }> => request('/api/dot/rules', { method: 'POST', body: JSON.stringify(input) });

export const updateDotRule = (
  id: string,
  patch: Partial<Pick<IDotRule, 'title' | 'instruction' | 'scope' | 'enabled'>>,
): Promise<{ rule: IDotRule }> =>
  request(`/api/dot/rules/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(patch) });

export const deleteDotRule = (id: string): Promise<{ ok: boolean }> =>
  request(`/api/dot/rules/${encodeURIComponent(id)}`, { method: 'DELETE' });

export const saveDotRuleSettings = (workStepFloor: number): Promise<{ workStepFloor: number }> =>
  request('/api/dot/rules/settings', { method: 'PATCH', body: JSON.stringify({ workStepFloor }) });
