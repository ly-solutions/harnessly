// The pieces both lists share: the tiles, the search, the link to ML Core, the row of a machine and the group head.
import { type CSSProperties, Fragment, type ReactNode, useState } from 'react';

import type { MachineGroup, OrgMachine } from '../../../org/api/machines';
import { Bars } from '../../charts/bars';
import { Strip } from '../../charts/strip';
import { Count, useLive } from '../../live';
import { type SortKey, useListView } from '../../sort-bar';
import { sortRows } from '../../sort';
import { Btn, Icon, initial } from '../../ui';
import {
  needsApproval,
  groupWeek,
  liveLoad,
  machinesWord,
  num,
  rowSt,
  rowStLabel,
  rowSub,
  type RowMode,
  type ServerRow,
  serverRows,
  type StepCounts,
  type StepFilter,
  type Tile,
  verText,
  weekText,
} from './calc';

export const Tiles = ({ tiles }: { tiles: readonly Tile[] }) => (
  <div className="dash hb-dash mo-tiles">
    <div className="sx-wrap">
      <div className="sx-grid">
        {tiles.map((t, i) => {
          const body = (
            <>
              <span className="sx-tile__top">
                <span className="sx-tile__icon">
                  <Icon i={t.icon} size="sm" />
                </span>
                {t.onPick && <Icon i="arrow-up-right" className="sx-tile__go" />}
              </span>
              <span className="sx-tile__chart">
                {t.strip ? <Strip parts={t.strip} /> : <Bars values={t.bars ?? []} />}
              </span>
              <span className="sx-tile__label">{t.label}</span>
              <span className="sx-tile__value">
                <Count text={t.value} />
              </span>
            </>
          );
          const style = { '--sx-i': i, '--sx-tone': t.tone } as CSSProperties;
          return t.onPick ? (
            <button key={t.label} type="button" className="sx-tile mo-tile" style={style} onClick={t.onPick}>
              {body}
            </button>
          ) : (
            <div key={t.label} className="sx-tile mo-tile" style={style}>
              {body}
            </div>
          );
        })}
      </div>
    </div>
  </div>
);

/** The skeleton of the whole screen: tiles, the bar and a list, in the boxes of the board. */
export const ListSkeleton = () => (
  <div className="mo" role="status" aria-label="Загрузка">
    <div className="mx-skel-tiles">
      {[0, 1, 2, 3].map((i) => (
        <span key={i} className="mx-skel" style={{ animationDelay: `${i * 0.1}s` }} />
      ))}
    </div>
    <div className="mx-skel-bar">
      <span className="mx-skel" />
      <span className="mx-skel" />
    </div>
    <div className="mx-skel-list">
      {[0, 1, 2, 3, 4].map((i) => (
        <span key={i} className="mx-skel" />
      ))}
    </div>
  </div>
);

/** A failed load: one row with the retry. */
export const ErrorRow = ({
  text,
  onRetry,
  action,
  onAction,
}: {
  text: string;
  onRetry: () => void;
  /** A way out other than trying again (debug mode of a machine the owner's rule keeps closed). */
  action?: string;
  onAction?: () => void;
}) => (
  <div className="mx-err" role="alert">
    <span>{text}</span>
    {action && onAction ? (
      <Btn variant="outline" size="sm" onClick={onAction}>
        {action}
      </Btn>
    ) : (
      <Btn variant="outline" size="sm" onClick={onRetry}>
        Повторить
      </Btn>
    )}
  </div>
);

/** The call to action of an empty list: the button for who may add, a hint for who may not. */
export const AddCta = ({ onAdd, lead }: { onAdd?: () => void; lead?: boolean }) =>
  onAdd ? (
    <div>
      <Btn variant="primary" size="sm" icon="plus" onClick={onAdd}>
        Добавить машину
      </Btn>
    </div>
  ) : lead ? (
    <small className="md-note">Машину добавляет админ тенанта: попросите его выдать код установки.</small>
  ) : null;

export const SearchBox = ({
  value,
  onChange,
  placeholder,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder: string;
}) => (
  <label className="mo-search">
    <Icon i="search" size="sm" />
    <input
      type="search"
      placeholder={placeholder}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      onKeyDown={(e) => {
        if (e.key === 'Escape') onChange('');
      }}
      aria-label={placeholder}
    />
    {value !== '' && (
      <button type="button" className="mo-search__x" onClick={() => onChange('')} aria-label="Очистить">
        <Icon i="x" size="sm" />
      </button>
    )}
  </label>
);

/** «Подробнее в ML Core»: shown when the hub knows where the charts and logs of the machines are. */
export const MlLink = ({ url, text }: { url: string | null; text: string }) =>
  url ? (
    <a className="mo-ext" href={url} target="_blank" rel="noopener noreferrer">
      <span className="md-ext__ic">
        <Icon i="activity" size="sm" />
      </span>
      <span className="mo-ext__t">
        <b>Подробнее в ML Core</b>
        <small>{text}</small>
      </span>
      <Icon i="arrow-up-right" size="sm" className="md-ext__go" />
    </a>
  ) : null;

export interface SegOption<T extends string> {
  id: T;
  label: ReactNode;
}

export const Seg = <T extends string>({
  options,
  value,
  onPick,
  label,
}: {
  options: readonly SegOption<T>[];
  value: T;
  onPick: (id: T) => void;
  label: string;
}) => (
  <div className="hx-set__seg" role="radiogroup" aria-label={label}>
    {options.map((o) => (
      <button
        key={o.id}
        type="button"
        className="hx-set__seg-item"
        role="radio"
        aria-checked={value === o.id}
        onClick={() => onPick(o.id)}
      >
        {o.label}
      </button>
    ))}
  </div>
);

const STEPS = [
  ['all', 'Все'],
  ['step', 'Требуют шага'],
  ['ready', 'Готовы'],
  ['mine', 'Мои'],
] as const;

/** The chips «Все / Требуют шага / Готовы / Мои» with the numbers. */
export const StepChips = ({
  value,
  counts,
  onPick,
}: {
  value: StepFilter;
  counts: StepCounts;
  onPick: (f: StepFilter) => void;
}) => (
  <Seg
    label="Фильтр"
    value={value}
    onPick={onPick}
    options={STEPS.map(([id, label]) => ({
      id,
      label: (
        <>
          {label} <span className="hd-n">{counts[id]}</span>
        </>
      ),
    }))}
  />
);

const MACHINE_SORTS: SortKey[] = [
  { id: 'name', label: 'Узел', first: 'asc' },
  { id: 'cpu', label: 'Процессор' },
  { id: 'ram', label: 'Память' },
  { id: 'week', label: 'За неделю' },
];

/** The sort of the flat list of machines (live hub only): the address keeps it, no key keeps the usual order. */
export const useMachineSort = () => {
  const live = useLive();
  const view = useListView(MACHINE_SORTS, { key: null, dir: 'desc' });
  const sort = (rows: OrgMachine[]): OrgMachine[] =>
    live && view.sort.key
      ? sortRows(rows, view.sort, {
          name: (m) => m.name,
          cpu: (m) => m.cpu ?? -1,
          ram: (m) => m.ram ?? -1,
          week: (m) => m.weekCostUsd ?? -1,
        })
      : rows;
  return { view, sort };
};

export type V2MachineTab = 'all' | 'mine' | 'team' | 'cloud';

/** Compact 1-row fleet status ribbon (1-in-1 with hab-harnessly-v2). */
export const FleetRibbon = ({
  online,
  total,
  avgLoad,
  issuesCount,
  attOpen,
  onToggleAtt,
}: {
  online: number;
  total: number;
  avgLoad: number | null;
  issuesCount: number;
  attOpen: boolean;
  onToggleAtt: () => void;
}) => (
  <div className="t-card viz-card dash-tile hd-card v2-ribbon">
    <span className="v2-ribbon__item">
      <span className="pill ok" style={{ height: 20, padding: '0 8px' }}>
        <span className="hd-d" />
        {online} из {total}
      </span>{' '}
      на связи
    </span>
    {avgLoad !== null && (
      <>
        <span className="v2-ribbon__sep" />
        <span className="v2-ribbon__item">
          <Icon i="cpu" size="sm" /> Средняя загрузка <b>{Math.round(avgLoad)}%</b>
        </span>
      </>
    )}
    <span className="hx-spacer" />
    {issuesCount > 0 ? (
      <button
        type="button"
        className="pill warn"
        style={{ cursor: 'pointer', border: 0 }}
        aria-expanded={attOpen}
        onClick={onToggleAtt}
      >
        <span className="hd-d" />
        Требуют внимания: {issuesCount} {attOpen ? '▴' : '▾'}
      </button>
    ) : (
      <span className="pill ok">Все узлы здоровы</span>
    )}
  </div>
);

const machineSpecLine = (m: OrgMachine): string => {
  const parts: string[] = [];
  if (m.os) parts.push(m.os);
  if (m.hw.cores > 0 || m.hw.ramGb > 0) {
    const hw = [m.hw.cores > 0 ? `${m.hw.cores} vCPU` : '', m.hw.ramGb > 0 ? `${m.hw.ramGb} ГБ` : '']
      .filter(Boolean)
      .join(' / ');
    if (hw) parts.push(hw);
  }
  if (parts.length === 0 && m.purpose) parts.push(m.purpose);
  if (m.runnerVersion) parts.push(`v${m.runnerVersion}`);
  return parts.join(' · ') || rowSub(m, 'flat-org');
};

const machineAccessLine = (m: OrgMachine): string => {
  if (m.kind === 'personal') {
    return m.ownerName ? `Личная · ${m.ownerName}` : 'Личная';
  }
  const base = m.cloud ? 'Облако' : 'Общий сервер';
  const where = m.teamName || m.tenantName;
  return where ? `${base} · ${where}` : base;
};

const statusPillOf = (m: OrgMachine, now: number): { cls: string; label: string } => {
  if (m.trustRequest) return { cls: 'warn', label: 'Ждёт подтверждения' };
  if (needsApproval(m)) return { cls: 'warn', label: 'Ждёт подтверждения' };
  if (m.runtime === 'blocked') return { cls: 'bad', label: 'Открытие запрещено' };
  if (m.awaitsOwner) return { cls: 'warn', label: 'Ждёт владельца' };
  if (m.pending) return { cls: 'warn', label: 'Ждёт подключения' };
  const st = rowSt(m);
  if (st === 'off') return { cls: 'bad', label: m.state === 'disabled' ? 'Отключена' : 'Не на связи' };
  if (m.runnerOutdated) return { cls: 'warn', label: 'Нужно обновить' };
  if (st === 'idle') return { cls: 'warn', label: rowStLabel(m, now) };
  return { cls: 'ok', label: 'Готова' };
};

const rowActionOf = (m: OrgMachine): { label: string; acc?: boolean } | null => {
  if (m.trustRequest) return { label: 'Проверить узел', acc: true };
  if (needsApproval(m)) return { label: 'Проверить', acc: true };
  if (m.awaitsOwner && m.mine) return { label: 'Принять', acc: true };
  if (m.state === 'offline') return { label: 'Проверить' };
  if (m.runnerOutdated && m.canManage) return { label: 'Обновить' };
  return null;
};

export const TableHead = ({ sorting }: { sorting?: ReturnType<typeof useMachineSort> }) => {
  const live = useLive();
  const view = live ? sorting?.view : undefined;
  const cols: [string | null, string][] = [
    ['name', 'Узел'],
    [null, 'Доступ и места'],
    ['cpu', 'Состояние и ресурсы'],
    [null, ''],
  ];
  return (
    <div className="v2-list__head">
      {cols.map(([id, label]) =>
        view && id ? (
          <span key={label}>
            <button
              type="button"
              className="live-sort"
              aria-sort={
                view.sort.key === id ? (view.sort.dir === 'asc' ? 'ascending' : 'descending') : undefined
              }
              onClick={() => view.pick(id)}
            >
              {label}
              <i aria-hidden="true">↓</i>
            </button>
          </span>
        ) : (
          <span key={label}>{label}</span>
        ),
      )}
    </div>
  );
};

export const MachineRow = ({
  m,
  now,
  onOpen,
  seat,
}: {
  m: OrgMachine;
  mode: RowMode;
  now: number;
  onOpen: (id: string) => void;
  /** A person's seat under its server: the server's load is told once, in the server's row. */
  seat?: boolean;
}) => {
  const st = rowSt(m);
  const off = st === 'off';
  const cpu = liveLoad(m, m.cpu);
  const ram = liveLoad(m, m.ram);
  const peak = cpu != null || ram != null ? Math.max(cpu ?? 0, ram ?? 0) : null;
  const pill = statusPillOf(m, now);
  const act = rowActionOf(m);
  return (
    <div
      role="button"
      tabIndex={0}
      className="v2-mrow"
      data-st={st}
      data-seat={seat ? '1' : undefined}
      onClick={() => onOpen(m.id)}
      onKeyDown={(e) => {
        if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
          e.preventDefault();
          onOpen(m.id);
        }
      }}
    >
      <div className="v2-mrow__col">
        <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          <span className="nm">{m.name}</span>
          {m.cloud && (
            <span className="pill acc" style={{ height: 19, padding: '0 7px' }}>
              Облако
            </span>
          )}
          {m.runnerOutdated && (
            <span className="v2-ag-chip v2-ag-chip--warn">
              <i />
              {verText(m)}
            </span>
          )}
        </div>
        <div
          className="mut2 sm"
          style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', marginTop: 2 }}
        >
          {machineSpecLine(m)}
        </div>
      </div>
      <div className="v2-mrow__col v2-mrow__acc">
        <div className="sm">{machineAccessLine(m)}</div>
        {weekText(m) !== '—' && <div className="mut2 sm">{weekText(m)} / нед</div>}
      </div>
      <div className="v2-mrow__col v2-mrow__res">
        <div className="v2-res-stack">
          <span className={`pill ${pill.cls}`}>
            <span className="hd-d" />
            {pill.label}
          </span>
          {seat ? null : off || peak === null ? (
            <span className="mut2 sm">нет данных</span>
          ) : (
            <div className="row" style={{ gap: 7, width: '100%' }}>
              <span
                className="hd-meter"
                data-t={peak > 85 ? 'bad' : peak > 68 ? 'warn' : 'ok'}
                style={{ '--w': `${Math.max(3, Math.min(100, Math.round(peak)))}%` } as CSSProperties}
              >
                <i />
              </span>
              <span className="sm num mut">
                {cpu != null ? `CPU ${Math.round(cpu)}%` : '—'}
                {ram != null ? ` · RAM ${Math.round(ram)}%` : ''}
              </span>
            </div>
          )}
        </div>
      </div>
      <div className="v2-mrow__act" onClick={(e) => e.stopPropagation()}>
        {act ? (
          <button
            type="button"
            className={act.acc ? 'v2-rbtn v2-rbtn--acc' : 'v2-rbtn'}
            onClick={() => onOpen(m.id)}
          >
            {act.label}
          </button>
        ) : (
          <Icon i="chevron-right" size="sm" className="mut2" />
        )}
      </div>
    </div>
  );
};

/** A server several people work on: one row with its load, the people's seats unfold under it. */
const ServerLine = ({
  s,
  now,
  open,
  onToggle,
}: {
  s: ServerRow;
  now: number;
  open: boolean;
  onToggle: () => void;
}) => {
  const m = s.server;
  const st = rowSt(m);
  const off = st === 'off';
  const cpu = liveLoad(m, m.cpu);
  const ram = liveLoad(m, m.ram);
  const peak = cpu != null || ram != null ? Math.max(cpu ?? 0, ram ?? 0) : null;
  const pill = statusPillOf(m, now);
  return (
    <div
      role="button"
      tabIndex={0}
      className="v2-mrow"
      data-st={st}
      data-server="1"
      aria-expanded={open}
      onClick={onToggle}
      onKeyDown={(e) => {
        if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
          e.preventDefault();
          onToggle();
        }
      }}
    >
      <div className="v2-mrow__col">
        <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          <span className="nm">{m.name}</span>
        </div>
        <div
          className="mut2 sm"
          style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', marginTop: 2 }}
        >
          {machineSpecLine(m)}
        </div>
      </div>
      <div className="v2-mrow__col v2-mrow__acc">
        <div className="sm">{machineAccessLine(m)}</div>
        <button
          type="button"
          className="pill acc"
          style={{ marginTop: 4, cursor: 'pointer', height: 21, border: 0 }}
          onClick={(e) => {
            e.stopPropagation();
            onToggle();
          }}
        >
          {s.seats.length} мест {open ? '▴' : '▾'}
        </button>
      </div>
      <div className="v2-mrow__col v2-mrow__res">
        <div className="v2-res-stack">
          <span className={`pill ${pill.cls}`}>
            <span className="hd-d" />
            {pill.label}
          </span>
          {off || peak === null ? (
            <span className="mut2 sm">нет данных</span>
          ) : (
            <div className="row" style={{ gap: 7, width: '100%' }}>
              <span
                className="hd-meter"
                data-t={peak > 85 ? 'bad' : peak > 68 ? 'warn' : 'ok'}
                style={{ '--w': `${Math.max(3, Math.min(100, Math.round(peak)))}%` } as CSSProperties}
              >
                <i />
              </span>
              <span className="sm num mut">
                {cpu != null ? `CPU ${Math.round(cpu)}%` : '—'}
                {ram != null ? ` · RAM ${Math.round(ram)}%` : ''}
              </span>
            </div>
          )}
        </div>
      </div>
      <div className="v2-mrow__act">
        <Icon i={open ? 'chevron-down' : 'chevron-right'} size="sm" className="mut2" />
      </div>
    </div>
  );
};

/** The rows of a table. With `seats` the machines of one server fold into the server's row (machine.seats). */
export const MachineRows = ({
  machines,
  mode,
  now,
  onOpen,
  seats,
}: {
  machines: readonly OrgMachine[];
  mode: RowMode;
  now: number;
  onOpen: (id: string) => void;
  seats: boolean;
}) => {
  const [open, setOpen] = useState<Record<string, boolean>>({});
  if (!seats) {
    return (
      <>
        {machines.map((m) => (
          <MachineRow key={m.id} m={m} mode={mode} now={now} onOpen={onOpen} />
        ))}
      </>
    );
  }
  return (
    <>
      {serverRows(machines).map((r) =>
        r.kind === 'machine' ? (
          <MachineRow key={r.m.id} m={r.m} mode={mode} now={now} onOpen={onOpen} />
        ) : (
          <Fragment key={r.s.key}>
            <ServerLine
              s={r.s}
              now={now}
              open={!!open[r.s.key]}
              onToggle={() => setOpen((o) => ({ ...o, [r.s.key]: !o[r.s.key] }))}
            />
            {open[r.s.key] &&
              r.s.seats.map((m) => (
                <MachineRow key={m.id} m={m} mode={mode} now={now} onOpen={onOpen} seat />
              ))}
          </Fragment>
        ),
      )}
    </>
  );
};

const share = (n: number, total: number): string => `${total > 0 ? ((n / total) * 100).toFixed(1) : '0.0'}%`;

/** One group of a list: the head with the bar and the numbers, and the table that unfolds under it. */
export const Group = ({
  group,
  sub,
  open,
  index,
  onToggle,
  word,
  children,
}: {
  group: MachineGroup;
  sub: string;
  open: boolean;
  index: number;
  onToggle: () => void;
  word?: string;
  children: ReactNode;
}) => {
  const { online, idle, offline, total } = group;
  const spend = groupWeek(group);
  return (
    <div className="mo-g" aria-expanded={open} style={{ '--i': index } as CSSProperties}>
      <button type="button" className="mo-g__head" onClick={onToggle}>
        <Icon i="chevron-right" size="sm" className="mo-g__chev" />
        <span className="hd-gmark">{initial(group.name)}</span>
        <span className="mo-g__t">
          <b>{group.name}</b>
          <small>{sub}</small>
        </span>
        <span className="mo-g__flag" data-show={offline > 0}>
          {offline > 0 ? `${offline} не на связи` : ''}
        </span>
        <span
          className="mo-g__bar"
          title={`${online} на связи · ${idle} простаивает · ${offline} не на связи`}
        >
          <i data-st="on" style={{ '--w': share(online, total) } as CSSProperties} />
          <i data-st="idle" style={{ '--w': share(idle, total) } as CSSProperties} />
          <i data-st="off" style={{ '--w': share(offline, total) } as CSSProperties} />
        </span>
        <span className="mo-g__n">
          {num(total)} <small>{word ?? machinesWord(total, false)}</small>
        </span>
        <span className="mo-g__s">
          {spend ?? '—'}
          <small> за неделю</small>
        </span>
      </button>
      <div className="mo-g__body">
        <div>{children}</div>
      </div>
    </div>
  );
};
