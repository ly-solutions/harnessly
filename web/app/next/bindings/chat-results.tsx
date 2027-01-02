import { useLayoutEffect } from 'react';
import { pageClock } from '@/next/core/clock';
import { hubJson } from '@/next/core/net/runtime-json';
import { createKeyedStore, useKey } from '@/next/core/store';
import { dateText, runKind, tr } from '@/next/features/routines/presentation';
import type { IRunDot } from '@/next/features/routines/api';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { conversationsStore } from '@/next/stores/conversations';
import { draftText, setDraftText } from '@/next/stores/drafts';
import './chat-results.css';

interface Result extends IRunDot {
  source: string;
  title: string;
  summary?: string;
  seq?: number;
}
const results = createKeyedStore<ConvId, { machine: MachineId; items: Result[]; failed?: boolean }>();
const text = (name: string) => t('next.automation.' + name);
const reason = (r: Result) => {
  switch (r.status) {
    case 'fire_only':
      return text('fireOnly');
    case 'quota_wait':
      return text('limit');
    case 'retry_wait':
      return text('retry');
    case 'wait_route':
      return text('route');
  }
  switch (r.errorCode) {
    case 'report_effect_unconfirmed':
    case 'effect_unconfirmed':
      return text('uncertain');
    case 'start_failed':
      return text('startFailed');
    case 'no_ready_machine':
      return text('route');
    case 'watcher_inactive':
      return text('inactive');
    case 'policy_denied':
      return text('policy');
    case 'source_unavailable':
      return text('source');
    case 'report_rejected':
      return text('invalid');
  }
  return tr(runKind(r));
};

// The owner reads the ledger only while viewing the actual origin. Neither
// an event nor a background pane intent sends input to the terminal.
export function useChatResults(
  machine: MachineId | null,
  chat: ConvId | null,
  legacy: string | null,
  enabled: boolean,
  allowed: (machine: MachineId, chat: ConvId) => boolean,
) {
  useLayoutEffect(() => {
    if (!enabled || !machine || machine === 'local' || !chat) return;
    const clock = pageClock();
    let timer: unknown;
    let current: AbortController | undefined;
    const visible = () =>
      !document.hidden && allowed(machine, chat) && conversationsStore.get(chat)?.automationResults;
    const cancel = () => {
      current?.abort();
      clock.clearTimeout(timer);
    };
    const refresh = async () => {
      cancel();
      if (!visible()) return;
      const controller = new AbortController();
      current = controller;
      const ids = [chat as string];
      if (legacy?.startsWith('tab-') && legacy !== chat && !conversationsStore.has(legacy as ConvId))
        ids.push(legacy);
      try {
        const pages = await Promise.all(
          ids.map((id) =>
            hubJson<{ items: Result[] }>(
              `/automations/chat-results?${new URLSearchParams({ machine, chat: id })}`,
              { cache: 'no-store', signal: controller.signal },
            ),
          ),
        );
        if (controller.signal.aborted || !visible()) return;
        const unique = new Map(pages.flatMap((p) => p.items).map((r) => [r.id, r]));
        results.set(chat, { machine, items: [...unique.values()].sort((a, b) => b.at.localeCompare(a.at)) });
      } catch {
        if (!controller.signal.aborted && visible()) results.set(chat, { machine, items: [], failed: true });
      } finally {
        if (!controller.signal.aborted && visible()) timer = clock.setTimeout(() => void refresh(), 30000);
      }
    };
    const resume = () => void refresh();
    document.addEventListener('visibilitychange', resume);
    window.addEventListener('online', resume);
    resume();
    return () => {
      cancel();
      results.delete(chat);
      document.removeEventListener('visibilitychange', resume);
      window.removeEventListener('online', resume);
    };
  }, [machine, chat, legacy, enabled, allowed]);
}

export function ChatResults({
  machine,
  chat,
  allowed,
}: {
  machine: MachineId;
  chat: ConvId;
  allowed: (m: MachineId, c: ConvId) => boolean;
}) {
  const data = useKey(results, chat);
  if (
    !data ||
    data.machine !== machine ||
    !allowed(machine, chat) ||
    !conversationsStore.get(chat)?.automationResults
  )
    return null;
  const card = (r: Result) => {
    const label = reason(r);
    const ref = [r.source, r.id].every((x) => /^[a-zA-Z0-9_-]{1,128}$/.test(x))
      ? `${r.source} / ${r.id}`
      : '';
    const event = Number.isSafeInteger(r.seq) ? ` · #${r.seq}` : '';
    const prepare = () => {
      if (
        !ref ||
        !allowed(machine, chat) ||
        !conversationsStore.get(chat)?.automationResults ||
        !results.get(chat)?.items.includes(r)
      )
        return;
      const before = draftText(chat);
      if (!before.includes(ref))
        setDraftText(chat, [before, `${text('prompt')} ${ref}${event}. ${label}`].filter(Boolean).join('\n'));
    };
    return (
      <article key={r.id}>
        <small>
          {r.seq ? 'Watcher' : 'Workflow'}
          {event} · {dateText(r.at)}
        </small>
        <strong>{r.title}</strong>
        <span>
          {label}
          {r.errorCode && /^[a-z0-9_]{1,48}$/.test(r.errorCode) ? ` · ${r.errorCode}` : ''}
        </span>
        {r.summary && <p dir="auto">{r.summary}</p>}
        {ref && (
          <button type="button" className="hx-btn" onClick={prepare}>
            {text('discuss')}
          </button>
        )}
      </article>
    );
  };
  return (
    <section className="hx-chat-results" aria-label={text('results')}>
      <strong>{text('results')}</strong>
      {data.failed ? (
        <p role="status">{text('offline')}</p>
      ) : data.items.length === 0 ? (
        <p>{text('empty')}</p>
      ) : (
        <>
          {card(data.items[0])}
          {data.items.length > 1 && (
            <details>
              <summary>
                {text('history')} · {data.items.length - 1}
              </summary>
              {data.items.slice(1).map(card)}
            </details>
          )}
        </>
      )}
    </section>
  );
}
