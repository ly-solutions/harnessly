// The text needed to compare a draft with its suggestion stays in this page.
// Only the source, identifiers and outcome metrics go to this installation.
import { sha256 } from '@noble/hashes/sha2.js';
import { bytesToHex } from '@noble/hashes/utils.js';
import { completeLine } from '@/next/bindings/prompt-reply';
import { platformApi } from '@/platform/config';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';

export type PromptSurface = 'chat_reply' | 'chat_return' | 'new_chat';
export type PromptSource =
  'harness_native' | 'small_model' | 'local' | 'metis_case' | 'metis_alert' | 'metis_trigger';
export type PromptOutcome =
  | 'accepted_exact'
  | 'accepted_edited'
  | 'accepted_abandoned'
  | 'dismissed_esc'
  | 'overridden'
  | 'ignored_navigated'
  | 'expired';

export interface ITargetSuggestionItem {
  id: string;
  text: string;
  surface: PromptSurface;
  source: 'metis_case' | 'metis_alert' | 'metis_trigger';
  sourceRef: string;
  conversationId?: string;
  confidence: number;
  safetyClass: 'read_only';
  updatedAt: number;
}

export interface IPromptEventPayload {
  id: string;
  machineId?: string;
  conversationId?: string;
  turnId?: string;
  projectId?: string;
  surface: PromptSurface;
  source: PromptSource;
  provider?: string;
  model?: string;
  sourceRef?: string;
  confidence?: number;
  safetyClass?: string;
  outcome?: PromptOutcome;
  dwellMs?: number;
  timeToActionMs?: number;
  editRatio?: number;
  generatedAt: number;
  shownAt?: number;
  resolvedAt?: number;
}

interface IActiveSuggestion {
  meta: IPromptEventPayload;
  text: string;
  visibleSince: number | null;
  dwellMs: number;
  takenAt: number | null;
}

const activeByScope = new Map<string, IActiveSuggestion>();
const MAX_ACTIVE = 64;

// Keys may reach a data attribute on the composer. Never put a private
// work directory, a profile or the actual hint in the DOM as its identity.
export const promptKey = (values: readonly unknown[]) =>
  bytesToHex(sha256(new TextEncoder().encode(JSON.stringify(values))));

const postPromptEvent = (payload: IPromptEventPayload): void => {
  if (typeof fetch !== 'function' || !payload.id) return;
  try {
    void fetch(`${platformApi()}/api/prompt-suggestions/events`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
      keepalive: true,
    }).catch(() => undefined);
  } catch {
    /* best-effort telemetry */
  }
};

const validTarget = (item: unknown, surface: PromptSurface): item is ITargetSuggestionItem => {
  if (!item || typeof item !== 'object') return false;
  const v = item as Partial<ITargetSuggestionItem>;
  return (
    v.surface === surface &&
    v.safetyClass === 'read_only' &&
    (v.source === 'metis_case' || v.source === 'metis_alert' || v.source === 'metis_trigger') &&
    typeof v.id === 'string' &&
    /^[a-zA-Z0-9_:.-]{1,128}$/.test(v.id) &&
    typeof v.sourceRef === 'string' &&
    /^(case|trigger):[a-zA-Z0-9_.:-]{1,128}$/.test(v.sourceRef) &&
    typeof v.confidence === 'number' &&
    v.confidence >= 0.65 &&
    v.confidence <= 1 &&
    typeof v.updatedAt === 'number' &&
    Number.isSafeInteger(v.updatedAt) &&
    v.updatedAt > 0 &&
    typeof v.text === 'string' &&
    validPromptLine(v.text) &&
    !/^[!/]/.test(v.text)
  );
};

export const validPromptLine = (text: string): boolean =>
  text.length <= 800 &&
  completeLine(text) &&
  !!text.trim() &&
  text.trim() === text &&
  [...text].length <= 400 &&
  !/[\p{Cc}\p{Zl}\p{Zp}\uFFFD]/u.test(text) &&
  !/\p{Cf}/u.test(text.replaceAll('\u200d', '')) &&
  !/(?:https?:\/\/|-----BEGIN |[a-z]+:\/\/|(?:bearer|password|token|secret|api[_-]?key)\s*[:= ]\s*\S{6,}|(?:gh[pousr]_|glpat-|sk-)[\w-]{15,})/i.test(
    text,
  );

export const fetchTargetSuggestions = async (params: {
  conversationId?: string | null;
  projectId?: string | null;
  limit?: number;
  signal?: AbortSignal;
}): Promise<ITargetSuggestionItem[]> => {
  if (typeof fetch !== 'function') return [];
  const q = new URLSearchParams();
  if (params.conversationId) q.set('conversationId', params.conversationId);
  else if (params.projectId) q.set('projectId', params.projectId);
  if (params.limit) q.set('limit', String(params.limit));
  try {
    const res = await fetch(`${platformApi()}/api/prompt-suggestions/target?${q}`, {
      method: 'GET',
      cache: 'no-store',
      credentials: 'same-origin',
      signal: params.signal,
    });
    if (!res.ok) return [];
    const data = (await res.json()) as { items?: unknown[] };
    const surface = params.conversationId ? 'chat_return' : 'new_chat';
    return Array.isArray(data.items)
      ? data.items.filter(
          (item): item is ITargetSuggestionItem =>
            validTarget(item, surface) && item.conversationId === (params.conversationId ?? undefined),
        )
      : [];
  } catch {
    return [];
  }
};

const hide = (entry: IActiveSuggestion, now: number) => {
  if (entry.visibleSince === null) return;
  entry.dwellMs += Math.max(0, now - entry.visibleSince);
  entry.visibleSince = null;
};

/** Called by the actually offered row, after composer, popup and voice guards. */
export const observePrompt = (scope: string, meta: IPromptEventPayload, text: string) => {
  // The hub upserts by id alone (128 bytes). Case ids repeat on other
  // machines, and a long conversation/turn pair may exceed the wire budget.
  // Never include the in-memory scope (it may contain a private path) or text.
  const id = promptKey([
    meta.machineId,
    meta.projectId,
    meta.conversationId,
    meta.turnId,
    meta.provider,
    meta.model,
    meta.id,
  ]);
  const version = readGeneration();
  const update = () => {
    if (version !== readGeneration()) return;
    const now = Date.now();
    const prev = activeByScope.get(scope);
    if (document.visibilityState !== 'visible') {
      if (prev?.meta.id === id) hide(prev, now);
      return;
    }
    if (prev?.meta.id === id) {
      if (prev.visibleSince === null && prev.takenAt === null) prev.visibleSince = now;
      return;
    }
    const shown = { ...meta, id, shownAt: now };
    activeByScope.set(scope, { meta: shown, text, visibleSince: now, dwellMs: 0, takenAt: null });
    if (activeByScope.size > MAX_ACTIVE) activeByScope.delete(activeByScope.keys().next().value!);
    postPromptEvent(shown);
  };
  update();
  document.addEventListener('visibilitychange', update);
  return () => {
    document.removeEventListener('visibilitychange', update);
    const entry = activeByScope.get(scope);
    if (entry?.meta.id === id) hide(entry, Date.now());
  };
};

export const markSuggestionTaken = (scope: string): void => {
  const entry = activeByScope.get(scope);
  if (!entry || entry.takenAt !== null) return;
  entry.takenAt = Date.now();
  hide(entry, entry.takenAt);
};

const resolve = (
  scope: string,
  entry: IActiveSuggestion,
  outcome: PromptOutcome,
  editRatio?: number,
  conversationId?: string,
) => {
  const now = Date.now();
  hide(entry, now);
  activeByScope.delete(scope);
  postPromptEvent({
    ...entry.meta,
    conversationId: conversationId ?? entry.meta.conversationId,
    outcome,
    dwellMs: entry.dwellMs,
    timeToActionMs: Math.max(0, (entry.takenAt ?? now) - (entry.meta.shownAt ?? now)),
    editRatio,
    resolvedAt: now,
  });
};

export const markSuggestionDismissed = (scope: string): void => {
  const entry = activeByScope.get(scope);
  if (entry) resolve(scope, entry, 'dismissed_esc');
};

const norm = (s: string) => s.trim().replace(/\s+/g, ' ').toLowerCase();

export const reportPromptSubmitted = (
  scope: string,
  actualText: string,
  conversationId?: string,
): string | undefined => {
  const entry = activeByScope.get(scope);
  if (!entry) return;
  const a = norm(entry.text);
  const b = norm(actualText);
  let prefix = 0;
  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) prefix++;
  const ratio = Math.round((1 - prefix / Math.max(1, a.length, b.length)) * 100) / 100;
  const outcome =
    a === b
      ? 'accepted_exact'
      : entry.takenAt === null
        ? 'overridden'
        : b
          ? 'accepted_edited'
          : 'accepted_abandoned';
  resolve(scope, entry, outcome, ratio, conversationId);
  return entry.meta.sourceRef;
};

export const forgetPromptTelemetry = (): void => {
  activeByScope.clear();
};

onReadsForgotten(forgetPromptTelemetry);
