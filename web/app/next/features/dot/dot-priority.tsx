import type { ICaseFocus, IDotMessage } from './api';

/** How far back the «now» block looks. */
const nowWindowMs = 48 * 60 * 60_000;

/** The messages that matter now: judged 4 or 5, of the last two days, the most important and then the latest first. */
export const topNow = (messages: IDotMessage[], now = Date.now(), limit = 5): IDotMessage[] =>
  messages
    .filter(
      (m) => m.role === 'dot' && !m.threadId && (m.importance ?? 0) >= 4 && now - m.createdAt < nowWindowMs,
    )
    .sort((a, b) => (b.importance ?? 0) - (a.importance ?? 0) || b.createdAt - a.createdAt)
    .slice(0, limit);

/** Noise without context: the worker judged it 1; it is folded into the digest, not a bubble of its own. */
export const isDigestNoise = (m: IDotMessage): boolean =>
  m.role === 'dot' && m.result?.kind !== 'daily_digest' && m.importance === 1;

const headline = (body: string): string => {
  const line = body.split('\n', 1)[0].replace(/[*_`]/g, '');
  const sentence = /^(.{1,140}?[.!?])(\s|$)/u.exec(line)?.[1] ?? line;
  return sentence.length > 140 ? `${sentence.slice(0, 139)}…` : sentence;
};

const show = (id: string) =>
  document.getElementById(`dot-message-${id}`)?.scrollIntoView?.({ block: 'center', behavior: 'smooth' });

/** «Сейчас важно» from the cases: what waits for the person, each line with why and until when. */
function CaseNow({
  focus,
  onDismiss,
}: {
  focus: ICaseFocus;
  onDismiss?: (caseId: string, action: 'answered' | 'irrelevant') => void;
}) {
  if (!focus.items.length) return null;
  return (
    <section className="hx-dot__now" aria-label="Сейчас важно">
      <h2 className="hx-dot__now-title">Сейчас важно</h2>
      <ol className="hx-dot__now-list">
        {focus.items.map((c) => (
          <li key={c.caseId} data-importance={c.importance} data-overdue={c.overdue || undefined}>
            <button
              type="button"
              className="hx-dot__now-item"
              onClick={() => c.cardMessageId && show(c.cardMessageId)}
            >
              <span className="hx-dot__now-head">{c.title}</span>
              <span className="hx-dot__now-why">
                {c.why}
                {c.dueLabel ? ` — ${c.dueLabel}` : ''}
              </span>
              {c.area === 'life' && <span className="hx-dot__now-area">личное</span>}
            </button>
            {onDismiss && (
              <span className="hx-dot__now-actions">
                <button
                  type="button"
                  className="hx-dot__now-dismiss"
                  onClick={() => onDismiss(c.caseId, 'answered')}
                >
                  Уже ответил
                </button>
                <button
                  type="button"
                  className="hx-dot__now-dismiss"
                  onClick={() => onDismiss(c.caseId, 'irrelevant')}
                >
                  Неактуально
                </button>
              </span>
            )}
          </li>
        ))}
      </ol>
    </section>
  );
}

/**
 * «Сейчас важно». With the focus of the cases (the live feed) it shows the cases that wait for the person; the old
 * focus from feed messages stays only for a replay and a hub without cases.
 */
export function DotNow({
  messages,
  now,
  focus,
  onDismiss,
}: {
  messages: IDotMessage[];
  now?: number;
  focus?: ICaseFocus | null;
  onDismiss?: (caseId: string, action: 'answered' | 'irrelevant') => void;
}) {
  if (focus) return <CaseNow focus={focus} onDismiss={onDismiss} />;
  const top = topNow(messages, now);
  if (!top.length) return null;
  return (
    <section className="hx-dot__now" aria-label="Сейчас важно">
      <h2 className="hx-dot__now-title">Сейчас важно</h2>
      <ol className="hx-dot__now-list">
        {top.map((m) => (
          <li key={m.id} data-importance={m.importance}>
            <button type="button" className="hx-dot__now-item" onClick={() => show(m.id)}>
              <span className="hx-dot__now-head">{headline(m.body)}</span>
              {m.importanceWhy && <span className="hx-dot__now-why">{m.importanceWhy}</span>}
              {m.area === 'life' && <span className="hx-dot__now-area">личное</span>}
            </button>
          </li>
        ))}
      </ol>
    </section>
  );
}

/** «Сводка»: the noise of the feed in one folded line. */
export function DotDigest({ messages }: { messages: IDotMessage[] }) {
  if (!messages.length) return null;
  return (
    <details className="hx-dot__digest">
      <summary>
        Сводка: {messages.length}{' '}
        {messages.length === 1 ? 'мелочь' : messages.length < 5 ? 'мелочи' : 'мелочей'} без действий
      </summary>
      <ul>
        {messages.map((m) => (
          <li key={m.id}>{headline(m.body)}</li>
        ))}
      </ul>
    </details>
  );
}
