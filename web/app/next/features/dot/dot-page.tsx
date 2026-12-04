import { useEffect, useState } from 'react';
import { CardReply } from '@/next/bindings/reply-field';
import { ReplyMachine } from '@/next/features/composer/reply-field';
import { chatTarget, openConversation } from '@/next/features/app-views/agents';
import type { MachineId } from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';
import {
  createDotWatchItem,
  deleteDotWatchItem,
  fetchDotState,
  runDotAction,
  sendDotMessage,
  setDotPaused,
  type IDotAttachment,
  type IDotMessage,
  type IDotState,
} from '@/next/features/dot/api';
import '@/next/features/dot/dot.css';

export interface IDotPageProps {
  onOpenDrawer?: () => void;
  /** The machine whose voice the composer dictates with; without one the field is text only. */
  machine?: MachineId | null;
}

type TPaneTab = 'detail' | 'watch' | 'tg';

const formatTime = (ms: number): string => {
  try {
    return new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit' }).format(new Date(ms));
  } catch {
    return '';
  }
};

const formatWake = (ms?: number): string => {
  if (!ms) return '';
  try {
    return new Intl.DateTimeFormat('ru-RU', {
      weekday: 'short',
      hour: '2-digit',
      minute: '2-digit',
    }).format(new Date(ms));
  } catch {
    return '';
  }
};

const DotPage = ({ onOpenDrawer, machine = null }: IDotPageProps) => {
  const [state, setState] = useState<IDotState | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [draft, setDraft] = useState('');
  const [replyTo, setReplyTo] = useState<IDotMessage | null>(null);
  const [sending, setSending] = useState(false);
  const [paneTab, setPaneTab] = useState<TPaneTab | null>(null);
  const [selectedAtt, setSelectedAtt] = useState<IDotAttachment | null>(null);
  const [newWatchTitle, setNewWatchTitle] = useState('');
  const [awaitingReplyUntil, setAwaitingReplyUntil] = useState(0);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    void fetchDotState()
      .then((next) => {
        if (!cancelled) {
          setState(next);
          setError(null);
        }
      })
      .catch(() => {
        if (!cancelled) setError('Не удалось загрузить Дот');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const fastPoll = (state?.activeSlots ?? 0) > 0 || awaitingReplyUntil > 0;
  useEffect(() => {
    let cancelled = false;
    const ms = fastPoll ? 4_000 : 20_000;
    const id = window.setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return;
      void fetchDotState()
        .then((next) => {
          if (cancelled) return;
          setState(next);
          setError(null);
          if (awaitingReplyUntil > 0 && Date.now() >= awaitingReplyUntil) {
            setAwaitingReplyUntil(0);
          } else if (
            awaitingReplyUntil > 0 &&
            next.messages.at(-1)?.role === 'dot' &&
            next.activeSlots === 0
          ) {
            setAwaitingReplyUntil(0);
          }
        })
        .catch(() => {});
    }, ms);
    return () => {
      cancelled = true;
      window.clearInterval(id);
    };
  }, [fastPoll, awaitingReplyUntil]);

  const handleSend = async () => {
    const text = draft.trim();
    if (!text || sending) return;
    setSending(true);
    try {
      const { message, reply, runId } = await (replyTo
        ? sendDotMessage(text, replyTo.id)
        : sendDotMessage(text));
      setDraft('');
      setReplyTo(null);
      setAwaitingReplyUntil(runId ? Date.now() + 90_000 : 0);
      setState((prev) => {
        if (!prev) return prev;
        const earlier = prev.messages.filter((entry) => entry.id !== message.id && entry.id !== reply?.id);
        return { ...prev, messages: [...earlier, message, ...(reply ? [reply] : [])] };
      });
    } finally {
      setSending(false);
    }
  };

  const handleAction = async (msg: IDotMessage, actionId: string, doneText?: string) => {
    const key = `${msg.id}:${actionId}`;
    if (busyAction === key) return;
    setBusyAction(key);
    setActionError(null);
    try {
      const { message } = await runDotAction(msg.id, actionId, doneText);
      setState((prev) =>
        prev
          ? {
              ...prev,
              messages: prev.messages.map((m) => (m.id === message.id ? message : m)),
            }
          : prev,
      );
    } catch {
      setActionError('Не удалось выполнить действие');
    } finally {
      setBusyAction(null);
    }
  };

  const handleTogglePause = async () => {
    if (!state) return;
    const { paused } = await setDotPaused(!state.paused);
    setState((prev) => (prev ? { ...prev, paused } : prev));
  };

  const handleAddWatch = async () => {
    const title = newWatchTitle.trim();
    if (!title) return;
    const item = await createDotWatchItem({ kind: 'reminder', title });
    setNewWatchTitle('');
    setState((prev) => (prev ? { ...prev, watchItems: [item, ...prev.watchItems] } : prev));
  };

  const handleRemoveWatch = async (id: string) => {
    await deleteDotWatchItem(id);
    setState((prev) => (prev ? { ...prev, watchItems: prev.watchItems.filter((w) => w.id !== id) } : prev));
  };

  const openAttachment = (att: IDotAttachment) => {
    setSelectedAtt(att);
    setPaneTab('detail');
  };

  const messages = state?.messages ?? [];
  const watchItems = state?.watchItems ?? [];

  return (
    <div className="hx-dot" data-testid="dot-page">
      <section className="hx-dot__chat">
        <header className="hx-dot__head">
          {onOpenDrawer && (
            <button
              type="button"
              className="hx-dot__ib hx-dot__menu"
              onClick={onOpenDrawer}
              aria-label="Меню"
            >
              <Icon name="menu" size="sm" />
            </button>
          )}
          <div className="hx-dot__title">Дот</div>
          <div className="hx-dot__head-acts">
            <button
              type="button"
              className="hx-dot__ib"
              data-on={paneTab === 'watch'}
              onClick={() => setPaneTab((p) => (p === 'watch' ? null : 'watch'))}
              title="На контроле"
              aria-label="На контроле"
            >
              <Icon name="clock" size="sm" />
            </button>
            <button
              type="button"
              className="hx-dot__ib"
              data-on={paneTab === 'tg'}
              onClick={() => setPaneTab((p) => (p === 'tg' ? null : 'tg'))}
              title="Telegram"
              aria-label="Telegram"
            >
              <Icon name="send" size="sm" />
            </button>
          </div>
        </header>

        <div className="hx-dot__feed">
          {loading && <div className="hx-dot__empty">Загружаем…</div>}
          {!loading && error && <div className="hx-dot__empty">{error}</div>}
          {actionError && <div className="hx-dot__empty">{actionError}</div>}
          {!loading && !error && messages.length === 0 && (
            <div className="hx-dot__empty">
              <b>Тихо</b>
              Напишу сюда или в Telegram, только если появится что-то действительно важное.
            </div>
          )}

          {messages.map((m, idx) => {
            const prev = messages[idx - 1];
            const showTime = !prev || m.createdAt - prev.createdAt > 10 * 60_000;
            return (
              <div key={m.id} className="hx-dot__group">
                {showTime && (
                  <div className="hx-dot__daysep">
                    <span>{formatTime(m.createdAt)}</span>
                  </div>
                )}
                {m.role === 'user' ? (
                  <div className="hx-dot__me">{m.body}</div>
                ) : (
                  <>
                    {m.stepNote && (
                      <div className="hx-dot__step">
                        <span className="hx-dot__step-ok">
                          <Icon name="check" size="sm" />
                        </span>
                        <span>{m.stepNote}</span>
                      </div>
                    )}
                    <p className="hx-dot__msg">{m.body}</p>
                    {m.attachment?.kind === 'doc' && m.attachment.meta?.url?.startsWith('https://') && (
                      <a className="hx-dot__ab" href={m.attachment.meta.url} target="_blank" rel="noreferrer">
                        {m.attachment.title}
                      </a>
                    )}
                    {m.attachment && m.attachment.kind !== 'doc' && m.attachment.kind !== 'scout_summary' && (
                      <button
                        type="button"
                        className="hx-dot__att"
                        data-tone={m.attachment.tone ?? 'draft'}
                        onClick={() => openAttachment(m.attachment!)}
                      >
                        {(m.attachment.lines?.length || m.attachment.preview) && (
                          <div className="hx-dot__att-pv">
                            {m.attachment.lines?.length ? (
                              m.attachment.lines.map((ln, i) => <div key={i}>{ln}</div>)
                            ) : (
                              <div className="hx-dot__att-draft">{m.attachment.preview}</div>
                            )}
                          </div>
                        )}
                        <div className="hx-dot__att-m">
                          <span className="hx-dot__att-ic">
                            <Icon name={m.attachment.icon ?? 'file-text'} size="sm" />
                          </span>
                          <span className="hx-dot__att-t">
                            <b>{m.attachment.title}</b>
                            {m.attachment.subtitle && <small>{m.attachment.subtitle}</small>}
                          </span>
                          <Icon name="panel-right" size="sm" />
                        </div>
                      </button>
                    )}
                    {m.attachment?.kind === 'scout_summary' && (
                      <details className="hx-dot__scout-menu">
                        <summary className="hx-dot__ab" aria-label="Действия с опросами">
                          ⋯
                        </summary>
                        <div className="hx-dot__acts">
                          <button
                            type="button"
                            className="hx-dot__ab"
                            onClick={(event) => {
                              setReplyTo(m);
                              const details = event.currentTarget.closest('details');
                              if (details) details.open = false;
                            }}
                          >
                            Ответить
                          </button>
                          {m.actions
                            ?.filter((action) => !action.done)
                            .map((action) => (
                              <button
                                key={action.id}
                                type="button"
                                className="hx-dot__ab"
                                disabled={busyAction === `${m.id}:${action.id}`}
                                onClick={() => void handleAction(m, action.id)}
                              >
                                {action.label}
                              </button>
                            ))}
                        </div>
                      </details>
                    )}
                    {m.attachment?.kind !== 'scout_summary' && m.actions && m.actions.length > 0 && (
                      <div className="hx-dot__acts">
                        {m.actions.map((act) =>
                          act.done ? (
                            <span key={act.id} className="hx-dot__done">
                              <Icon name="check" size="sm" />
                              {act.doneText || act.label}
                            </span>
                          ) : (
                            <button
                              key={act.id}
                              type="button"
                              className="hx-dot__ab"
                              data-primary={act.primary ? 'true' : undefined}
                              disabled={busyAction === `${m.id}:${act.id}`}
                              onClick={() => {
                                if (act.kind === 'open_chat' && m.workerChatId) {
                                  const chat = chatTarget(`chat:${m.workerChatId}`);
                                  if (chat) openConversation(chat);
                                } else if (act.kind === 'open_pane' && m.attachment) {
                                  openAttachment(m.attachment);
                                } else if (act.kind === 'edit') {
                                  setDraft(act.payload || `Поправь: ${m.body.slice(0, 60)}`);
                                } else if (act.kind === 'copy' && m.attachment?.preview) {
                                  void navigator.clipboard?.writeText(m.attachment.preview);
                                  void handleAction(m, act.id, act.doneText);
                                } else {
                                  void handleAction(m, act.id, act.doneText);
                                }
                              }}
                            >
                              {busyAction === `${m.id}:${act.id}`
                                ? act.kind === 'start_task'
                                  ? 'Запускаю…'
                                  : 'Отправляю…'
                                : act.label}
                            </button>
                          ),
                        )}
                      </div>
                    )}
                  </>
                )}
              </div>
            );
          })}
        </div>

        <div className="hx-dot__comp">
          {replyTo && (
            <div className="hx-dot__comp-row">
              <small>Ответ на сводку Дота</small>
              <button type="button" className="hx-dot__ab" onClick={() => setReplyTo(null)}>
                Отменить ответ
              </button>
            </div>
          )}
          {/* The product's own field (the chat's composer, with the machine's voice), not a look-alike of it. */}
          <ReplyMachine.Provider value={machine}>
            <CardReply
              value={draft}
              onChange={setDraft}
              busy={sending}
              placeholder="Написать Доту…"
              onSend={() => void handleSend()}
              sendLabel="Отправить"
            />
          </ReplyMachine.Provider>
          <div className="hx-dot__comp-row">
            <button
              type="button"
              className="hx-dot__model"
              onClick={() => setPaneTab((p) => (p === 'watch' ? null : 'watch'))}
            >
              <i className="hx-dot__star">✺</i>
              <span>
                {state?.paused ? 'Дот на паузе' : awaitingReplyUntil > 0 ? 'Жду ответа Дота…' : 'Дот'}
              </span>
            </button>
          </div>
        </div>
      </section>

      {paneTab && (
        <aside className="hx-dot__rs" aria-label="Боковая панель Дота">
          <div className="hx-dot__lh">
            <div className="hx-dot__lhtabs">
              {selectedAtt && (
                <button
                  type="button"
                  className="hx-dot__lht"
                  data-on={paneTab === 'detail'}
                  onClick={() => setPaneTab('detail')}
                >
                  <Icon name={selectedAtt.icon ?? 'file-text'} size="sm" />
                  <span>Детали</span>
                </button>
              )}
              <button
                type="button"
                className="hx-dot__lht"
                data-on={paneTab === 'watch'}
                onClick={() => setPaneTab('watch')}
              >
                <Icon name="clock" size="sm" />
                <span>На контроле</span>
              </button>
              <button
                type="button"
                className="hx-dot__lht"
                data-on={paneTab === 'tg'}
                onClick={() => setPaneTab('tg')}
              >
                <Icon name="send" size="sm" />
                <span>TG</span>
              </button>
            </div>
            <span className="hx-dot__sp" />
            <button
              type="button"
              className="hx-dot__ib"
              onClick={() => setPaneTab(null)}
              aria-label="Закрыть"
            >
              <Icon name="x" size="sm" />
            </button>
          </div>

          <div className="hx-dot__lb">
            {paneTab === 'detail' && selectedAtt && (
              <>
                <div className="hx-dot__pcard">
                  <b>{selectedAtt.title}</b>
                  {selectedAtt.subtitle && <small>{selectedAtt.subtitle}</small>}
                </div>
                {selectedAtt.detailCode && <pre className="hx-dot__code">{selectedAtt.detailCode}</pre>}
                {selectedAtt.detailRows && selectedAtt.detailRows.length > 0 && (
                  <div className="hx-dot__tbl">
                    {selectedAtt.detailRows.map((r, i) => (
                      <div key={i} style={{ display: 'contents' }}>
                        <span>{r.label}</span>
                        <b>{r.value}</b>
                      </div>
                    ))}
                  </div>
                )}
              </>
            )}

            {paneTab === 'watch' && (
              <>
                <div className="hx-dot__add">
                  <input
                    value={newWatchTitle}
                    onChange={(e) => setNewWatchTitle(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') void handleAddWatch();
                    }}
                    placeholder="Добавить напоминание…"
                  />
                  <button type="button" className="hx-dot__ab" onClick={() => void handleAddWatch()}>
                    Добавить
                  </button>
                </div>
                {watchItems.length === 0 && (
                  <div className="hx-dot__pcard">
                    <small>Пока ничего не стоит на контроле.</small>
                  </div>
                )}
                {watchItems.map((it) => (
                  <div key={it.id} className="hx-dot__pcard">
                    <div className="hx-dot__pcard-top">
                      <b>{it.title}</b>
                      <button
                        type="button"
                        className={it.expectation || it.kind === 'routine' ? 'hx-dot__ab' : 'hx-dot__ib'}
                        onClick={() => void handleRemoveWatch(it.id)}
                        aria-label={
                          it.expectation
                            ? 'Отменить ожидание'
                            : it.kind === 'routine'
                              ? 'Поставить задачу на паузу'
                              : 'Удалить'
                        }
                      >
                        {it.expectation ? (
                          'Отменить'
                        ) : it.kind === 'routine' ? (
                          'Пауза'
                        ) : (
                          <Icon name="x" size="sm" />
                        )}
                      </button>
                    </div>
                    <small>
                      {it.expectation
                        ? 'Ожидание'
                        : it.kind === 'routine'
                          ? 'Регулярная задача'
                          : it.kind === 'case'
                            ? 'Дело'
                            : 'Будильник'}
                      {it.expectation && it.expiresAt ? ` · до ${formatWake(it.expiresAt)}` : ''}
                      {it.wakeAt ? ` · ${formatWake(it.wakeAt)}` : ''}
                      {it.externalRef ? ` · ${it.externalRef}` : ''}
                    </small>
                    {it.notes && <small>{it.notes}</small>}
                  </div>
                ))}
                <button type="button" className="hx-dot__ab" onClick={() => void handleTogglePause()}>
                  {state?.paused ? 'Включить Дот' : 'Поставить Дот на паузу'}
                </button>
              </>
            )}

            {paneTab === 'tg' && (
              <div className="hx-dot__pcard">
                <b>Telegram-доставка</b>
                <small>
                  Срочные напоминания и важные итоги Дот дублирует коротким сообщением в Telegram — даже если
                  ноутбук закрыт.
                </small>
              </div>
            )}
          </div>
        </aside>
      )}
    </div>
  );
};

export default DotPage;
