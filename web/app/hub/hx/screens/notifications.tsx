import { useMemo, useState } from 'react';

import { useNow } from '../../lib/hooks';
import { Link } from '../../lib/router';
import type { ShellData } from '../../org/types';
import { useOrg } from '../../org/context';
import { isConfirmation, type Notice, noticeOf, noticeTime } from '../notification-model';
import { useNotifications } from '../notifications';
import { Picker } from '../picker';
import { Head } from '../shell';
import { Btn, Drawer, Icon } from '../ui';
import { TrustMachine } from './machines/trust';
import '../styles/notifications.css';

const filters = [
  { label: 'Все', match: () => true },
  { label: 'Непрочитанные', match: (row: Notice) => !row.n.read },
  { label: 'Заявки', match: (row: Notice) => row.request },
  { label: 'Требуют решения', match: (row: Notice) => row.decision },
];

export const NotificationList = ({ shell, base = '' }: { shell?: ShellData; base?: string }) => {
  const feed = useNotifications();
  const [filter, setFilter] = useState(0);
  const [query, setQuery] = useState('');
  const [topic, setTopic] = useState('');
  const [opened, setOpened] = useState<string | null>(null);
  const now = useNow(30_000);
  const rows = useMemo(
    () =>
      feed.items
        .map((n) => noticeOf(n, shell))
        .sort((a, b) => (Date.parse(b.n.at) || 0) - (Date.parse(a.n.at) || 0)),
    [feed.items, shell],
  );
  const active = rows.find((r) => r.n.id === opened);
  const search = query.trim().toLocaleLowerCase('ru');
  const topics = [...new Set(rows.map((r) => r.topic))];
  const options = ['', ...topics].map((value) => ({
    value,
    label: `${value || 'Все типы'} · ${value ? rows.filter((r) => r.topic === value).length : rows.length}`,
  }));
  const selectedTopic = topics.includes(topic) ? topic : '';
  const found = rows.filter(
    (r) => (!selectedTopic || r.topic === selectedTopic) && r.search.includes(search),
  );
  const groups = new Map<string, Notice[]>();
  for (const row of found.filter(filters[filter].match)) {
    const { day } = noticeTime(row.n.at, now);
    if (!groups.has(day)) groups.set(day, []);
    groups.get(day)!.push(row);
  }
  const reset = () => {
    setQuery('');
    setFilter(0);
    setTopic('');
  };
  const read = (row: Notice) => {
    if (!row.n.read) void feed.mark([row.n.id], true);
  };
  const show = (row: Notice) => {
    setOpened(row.n.id);
    read(row);
  };
  const action = (row: Notice) => {
    if (!row.target) return null;
    return (
      <Link
        className="hx-btn nf-action"
        data-size="sm"
        data-variant="outline"
        to={base + row.target.path}
        onClick={() => read(row)}
      >
        {row.target.label}
        <Icon size="sm" i="arrow-right" />
      </Link>
    );
  };
  const markAll = (
    <Btn
      variant="outline"
      size="sm"
      icon="check"
      disabled={!feed.unread || feed.busy}
      onClick={() =>
        void feed.mark(
          rows.filter((r) => !r.n.read).map((r) => r.n.id),
          true,
        )
      }
    >
      Прочитать все
    </Btn>
  );
  return (
    <>
      {shell ? (
        <Head title="Уведомления" lead="Заявки и события администрирования" acts={markAll} />
      ) : (
        <div className="nf-controls">
          <h1 className="hx-set__title">Уведомления</h1>
          {markAll}
        </div>
      )}
      <div className="nf">
        <div className="nf-controls">
          <div className="hx-set__seg" role="radiogroup" aria-label="Фильтр уведомлений">
            {filters.map((f, i) => (
              <button
                key={f.label}
                type="button"
                className="hx-set__seg-item"
                role="radio"
                aria-checked={filter === i}
                onClick={() => setFilter(i)}
              >
                {f.label}
                <span>{found.filter(f.match).length}</span>
              </button>
            ))}
          </div>
          <Picker label="Тип уведомлений" options={options} value={selectedTopic} onChange={setTopic} />
        </div>
        <label className="nf-search">
          <Icon i="search" size="sm" />
          <input
            type="search"
            placeholder="Найти уведомление, машину или человека…"
            aria-label="Поиск уведомлений"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </label>
        {feed.error && (
          <div className="nf-error" role="alert">
            {feed.error}
            <Btn size="sm" variant="outline" onClick={feed.refresh}>
              Обновить
            </Btn>
          </div>
        )}
        {feed.loading && <div className="hx-sk nf-loading" role="status" aria-label="Загрузка" />}
        {!groups.size && !feed.loading && !feed.error && (
          <div className="nf-empty" role="status">
            <Icon i="bell" size="lg" />
            <h3>
              {!rows.length
                ? 'Пока нет уведомлений'
                : filter === 1 && !feed.unread
                  ? 'Все уведомления прочитаны'
                  : 'Ничего не найдено'}
            </h3>
            {rows.length > 0 && (
              <Btn variant="outline" size="sm" onClick={reset}>
                Все уведомления
              </Btn>
            )}
          </div>
        )}
        {[...groups].map(([day, list]) => (
          <section key={day}>
            <h3 className="nf-day">{day}</h3>
            <div className="t-card nf-list">
              {list.map((row) => {
                const { n, title, icon, context, decision } = row;
                const time = noticeTime(n.at, now);
                const markText = n.read ? 'Отметить непрочитанным' : 'Отметить прочитанным';
                return (
                  <article className="nf-row" key={n.id} data-new={!n.read}>
                    <button type="button" className="nf-open" onClick={() => show(row)}>
                      <span
                        className="nf-icon"
                        data-tone={
                          decision
                            ? 'warn'
                            : n.type === 'machine_offline' || n.severity === 'critical'
                              ? 'risk'
                              : 'info'
                        }
                      >
                        <Icon i={icon} />
                      </span>
                      <span className="nf-text">
                        <span className="nf-line">
                          <b>{title}</b>
                          <time title={time.exact} dateTime={time.dateTime}>
                            {time.label}
                          </time>
                        </span>
                        {context && <span className="nf-desc">{context}</span>}
                        <span className="nf-meta">
                          {row.topic}
                          {n.reminder && <span className="nf-reminder">Напоминание</span>}
                          {decision && <span className="nf-tag">Требует решения</span>}
                        </span>
                      </span>
                    </button>
                    {action(row)}
                    <button
                      type="button"
                      className="nf-dot"
                      disabled={feed.busy}
                      aria-label={markText}
                      title={markText}
                      onClick={() => void feed.mark([n.id], !n.read)}
                    >
                      <span />
                    </button>
                  </article>
                );
              })}
            </div>
          </section>
        ))}
      </div>
      {active && (
        <Drawer
          open
          className="md"
          label="Уведомление"
          title={active.topic}
          lead={
            <span className="md-ic">
              <Icon i={active.icon} />
            </span>
          }
          sub={noticeTime(active.n.at, now).exact || 'Время неизвестно'}
          onClose={() => setOpened(null)}
        >
          <h2 className="nf-title">{active.title}</h2>
          <p className="nf-detail">{active.context}</p>
          {active.decision && <p className="nf-detail">Отметка о прочтении не закрывает заявку.</p>}
          {feed.error && <p role="alert">{feed.error}</p>}
          {isConfirmation(active.n) && !active.n.orgId && active.n.canTrust && active.n.machineId && (
            <TrustMachine
              id={active.n.machineId}
              name={active.n.machineName || active.n.machineId}
              onTrusted={() => setOpened(null)}
            />
          )}
          {action(active)}
        </Drawer>
      )}
    </>
  );
};

const Screen = () => {
  const { shell, base } = useOrg();
  return <NotificationList shell={shell} base={base} />;
};

export default Screen;
