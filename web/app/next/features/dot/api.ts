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
  doneText?: string;
  payload?: string;
}

export interface IDotMessage {
  id: string;
  userId: string;
  role: 'dot' | 'user';
  body: string;
  stepNote?: string;
  attachment?: IDotAttachment;
  actions?: IDotAction[];
  sourceKind: 'own' | 'external';
  watchItemId?: string;
  workerChatId?: string;
  workerMachineId?: string;
  telegramSentAt?: number;
  createdAt: number;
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

export interface IDotState {
  paused: boolean;
  activeSlots: number;
  maxSlots: number;
  messages: IDotMessage[];
  watchItems: IDotWatchItem[];
}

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
): Promise<{ message: IDotMessage; reply?: IDotMessage; runId: string }> =>
  request('/api/dot/messages', { method: 'POST', body: JSON.stringify({ body, replyTo }) });

export const runDotAction = (
  messageId: string,
  actionId: string,
  doneText?: string,
): Promise<{ message: IDotMessage }> =>
  request(`/api/dot/messages/${encodeURIComponent(messageId)}/action`, {
    method: 'POST',
    body: JSON.stringify({ actionId, doneText }),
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
