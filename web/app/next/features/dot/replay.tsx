import { useEffect, useState, type FormEvent } from 'react';
import Icon from '@/next/ui/icon';
import MetisMark from '@/next/ui/metis-mark';
import Md from '@/next/features/chat/md';
import { VirtualWidgetTime } from '@/next/features/widgetkit/clock';
import { DotResultCard } from './result-card';
import { DotDigest, DotNow, isDigestNoise } from './dot-priority';
import { DotLiveHeading, VirtualDotTime } from './live-time';
import {
  compareDotReplay,
  fetchDotReplay,
  listDotReplays,
  startDotReplay,
  sendReplayReply,
  simulateReplayAction,
  type IDotReplay,
  type IDotReplayEvent,
  type IDotReplayInfo,
} from './api';

import './replay.css';

const dateTime = new Intl.DateTimeFormat('ru', {
  day: 'numeric',
  month: 'short',
  hour: '2-digit',
  minute: '2-digit',
  timeZone: 'Europe/Moscow',
});
const eventTime = new Intl.DateTimeFormat('ru', {
  hour: '2-digit',
  minute: '2-digit',
  timeZone: 'Europe/Moscow',
});
const inputTime = new Intl.DateTimeFormat('sv-SE', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  timeZone: 'Europe/Moscow',
});
const statuses: Record<string, string> = {
  queued: 'В очереди',
  running: 'Выполняется',
  done: 'Готово',
  failed: 'С ошибкой',
  skipped: 'Пропущено',
};
const reasons: Record<string, string> = {
  passed: 'Прошло фильтр',
  skipped_group_noise: 'Разговор в группе без упоминания',
  skipped_duplicate: 'Событие того же треда в пределах окна отсечки',
  skipped_bot: 'Сообщение бота',
  skipped_archived: 'Архив',
  skipped_system_chat: 'Служебное сообщение',
  skipped_empty: 'Пустое событие',
  skipped_webhook_noise: 'Служебное событие вебхука',
  skipped_internal_signal: 'Внутренний сигнал',
};

export function ReplayControls({ onOpen }: { onOpen: (id: string) => void }) {
  const [stamp] = useState(Date.now);
  const [from, setFrom] = useState(inputTime.format(stamp - 12 * 3_600_000).replace(' ', 'T'));
  const [to, setTo] = useState(inputTime.format(stamp).replace(' ', 'T'));
  const [synthetic, setSynthetic] = useState(false);
  const [history, setHistory] = useState<IDotReplayInfo[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true);
    setError('');
    try {
      const row = await startDotReplay({
        from: `${from}:00+03:00`,
        to: `${to}:00+03:00`,
        set: synthetic ? 'synthetic:day-v1' : undefined,
      });
      onOpen(row.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Не удалось начать прогон');
    } finally {
      setBusy(false);
    }
  }
  return (
    <details
      className="hx-dot-replay__controls"
      onToggle={(e) => {
        if (e.currentTarget.open)
          void listDotReplays()
            .then(setHistory)
            .catch(() => setError('История прогонов недоступна'));
      }}
    >
      <summary>Прогнать день</summary>
      <div>
        <form onSubmit={(event) => void submit(event)}>
          <label>
            С{' '}
            <input
              type="datetime-local"
              value={from}
              required
              onChange={(e) => setFrom(e.currentTarget.value)}
            />
          </label>
          <label>
            По{' '}
            <input type="datetime-local" value={to} required onChange={(e) => setTo(e.currentTarget.value)} />
          </label>
          <small>Московское время</small>
          <label>
            <input
              type="checkbox"
              checked={synthetic}
              onChange={(e) => setSynthetic(e.currentTarget.checked)}
            />{' '}
            Синтетический день
          </label>
          <button type="submit" className="hx-dot__action" data-main disabled={busy}>
            Начать прогон
          </button>
        </form>
        <section aria-label="История прогонов">
          {history.map((row) => (
            <button type="button" key={row.id} onClick={() => onOpen(row.id)}>
              {dateTime.formatRange(row.from, row.to)} · {row.version} · {dateTime.format(row.createdAt)} ·{' '}
              {statuses[row.status] ?? row.status}
            </button>
          ))}
        </section>
        {error && <p role="alert">{error}</p>}
      </div>
    </details>
  );
}

function ReplayTrace({ row }: { row: IDotReplayEvent }) {
  return (
    <details className="hx-dot-replay__trace">
      <summary>Почему</summary>
      <dl>
        <dt>Источник</dt>
        <dd>
          {row.event.source} · {row.event.type}
          {row.event.ext && ` · ${row.event.ext}`}
        </dd>
        {row.event.facts && Object.keys(row.event.facts).length > 0 && (
          <>
            <dt>Поля события</dt>
            <dd>
              <pre>{JSON.stringify(row.event.facts, null, 2)}</pre>
            </dd>
          </>
        )}
        <dt>Фильтр</dt>
        <dd>{reasons[row.filter] ?? row.filter}</dd>
        <dt>Решение</dt>
        <dd>{row.note || statuses[row.status] || row.status}</dd>
        {row.importance && (
          <>
            <dt>Важность</dt>
            <dd>
              {row.importance}/5{row.importanceWhy && ` · ${row.importanceWhy}`}
            </dd>
          </>
        )}
        {row.context && (
          <>
            <dt>Контекст дел</dt>
            <dd>
              <pre>{row.context}</pre>
            </dd>
          </>
        )}
        {row.reads && (
          <>
            <dt>Данные</dt>
            <dd>
              {row.reads === 'current'
                ? 'Чтение источников без исторического снимка: сегодняшние данные'
                : 'Обезличенный синтетический набор'}
            </dd>
          </>
        )}
        {row.stepNote && (
          <>
            <dt>Что проверено</dt>
            <dd>
              <Md md={row.stepNote} />
            </dd>
          </>
        )}
        {row.tools?.length ? (
          <>
            <dt>Инструменты</dt>
            <dd>{row.tools.join(', ')}</dd>
          </>
        ) : null}
        {row.costUsd !== undefined && (
          <>
            <dt>Стоимость</dt>
            <dd>{row.costUsd.toFixed(3)} USD</dd>
          </>
        )}
        {row.durationMs !== undefined && (
          <>
            <dt>Время воркера</dt>
            <dd>{(row.durationMs / 1000).toFixed(1)} с</dd>
          </>
        )}
        {row.expected && (
          <>
            <dt>Эталон</dt>
            <dd>
              {row.expected.show ? 'Показать' : 'Пропустить'}
              {row.expected.widget && ` · ${row.expected.widget}`}
              {row.expected.case && ` · ${row.expected.case}`}
              {row.expected.parent && ` → ${row.expected.parent}`}
              {row.expected.text && ` · «${row.expected.text}»`}
            </dd>
          </>
        )}
      </dl>
    </details>
  );
}

function ReplayMessage({
  row,
  replay,
  onUpdated,
}: {
  row: IDotReplayEvent;
  replay: IDotReplay;
  onUpdated: (value: IDotReplay) => void;
}) {
  const [actions, setActions] = useState<string[]>([]);
  const [reply, setReply] = useState('');
  const [sending, setSending] = useState(false);
  const [error, setError] = useState('');
  const children = replay.events.filter((entry) => entry.threadOf === row.event.id);
  const onReply = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setSending(true);
    setError('');
    try {
      const updated = await sendReplayReply(replay.id, row.event.id, reply);
      setReply('');
      onUpdated(updated);
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Ответ в прогоне недоступен');
    } finally {
      setSending(false);
    }
  };
  const message = row.message;
  if (!message) return null;
  const simulate = (label: string) => {
    void simulateReplayAction(replay.id, row.event.id, label)
      .then(({ simulated }) => setActions(simulated))
      .catch(() => setError('Не удалось записать симуляцию действия'));
  };
  const now = Date.parse(row.event.at);
  return (
    <div className="hx-dot__group">
      <div className="hx-dot__time">{eventTime.format(now)}</div>
      <article
        className="hx-dot__row"
        id={`dot-message-${message.id}`}
        data-ctx="solo"
        onClickCapture={(event) => {
          const link = event.target instanceof Element && event.target.closest('a[href]');
          if (link) {
            event.preventDefault();
            event.stopPropagation();
            simulate(`Открыть ${link.textContent?.trim() || 'ссылку'}`);
          }
        }}
      >
        <div className="hx-dot__bubble">
          <span className="hx-dot__author">
            <MetisMark className="hx-dot__author-mark" />
            Метис
          </span>
          <VirtualDotTime.Provider value={now}>
            <VirtualWidgetTime.Provider value={now}>
              {message.result && (message.result.relativeAt || message.result.meeting) && (
                <DotLiveHeading result={message.result} />
              )}
              <div className="hx-dot__message-text">
                <Md md={message.body} />
              </div>
              {message.result && (
                <DotResultCard
                  result={message.result}
                  onChoice={simulate}
                  onTake={() => simulate('Взять в работу')}
                  onStop={() => simulate('Остановить процесс')}
                />
              )}
            </VirtualWidgetTime.Provider>
          </VirtualDotTime.Provider>
          {!!message.actions?.length && (
            <div className="hx-dot__draft-actions">
              {message.actions.map((action) => (
                <button
                  className="hx-dot__action"
                  type="button"
                  key={action.id}
                  onClick={() => simulate(action.label)}
                >
                  {action.label}
                </button>
              ))}
            </div>
          )}
          {[...new Set([...(row.simulated ?? []), ...actions])].map((action) => (
            <p key={action} className="hx-dot__muted">
              В прогоне: выполнил бы «{action}»
            </p>
          ))}
          <details className="hx-dot-replay__trace">
            <summary>{children.length ? `Тред прогона · ${children.length}` : 'Ответить в треде'}</summary>
            {children.map((child) => (
              <div key={child.event.id} className="hx-dot-replay__reply">
                <strong>Вы</strong>
                <Md md={child.question ?? ''} />
                <strong>Метис</strong>
                {child.message ? (
                  <Md md={child.message.body} />
                ) : (
                  <p>{child.note ?? statuses[child.status]}</p>
                )}
              </div>
            ))}
            <form onSubmit={(event) => void onReply(event)}>
              <textarea
                aria-label="Ответ в треде прогона"
                placeholder="Ответить в треде…"
                value={reply}
                required
                maxLength={4000}
                onChange={(e) => setReply(e.currentTarget.value)}
              />
              <button type="submit" className="hx-dot__action" disabled={sending || replay.status !== 'done'}>
                Ответить
              </button>
            </form>
          </details>
          {error && <p role="alert">{error}</p>}
          <ReplayTrace row={row} />
        </div>
      </article>
    </div>
  );
}

export function ReplayView({ id, onClose }: { id: string; onClose: () => void }) {
  const [data, setData] = useState<IDotReplay>();
  const [all, setAll] = useState(false);
  const [against, setAgainst] = useState('live');
  const [history, setHistory] = useState<IDotReplayInfo[]>([]);
  const [reload, setReload] = useState(0);
  const [error, setError] = useState('');
  const [comparison, setComparison] = useState<Awaited<ReturnType<typeof compareDotReplay>>>();
  useEffect(() => {
    let active = true;
    let timer: number | undefined;
    async function refresh() {
      try {
        const value = await fetchDotReplay(id);
        if (!active) return;
        setData(value);
        if (value.status === 'running' || value.status === 'queued')
          timer = window.setTimeout(() => void refresh(), 4000);
      } catch (e) {
        if (active) setError(e instanceof Error ? e.message : 'Прогон недоступен');
      }
    }
    void listDotReplays()
      .then((rows) => {
        if (active) setHistory(rows);
      })
      .catch(() => {});
    void refresh();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [id, reload]);
  const messages = data?.events.flatMap((row) => (row.message && !row.threadOf ? [row.message] : [])) ?? [];
  return (
    <section className="hx-dot hx-dot-replay" aria-label="Прогон Метиса">
      <header className="hx-dot__column hx-dot-replay__head">
        <button type="button" onClick={onClose}>
          <Icon name="arrow-left" size="sm" /> В живую ленту
        </button>
        <span>
          {data
            ? `Прогон ${dateTime.formatRange(data.from, data.to)} · версия ${data.version} · не настоящая лента`
            : 'Прогон Метиса'}
        </span>
      </header>
      <div className="hx-dot__feed">
        <div className="hx-dot__column hx-dot__stream">
          {error && <p role="alert">{error}</p>}
          {data && (
            <>
              <div className="hx-dot-replay__tabs">
                <button type="button" aria-pressed={!all} onClick={() => setAll(false)}>
                  Лента прогона
                </button>
                <button type="button" aria-pressed={all} onClick={() => setAll(true)}>
                  Все события промежутка ({data.events.length})
                </button>
                <select
                  aria-label="С чем сравнить"
                  value={against}
                  onChange={(e) => setAgainst(e.currentTarget.value)}
                >
                  <option value="live">Живая лента</option>
                  {history
                    .filter((row) => row.id !== id)
                    .map((row) => (
                      <option key={row.id} value={row.id}>
                        {dateTime.formatRange(row.from, row.to)} · {row.version}
                      </option>
                    ))}
                </select>
                <button
                  type="button"
                  onClick={() =>
                    void compareDotReplay(id, against)
                      .then(setComparison)
                      .catch(() => setError('Сравнение недоступно'))
                  }
                >
                  Сравнить
                </button>
              </div>
              <p role="status">
                {statuses[data.status] ?? data.status} ·{' '}
                {data.events.filter((row) => row.message && !row.threadOf).length} сообщений
              </p>
              {comparison && (
                <details open>
                  <summary>
                    Появилось {comparison.added.length}, пропало {comparison.removed.length}, изменилось{' '}
                    {comparison.changed.length}
                  </summary>
                  <ul>
                    {comparison.added.map((line, i) => (
                      <li key={`${i}:${line}`}>+ {line}</li>
                    ))}
                    {comparison.changed.map((change) => (
                      <li key={change.event}>
                        {change.before} → {change.after}
                      </li>
                    ))}
                    {comparison.removed.map((line, i) => (
                      <li key={`${i}:${line}`}>− {line}</li>
                    ))}
                  </ul>
                </details>
              )}
              {!all && (
                <>
                  <DotNow messages={messages} now={data.to} />
                  <DotDigest messages={messages.filter(isDigestNoise)} />
                </>
              )}
              {all
                ? [...data.events]
                    .sort((a, b) => a.event.at.localeCompare(b.event.at))
                    .map((row) => (
                      <div className="hx-dot-replay__event" key={row.event.id}>
                        <b>
                          {eventTime.format(Date.parse(row.event.at))} · {row.event.source} · {row.event.type}
                        </b>
                        <span>{row.note || reasons[row.filter] || row.filter}</span>
                        <ReplayTrace row={row} />
                      </div>
                    ))
                : data.events
                    .filter((row) => row.message && !row.threadOf && !isDigestNoise(row.message))
                    .sort((a, b) => a.event.at.localeCompare(b.event.at))
                    .map((row) => (
                      <ReplayMessage
                        key={row.event.id}
                        row={row}
                        replay={data}
                        onUpdated={(value) => {
                          setData(value);
                          setReload((n) => n + 1);
                        }}
                      />
                    ))}
            </>
          )}
        </div>
      </div>
    </section>
  );
}
