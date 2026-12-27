// The four cards under the chart: what changed in the environment and what it did, what needs attention, where the
// money goes for nothing, the teams side by side. A bubble on hover tells where a number comes from; the bubbles are
// drawn by CSS, nothing here re-renders while the pointer moves.
import type { CSSProperties, KeyboardEvent, ReactNode } from 'react';

import type { Change, DetailRow, Peers } from '../../../org/api/analytics';
import { useLive } from '../../live';
import { nextSort, readSort, sortRows, useParams } from '../../sort';
import { Icon } from '../../ui';
import {
  barWidths,
  changeTone,
  DASH,
  formatEffect,
  HEAT_NOTE,
  heatOf,
  peerCells,
  VERDICT_HINT,
  VERDICT_TONE,
  VERDICT_WORD,
} from './calc';
import { teamHex } from './colors';

const idx = (n: number): CSSProperties => ({ '--i': n }) as CSSProperties;

export const Card = ({
  title,
  count,
  lead,
  className,
  part,
  children,
}: {
  title: string;
  count?: number;
  lead?: string;
  className?: string;
  /** The block the sidebar scrolls to. */
  part?: string;
  children: ReactNode;
}) => (
  <div
    className={`t-card viz-card dash-tile dash-span-12${className ? ` ${className}` : ''}`}
    role="region"
    data-hx-part={part}
  >
    <header className="viz-card__header">
      <div className="viz-card__heading">
        <div className="viz-card__title-row">
          <h3 className="viz-card__title">
            {count === undefined ? (
              <span className="mx-card-title">{title}</span>
            ) : (
              <span className="at-title">
                {title} <span className="at-title__count">{count}</span>
              </span>
            )}
          </h3>
        </div>
        {lead && <p className="viz-card__description">{lead}</p>}
      </div>
    </header>
    <div className="viz-card__body">{children}</div>
  </div>
);

/** A hover bubble: a title and rows of «label — value». */
const Bubble = ({
  title,
  rows,
  note,
  className,
}: {
  title: string;
  rows: readonly DetailRow[];
  note?: string;
  className?: string;
}) => (
  <span className={className ? `anx-pop ${className}` : 'anx-pop'}>
    <span className="viz-tip">
      <span className="viz-tip__title">{title}</span>
      {rows.map((r) => (
        <span key={r.label} className="viz-tip__row">
          <span />
          <span>{r.label}</span>
          <b>{r.value}</b>
        </span>
      ))}
      {note && <span className="viz-tip__note">{note}</span>}
    </span>
  </span>
);

const KIND_ICON = { tool: 'plug', model: 'cpu', plugins: 'layers' } as const;
const dayMonth = (at: string): string => `${at.slice(8, 10)}.${at.slice(5, 7)}`;

export const Changes = ({
  changes,
  selected,
  onPick,
}: {
  changes: readonly Change[];
  /** The change shown on the big chart, with its week before and after. */
  selected?: string | null;
  /** Absent: the rows only read. */
  onPick?: (id: string) => void;
}) => (
  <Card
    title="Изменения и их эффект"
    lead={
      onPick
        ? 'Что меняли в окружении и как сдвинулись метрики: неделя до против недели после. Нажмите на изменение — график покажет его до и после'
        : 'Что меняли в окружении и как сдвинулись метрики: неделя до против недели после'
    }
    part="changes"
  >
    {changes.length === 0 ? (
      <p className="an-empty">За этот период в окружении ничего не меняли</p>
    ) : (
      <ol className="ancs">
        {changes.map((c, n) => (
          <li
            key={c.id}
            className="anc"
            data-tone={changeTone(c.effects)}
            data-pick={onPick ? '1' : undefined}
            data-on={selected === c.id ? '1' : undefined}
            style={idx(n)}
            {...(onPick
              ? {
                  role: 'button',
                  tabIndex: 0,
                  'aria-pressed': selected === c.id,
                  onClick: () => onPick(c.id),
                  onKeyDown: (e: KeyboardEvent<HTMLLIElement>) => {
                    if (e.key !== 'Enter' && e.key !== ' ') return;
                    e.preventDefault();
                    onPick(c.id);
                  },
                }
              : {})}
          >
            <span className="anc__rail">
              <span className="anc__ic">
                <Icon i={KIND_ICON[c.kind]} size="sm" />
              </span>
            </span>
            <div className="anc__b">
              <div className="anc__h">
                <b>{c.title}</b>
                <span>{`${dayMonth(c.at)} · ${c.meta}`}</span>
              </div>
              <div className="anc__es">
                {c.effects.map((e) => {
                  const tone = VERDICT_TONE[e.verdict];
                  const [w0, w1] = barWidths(e.before, e.after);
                  return (
                    <span key={e.kpi} className="anc-e" data-tone={tone}>
                      <span className="anc-e__n">{e.title}</span>
                      <span className="anc-e__bars">
                        <i style={{ '--w': `${w0}%` } as CSSProperties} />
                        <i style={{ '--w': `${w1}%` } as CSSProperties} />
                      </span>
                      <span className="anc-e__v">
                        {formatEffect(e.format, e.before)} <span className="anc-e__arr">→</span>{' '}
                        <b>{formatEffect(e.format, e.after)}</b>
                      </span>
                      <span className="an-chip anc-chip" data-st={tone} title={VERDICT_HINT[e.verdict]}>
                        {VERDICT_WORD[e.verdict]}
                      </span>
                    </span>
                  );
                })}
              </div>
            </div>
          </li>
        ))}
      </ol>
    )}
  </Card>
);

const MEAN = 'Среднее по пространству';

export const PeersCard = ({ peers, teamOrder }: { peers: Peers; teamOrder: readonly string[] }) => {
  const live = useLive();
  const p = useParams();
  const keys = ['name', ...peers.columns.map((_, i) => `c${i}`)];
  const sort = readSort(p.search, keys, { key: null, dir: 'desc' });
  const pick = (k: string) => {
    const n = nextSort(sort, k, k === 'name' ? 'asc' : 'desc');
    p.set({ sort: n.key, dir: n.dir });
  };
  const rows = live
    ? sortRows(peers.rows, sort, {
        name: (r) => r.name,
        ...Object.fromEntries(
          peers.columns.map((_, i) => [
            `c${i}`,
            (r: Peers['rows'][number]) => peerCells(r, peers.columns)[i]?.score ?? 0,
          ]),
        ),
      })
    : peers.rows;
  const head = (k: string, label: ReactNode) =>
    live ? (
      <button
        type="button"
        className="live-sort"
        aria-sort={sort.key === k ? (sort.dir === 'asc' ? 'ascending' : 'descending') : undefined}
        onClick={() => pick(k)}
      >
        {label}
        <i aria-hidden="true">↓</i>
      </button>
    ) : (
      label
    );
  return (
    <Card title={peers.title} lead={peers.sub}>
      <div
        className="anh"
        style={
          peers.columns.length === 8
            ? undefined
            : { gridTemplateColumns: `minmax(110px,1.2fr) repeat(${peers.columns.length},minmax(0,1fr))` }
        }
      >
        <span>{head('name', live ? 'Команда' : null)}</span>
        {peers.columns.map((c, i) => (
          <span key={c} className="anh__c">
            {head(`c${i}`, c)}
          </span>
        ))}
        {rows.flatMap((r, ri) => [
          <span key={`${r.id}-name`} className="anh__r">
            <span className="anh__sw" style={{ '--c': teamHex(teamOrder, r.name) } as CSSProperties} />
            {r.name}
          </span>,
          ...peerCells(r, peers.columns).map((cell, ci) => {
            const heat = heatOf(cell.score);
            const col = peers.columns[ci] ?? DASH;
            return (
              <span
                key={`${r.id}-${col}`}
                className="anh__x anx-hov"
                data-t={heat}
                style={idx(ri * peers.columns.length + ci)}
              >
                {cell.text}
                <Bubble
                  title={`${r.name} · ${col}`}
                  rows={[
                    { label: 'Команда', value: cell.text },
                    { label: MEAN, value: cell.mean ?? DASH },
                  ]}
                  note={HEAT_NOTE[heat]}
                />
              </span>
            );
          }),
        ])}
      </div>
      <div className="anh-leg">
        <small>хуже среднего</small>
        <span data-t="r2" />
        <span data-t="r1" />
        <span data-t="n" />
        <span data-t="g1" />
        <span data-t="g2" />
        <small>лучше среднего</small>
      </div>
    </Card>
  );
};
