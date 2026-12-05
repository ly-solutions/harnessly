import type { TWidgetNode } from '@/next/features/widgetkit/widget-tree';
import { appConfig } from '@/platform/config';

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

export interface IDotMessage {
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
}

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

export interface IDotState {
  threads?: IDotThreadSummary[];
  pinnedMessages?: IDotMessage[];
  activity?: string;
  sources?: IDotSource[];
  paused: boolean;
  activeSlots: number;
  maxSlots: number;
  messages: IDotMessage[];
  watchItems: IDotWatchItem[];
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

export const fetchDotState = (): Promise<IDotState> =>
  request<IDotState>('/api/dot/state', { method: 'GET' });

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
