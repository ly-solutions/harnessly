// The pieces of «Обзор» in the board's markup: head tiles, cards, «Требует внимания», the donut, the efficiency and
// subscription bars and the lead's list of people. Every width and angle comes from calc.ts, every text from fmt.ts.
import { type CSSProperties, type ReactNode, useState } from 'react';

import { orgErrorText } from '../../../org/api/errors';
import { useOrg } from '../../../org/context';
import type { OverviewData, Signal, SnoozeFor } from '../../../org/api/overview';
import { navigate } from '../../../lib/router';
import { goSignal } from '../../go';
import { Count } from '../../live';
import { Btn, Icon } from '../../ui';
import { barRects, stripParts } from './calc';
import { accountsLine, activeLine, spendLine, tasksLine, tileLabels } from './fmt';
import type { OverviewPeriod } from '../../../org/api/overview';

/** The colours of the series, the board's: the people of no team are always the quiet grey. */
export const TEAM_COLORS = [
  '#8968f4',
  '#25a897',
  '#c8830b',
  '#3b82f6',
  '#e5484d',
  '#24ae56',
  '#d6409f',
] as const;
export const NO_TEAM_COLOR = '#7c7c86';
const TONE = {
  spend: '#8968f4',
  active: '#25a897',
  tasks: '#24ae56',
  subs: '#c8830b',
  bars: '#3b82f6',
} as const;

export const css = (v: Record<string, string | number>): CSSProperties => v as CSSProperties;

// ── Frame ───────────────────────────────────────────────────────────────────────────────────────────────────────────

/** A card of the board: the heading with its description and actions, the body below. */
export const Card = ({
  label,
  title,
  description,
  actions,
  className,
  children,
}: {
  /** The accessible name of the region. */
  label: string;
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  className: string;
  children: ReactNode;
}) => (
  <div className={`t-card viz-card dash-tile ${className}`} role="region" aria-label={label}>
    <header className="viz-card__header">
      <div className="viz-card__heading">
        <div className="viz-card__title-row">
          <h3 className="viz-card__title">{title}</h3>
        </div>
        {description != null && <p className="viz-card__description">{description}</p>}
      </div>
      {actions != null && <div className="viz-card__actions">{actions}</div>}
    </header>
    <div className="viz-card__body">{children}</div>
  </div>
);

// ── Head tiles ──────────────────────────────────────────────────────────────────────────────────────────────────────

/** The last days as bars; the last bar is today and is drawn stronger. */
export const Bars = ({ values }: { values: readonly number[] }) => (
  <svg className="sx-bars" viewBox="0 0 100 40" preserveAspectRatio="none" aria-hidden="true">
    {barRects(values).map((r, i) => (
      <rect
        key={i}
        x={r.x.toFixed(2)}
        y={r.y.toFixed(2)}
        width={r.w.toFixed(2)}
        height={r.h.toFixed(2)}
        rx="1.2"
        data-recent={r.recent ? '' : undefined}
      />
    ))}
  </svg>
);

/** What is used and what is left, two parts of one strip. */
export const Strip = ({ used, whole, color }: { used: number; whole: number; color: string }) => {
  const p = stripParts(used, whole);
  return (
    <span className="sx-strip" aria-hidden="true">
      <span className="sx-strip__part" style={css({ '--sx-w': p.used, '--sx-c': color })} />
      <span className="sx-strip__part sx-strip__part--muted" style={css({ '--sx-w': p.rest })} />
    </span>
  );
};

export const SxTile = ({
  i,
  tone,
  icon,
  label,
  value,
  chart,
  onClick,
  member,
  hint,
}: {
  i: number;
  tone: string;
  icon: string;
  label: string;
  value: string;
  chart: ReactNode;
  onClick?: () => void;
  member?: boolean;
  /** How the number is counted; shown on hover. */
  hint?: string;
}) => {
  const body = (
    <>
      <span className="sx-tile__top">
        <span className="sx-tile__icon">
          <Icon i={icon} size="sm" />
        </span>
        {onClick && <Icon i="arrow-up-right" className="sx-tile__go" />}
      </span>
      <span className="sx-tile__chart">{chart}</span>
      <span className="sx-tile__label">{label}</span>
      <span className="sx-tile__value">
        <Count text={value} />
      </span>
    </>
  );
  const style = css({ '--sx-i': i, '--sx-tone': tone });
  return onClick ? (
    <button type="button" className="sx-tile" style={style} onClick={onClick} title={hint}>
      {body}
    </button>
  ) : (
    <div className={member ? 'sx-tile mo-tile' : 'sx-tile'} style={style} title={hint}>
      {body}
    </div>
  );
};

/** The four head tiles of an admin and a lead; each leads to the section that holds the numbers. */
export const HeadTiles = ({
  data,
  period,
  base,
  onSpend,
  onActive,
}: {
  data: OverviewData;
  period: OverviewPeriod;
  base: string;
  /** Opens the spend detail over the screen. */
  onSpend: () => void;
  /** Opens «Кто сегодня в работе» over the screen. */
  onActive: () => void;
}) => {
  const t = data.tiles;
  const names = tileLabels(t.basis ?? 'today', period);
  const go = (to: string) => () => navigate(`${base}/${to}`);
  const subs = t.subscriptions;
  return (
    <div className="sx-wrap">
      <nav className="sx-grid" aria-label={names.nav}>
        <SxTile
          i={0}
          tone={TONE.spend}
          icon="coins"
          label={names.spend}
          value={spendLine(t.spend, data.estimated)}
          chart={<Bars values={t.spend.bars} />}
          hint={`Сколько потрачено в рублях по прайс-листу провайдеров. ${names.scope}`}
          onClick={onSpend}
        />
        <SxTile
          i={1}
          tone={TONE.active}
          icon="users"
          label={names.active}
          value={activeLine(t.active.now, t.active.total)}
          chart={<Bars values={t.active.bars} />}
          hint={`Сколько людей запускали агентов. ${names.scope}`}
          onClick={onActive}
        />
        <SxTile
          i={2}
          tone={TONE.tasks}
          icon="list-checks"
          label={names.tasks}
          value={tasksLine(t.tasks.closed, t.tasks.inProgress)}
          chart={<Bars values={t.tasks.bars} />}
          hint={`Задачи агентов, дошедшие до готового MR, и те, что ещё в работе. ${names.scope}`}
          onClick={go('analytics?k=mrPerPerson')}
        />
        <SxTile
          i={3}
          tone={TONE.subs}
          icon="key-round"
          label="Подписки"
          value={accountsLine(subs.accounts, subs.worstName, subs.worstPct)}
          chart={
            subs.accounts === 0 ? (
              <span className="sx-strip sx-strip--empty" aria-hidden="true" />
            ) : (
              <Strip used={subs.worstPct} whole={100} color={TONE.subs} />
            )
          }
          hint="Подключённые подписки на агентов; в скобках самая заполненная по лимиту окна."
          onClick={go('accounts')}
        />
      </nav>
    </div>
  );
};

// ── «Требует внимания» ──────────────────────────────────────────────────────────────────────────────────────────────

const toneOfSignal = (s: Signal): 'risk' | 'warn' => (s.severity === 'critical' ? 'risk' : 'warn');

/** «Отложить»: the signal goes at once; if the hub refuses it comes back with the reason. */

export const Attention = ({ signals, base }: { signals: Signal[]; base: string }) => {
  const { api } = useOrg();
  // The ids put off here: they leave the list before the hub answers.
  const [gone, setGone] = useState<ReadonlySet<string>>(new Set());
  const [failed, setFailed] = useState<{ id: string; text: string } | null>(null);
  // The last put off, so a wrong click is taken back on the spot.
  const [last, setLast] = useState<{ s: Signal; span: SnoozeFor; busy: boolean } | null>(null);
  const shown = signals.filter((s) => !gone.has(s.id));
  const back = (id: string) =>
    setGone((g) => {
      const n = new Set(g);
      n.delete(id);
      return n;
    });
  const put = (s: Signal, span: SnoozeFor) => {
    setFailed(null);
    setGone((g) => new Set(g).add(s.id));
    setLast({ s, span, busy: false });
    api.snoozeSignal(s.id, span).catch((e: unknown) => {
      back(s.id);
      setLast((l) => (l?.s.id === s.id ? null : l));
      setFailed({ id: s.id, text: `Не удалось отложить «${s.title}»: ${orgErrorText(e)}` });
    });
  };
  const undo = () => {
    if (!last || last.busy) return;
    const { s } = last;
    setFailed(null);
    setLast({ ...last, busy: true });
    api.unsnoozeSignal(s.id).then(
      () => {
        back(s.id);
        setLast(null);
      },
      (e: unknown) => {
        setLast((l) => (l ? { ...l, busy: false } : l));
        setFailed({ id: s.id, text: `Не удалось вернуть «${s.title}»: ${orgErrorText(e)}` });
      },
    );
  };
  return (
    <div
      className="t-card viz-card dash-tile mx-attention hd-card"
      role="region"
      aria-label="Требует внимания"
    >
      <header className="viz-card__header">
        <div className="viz-card__heading">
          <div className="viz-card__title-row">
            <h3 className="viz-card__title">
              <span className="at-title">
                Требует внимания{' '}
                <span className="at-title__count" data-zero={shown.length ? undefined : ''}>
                  {shown.length}
                </span>
              </span>
            </h3>
          </div>
        </div>
      </header>
      <div className="viz-card__body">
        {last && (
          <p className="at-undo" role="status">
            <span>
              Сигнал «{last.s.title}» отложен {last.span === 'week' ? 'на неделю' : 'до завтра'}
            </span>
            <button type="button" className="at-undo__btn" disabled={last.busy} onClick={undo}>
              {last.busy ? 'Возвращаем' : 'Вернуть'}
            </button>
            <button type="button" className="at-undo__x" aria-label="Скрыть" onClick={() => setLast(null)}>
              <Icon i="x" size="sm" />
            </button>
          </p>
        )}
        {failed && (
          <p className="ov-error-line" role="alert">
            {failed.text}
          </p>
        )}
        {shown.length === 0 ? (
          <div className="hd-empty">
            <span className="hd-empty__ic">
              <Icon i="circle-check" />
            </span>
            <b>Всё в порядке</b>
            <span>Ничего не требует действий.</span>
          </div>
        ) : (
          <div className="at-grid" style={css({ '--at-cols': 1 })}>
            {shown.map((s, i) => (
              <div
                key={s.id}
                className="at-cell hd-att"
                data-tone={toneOfSignal(s)}
                style={css({ '--i': i, '--at-span': 1, '--j': 0, '--jr': 0 })}
              >
                <span className="at-cell__dot" aria-hidden="true" />
                <span className="at-cell__text">
                  <b className="at-cell__title">{s.title}</b>
                  <span className="at-cell__detail">{s.detail}</span>
                </span>
                <span className="at-cell__action hd-att__acts">
                  {s.action && (
                    <button
                      type="button"
                      className={i === 0 && s.severity === 'critical' ? 'v2-rbtn v2-rbtn--acc' : 'v2-rbtn'}
                      onClick={() => goSignal(base, s.action!)}
                    >
                      {s.action.label}
                    </button>
                  )}
                  <button
                    type="button"
                    className="v2-rbtn v2-rbtn--ghost"
                    title="Отложить до завтра"
                    aria-label="Отложить до завтра"
                    onClick={() => put(s, 'day')}
                  >
                    <Icon i="clock" size="sm" />
                  </button>
                </span>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};

// ── The donut «Расход по командам» ──────────────────────────────────────────────────────────────────────────────────

// ── «Эффективность» ─────────────────────────────────────────────────────────────────────────────────────────────────

// ── «Подписки» ──────────────────────────────────────────────────────────────────────────────────────────────────────

// ── «Расход по людям» of a lead ─────────────────────────────────────────────────────────────────────────────────────

// ── Loading and failure ─────────────────────────────────────────────────────────────────────────────────────────────

/** Where the tiles and cards will be: the shapes of the screen, so nothing jumps when the numbers arrive. */
export const Skeleton = ({ member }: { member: boolean }) => (
  <div className="ov-sk" role="status" aria-label="Загрузка">
    <div className="sx-grid">
      {[0, 1, 2, 3].map((i) => (
        <div key={i} className="ov-sk__tile" />
      ))}
    </div>
    {member ? (
      <div className="me-grid">
        <div className="ov-sk__card" />
        <div className="ov-sk__card" />
      </div>
    ) : (
      <>
        <div className="ov-sk__card ov-sk__card--short" />
        <div className="ov-sk__card" />
      </>
    )}
  </div>
);

export const LoadFailed = ({ error, retry }: { error: unknown; retry: () => void }) => (
  <div className="ov-err" role="alert">
    <b>Не загрузилось</b>
    <span>{orgErrorText(error)}</span>
    <Btn size="sm" onClick={retry}>
      Повторить
    </Btn>
  </div>
);
