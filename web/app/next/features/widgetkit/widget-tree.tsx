// The renderer of widget trees: every agent widget in Metis's feed, the chat and the side column is a
// tree of the primitives of internal/widgetcatalog/primitives.json, drawn here on the --hx-* tokens. A tree names
// only tones and sizes from lists, never a colour, a font or a pixel, so whatever an agent builds stays in the
// design system. The tree comes checked by the hub (widgetcatalog.CheckTree); an unknown node is skipped.
import '@/next/features/widgetkit/widgetkit.css';
import {
  createContext,
  useContext,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
} from 'react';
import Icon from '@/next/ui/icon';
import ArchiveList from './archive-list';
import CopyButton from '@/next/features/chat/copy-button';
import { clockTime, meetingState, parseTime, relativeTime, useWidgetClock } from './clock';
import type {
  IWArchiveProps,
  IWCalendarProps,
  IWChartProps,
  IWDiffProps,
  IWFormProps,
  IWProgressProps,
  IWTableProps,
  IWTimelineProps,
  IWWorkProps,
  IWKeysPropsItemsItem,
  IWListProps,
  IWOptionsProps,
  IWStagesProps,
  TWidgetNode,
} from './primitives.gen';
import { writeClipboard } from '@/next/core/clipboard';

export type { TWidgetNode } from './primitives.gen';

/** What a key asks the host to do. choose carries the picked options of the named options node. */
export interface IWidgetAction {
  action: 'open' | 'copy' | 'reply' | 'choose';
  label: string;
  url?: string;
  text?: string;
  choice?: string;
  picked?: string[];
}

interface IWidgetHost {
  onAction?: (action: IWidgetAction) => void | Promise<unknown>;
  readOnly: boolean;
  picks: Record<string, { selected: number[]; other: string }>;
  setPick: (id: string, value: { selected: number[]; other: string }) => void;
  options: Record<string, IWOptionsProps>;
  /** The forms of the widget and what the person typed in them, by the form's id. */
  forms: Record<string, IWFormProps>;
  values: Record<string, Record<string, string>>;
  setValue: (form: string, field: string, value: string) => void;
}

const HostContext = createContext<IWidgetHost | null>(null);

const TONE: Record<string, string | undefined> = { ok: 'good', warn: 'warn', danger: 'bad', info: 'accent' };
const tone = (t?: string) => (t ? TONE[t] : undefined);

const FILE_ICON: Record<string, string> = {
  pdf: 'file-text',
  xls: 'file-spreadsheet',
  doc: 'file-text',
  img: 'image',
  zip: 'files',
  code: 'file-code',
  other: 'files',
};

function collectOptions(node: TWidgetNode, into: Record<string, IWOptionsProps>) {
  if (node.type === 'options' && node.props?.id) into[node.props.id] = node.props;
  if ('children' in node && node.children) for (const child of node.children) collectOptions(child, into);
}

function collectForms(node: TWidgetNode, into: Record<string, IWFormProps>) {
  if (node.type === 'form' && node.props?.id) into[node.props.id] = node.props;
  if ('children' in node && node.children) for (const child of node.children) collectForms(child, into);
}

/** What a form sends: one line per field, «Поле: значение»; a toggle is «да» or «нет». */
export function formLines(form: IWFormProps, typed: Record<string, string> = {}): string[] {
  return form.fields
    .map((f) => {
      const v = typed[f.id] ?? f.value ?? '';
      if (f.kind === 'toggle') return `${f.label}: ${v === 'true' ? 'да' : 'нет'}`;
      return v.trim() ? `${f.label}: ${v.trim()}` : '';
    })
    .filter(Boolean);
}

/**
 * Draws one widget. onAction receives the keys: open is done here when the host has no handler; copy always is.
 * readOnly greys the keys out (a widget in the gallery or an old message).
 */
export function WidgetTree({
  node,
  onAction,
  readOnly = false,
}: {
  node: TWidgetNode;
  onAction?: IWidgetHost['onAction'];
  readOnly?: boolean;
}) {
  const [picks, setPicks] = useState<IWidgetHost['picks']>({});
  const [values, setValues] = useState<IWidgetHost['values']>({});
  const forms = useMemo(() => {
    const into: Record<string, IWFormProps> = {};
    collectForms(node, into);
    return into;
  }, [node]);
  const options = useMemo(() => {
    const into: Record<string, IWOptionsProps> = {};
    collectOptions(node, into);
    return into;
  }, [node]);
  const host = useMemo<IWidgetHost>(
    () => ({
      onAction,
      readOnly,
      picks,
      options,
      setPick: (id, value) => setPicks((prev) => ({ ...prev, [id]: value })),
      forms,
      values,
      setValue: (form, field, value) =>
        setValues((prev) => ({ ...prev, [form]: { ...prev[form], [field]: value } })),
    }),
    [onAction, readOnly, picks, options, forms, values],
  );
  return (
    <HostContext.Provider value={host}>
      <div className="hx-w">
        <WidgetNode node={node} />
      </div>
    </HostContext.Provider>
  );
}

function WidgetNode({ node }: { node: TWidgetNode }): ReactNode {
  switch (node.type) {
    case 'card': {
      const p = node.props ?? {};
      const head =
        p.title || p.subtitle ? (
          <header className="hx-w-card__head">
            {p.icon ? (
              <span className="hx-w-card__icon">
                <Icon name={p.icon} size="sm" />
              </span>
            ) : null}
            <span className="hx-w-card__titles">
              {p.title ? (
                p.url ? (
                  <a className="hx-w-card__title" href={p.url} target="_blank" rel="noreferrer">
                    {p.title}
                  </a>
                ) : (
                  <b className="hx-w-card__title">{p.title}</b>
                )
              ) : null}
              {p.subtitle ? <small>{p.subtitle}</small> : null}
            </span>
          </header>
        ) : null;
      return (
        <section className="hx-w-card" data-tone={tone(p.tone)}>
          {head}
          <Children nodes={node.children} />
        </section>
      );
    }
    case 'stack':
      return (
        <div className="hx-w-stack" data-gap={node.props?.gap ?? 'md'}>
          <Children nodes={node.children} />
        </div>
      );
    case 'row':
      return (
        <div
          className="hx-w-row"
          data-gap={node.props?.gap ?? 'md'}
          data-align={node.props?.align ?? 'center'}
          data-wrap={String(node.props?.wrap ?? true)}
        >
          <Children nodes={node.children} />
        </div>
      );
    case 'text': {
      const p = node.props;
      if (!p?.text) return null;
      return (
        <p
          className="hx-w-text"
          data-size={p.size ?? 'md'}
          data-tone={p.tone === 'default' ? undefined : p.tone === 'muted' ? 'muted' : tone(p.tone)}
          data-weight={p.weight}
        >
          {p.text}
        </p>
      );
    }
    case 'kv':
      return <Kv items={node.props?.items ?? []} />;
    case 'list':
      return <List {...(node.props ?? { items: [] })} />;
    case 'stages':
      return node.props ? <Stages {...node.props} /> : null;
    case 'preview': {
      const p = node.props;
      if (!p) return null;
      if (p.kind === 'none')
        return (
          <div className="hx-w-preview" data-kind="none">
            <Icon name="eye-off" size="sm" />
            {p.label ?? 'Превью нет'}
          </div>
        );
      if (p.kind === 'frame')
        return (
          <figure className="hx-w-preview" data-kind="frame">
            {p.image ? <img src={p.image} alt={p.label ?? ''} loading="lazy" /> : null}
            {p.label ? <figcaption>{p.label}</figcaption> : null}
          </figure>
        );
      return (
        <pre className="hx-w-preview" data-kind="log">
          {(p.lines ?? []).map((line, i) => (
            <div key={i} data-last={String(i === (p.lines?.length ?? 0) - 1)}>
              {line}
            </div>
          ))}
        </pre>
      );
    }
    case 'stats':
      return (
        <div className="hx-w-stats" data-n={String(node.props?.items.length ?? 0)}>
          {(node.props?.items ?? []).map((it, i) => (
            <div key={i} className="hx-w-stat">
              <b>{it.value}</b>
              <small>
                {it.label}
                {it.delta ? (
                  <span className="hx-w-delta" data-tone={tone(it.tone)}>
                    {it.delta}
                  </span>
                ) : null}
              </small>
            </div>
          ))}
        </div>
      );
    case 'bars':
      return (
        <div className="hx-w-bars">
          {(node.props?.items ?? []).map((it, i) => (
            <div key={i} className="hx-w-bar" data-tone={tone(it.tone)}>
              <span className="hx-w-bar__label">{it.label}</span>
              <span className="hx-w-bar__track">
                <i style={{ width: `${Math.max(0, Math.min(100, it.value))}%` }} />
              </span>
              <span className="hx-w-bar__text">{it.text ?? `${Math.round(it.value)}%`}</span>
            </div>
          ))}
        </div>
      );
    case 'options':
      return node.props ? <Options {...node.props} /> : null;
    case 'draft':
      return node.props ? <Draft {...node.props} /> : null;
    case 'files':
      return (
        <div className="hx-w-files">
          {(node.props?.items ?? []).map((f, i) => (
            <div key={i} className="hx-w-file">
              <span className="hx-w-file__icon" data-kind={f.kind}>
                <Icon name={FILE_ICON[f.kind] ?? 'files'} size="sm" />
              </span>
              <span className="hx-w-file__name">
                <b>{f.name}</b>
                {f.meta ? <small>{f.meta}</small> : null}
              </span>
              {f.url ? (
                <a className="hx-w-iconbtn" href={f.url} target="_blank" rel="noreferrer" title="Скачать">
                  <Icon name="download" size="sm" />
                </a>
              ) : null}
            </div>
          ))}
        </div>
      );
    case 'media':
      return <Media items={node.props?.items ?? []} />;
    case 'meeting':
      return node.props ? <Meeting {...node.props} /> : null;
    case 'agenda':
      return <Agenda items={node.props?.items ?? []} />;
    case 'steps':
      return (
        <ol className="hx-w-steps">
          {(node.props?.items ?? []).map((s, i) => (
            <li key={i} data-done={String(!!s.done)}>
              <span className="hx-w-steps__n">{s.done ? <Icon name="check" size="sm" /> : i + 1}</span>
              <span>
                {s.text}
                {s.sub ? <small>{s.sub}</small> : null}
              </span>
            </li>
          ))}
        </ol>
      );
    case 'notice': {
      const p = node.props;
      if (!p) return null;
      const icon =
        p.icon ??
        (p.tone === 'danger' || p.tone === 'warn'
          ? 'triangle-alert'
          : p.tone === 'ok'
            ? 'circle-check'
            : 'circle-alert');
      return (
        <div
          className="hx-w-notice"
          data-tone={tone(p.tone)}
          role={p.tone === 'danger' ? 'alert' : undefined}
        >
          <Icon name={icon} size="sm" />
          <span>{p.text}</span>
        </div>
      );
    }
    case 'silence':
      return node.props ? <Silence {...node.props} /> : null;
    case 'keys':
      return <Keys items={node.props?.items ?? []} />;
    case 'chart':
      return node.props ? <Chart {...node.props} /> : null;
    case 'route': {
      const p = node.props;
      if (!p) return null;
      return (
        <div className="hx-w-route">
          <span className="hx-w-route__pt">
            <b>{p.from}</b>
            <small>{[p.depart, p.fromName].filter(Boolean).join(' · ')}</small>
          </span>
          <span className="hx-w-route__line">
            <i />
            {p.duration ? <small>{p.duration}</small> : null}
          </span>
          <span className="hx-w-route__pt" data-end="true">
            <b>{p.to}</b>
            <small>{[p.arrive, p.toName].filter(Boolean).join(' · ')}</small>
          </span>
          {p.note ? <small className="hx-w-route__note">{p.note}</small> : null}
        </div>
      );
    }
    case 'table':
      return node.props ? <Table {...node.props} /> : null;
    case 'progress':
      return node.props ? <Progress {...node.props} /> : null;
    case 'diff':
      return node.props ? <Diff {...node.props} /> : null;
    case 'timeline':
      return node.props ? <Timeline {...node.props} /> : null;
    case 'form':
      return node.props ? <Form {...node.props} /> : null;
    case 'calendar':
      return node.props ? <Calendar {...node.props} /> : null;
    case 'work':
      return node.props ? <Work {...node.props} /> : null;
    case 'archive':
      return node.props ? <Archive {...node.props} /> : null;
    case 'divider':
      return <hr className="hx-w-divider" />;
    default:
      return null;
  }
}

// Anew for another list of chats: what was ticked and put away belongs to the list before.
function Archive(props: IWArchiveProps) {
  const host = useContext(HostContext);
  return (
    <ArchiveList
      key={props.items.map((item) => item.chat).join()}
      {...props}
      readOnly={host?.readOnly ?? false}
    />
  );
}

function Children({ nodes }: { nodes?: TWidgetNode[] }) {
  if (!nodes?.length) return null;
  return (
    <>
      {nodes.map((child, i) => (
        <WidgetNode key={i} node={child} />
      ))}
    </>
  );
}

function Kv({
  items,
}: {
  items: { label: string; value?: string; at?: string; icon?: string; tone?: string }[];
}) {
  const now = useWidgetClock();
  return (
    <dl className="hx-w-kv">
      {items.map((it, i) => {
        const at = parseTime(it.at);
        return (
          <div key={i}>
            <dt>
              {it.icon ? <Icon name={it.icon} size="sm" /> : null}
              {it.label}
            </dt>
            <dd data-tone={tone(it.tone)}>
              {it.value}
              {at !== null ? (
                <time dateTime={it.at} title={new Date(at).toLocaleString('ru')}>
                  {it.value ? ' · ' : ''}
                  {relativeTime(at, now)}
                </time>
              ) : null}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}

function List({ items, collapse, empty }: IWListProps) {
  const [open, setOpen] = useState(false);
  if (!items.length)
    return empty ? (
      <p className="hx-w-text" data-tone="muted">
        {empty}
      </p>
    ) : null;
  const limit = collapse && items.length > collapse + 1 && !open ? collapse : items.length;
  const shown = items.slice(0, limit);
  return (
    <div className="hx-w-list">
      {shown.map((it, i) => {
        const body = (
          <>
            {it.icon ? (
              <span className="hx-w-list__icon">
                <Icon name={it.icon} size="sm" />
              </span>
            ) : null}
            <span className="hx-w-list__main">
              <b>{it.title}</b>
              {it.sub ? <small>{it.sub}</small> : null}
            </span>
            {it.badge ? (
              <span className="hx-w-badge" data-tone={tone(it.tone)}>
                {it.badge}
              </span>
            ) : null}
            {it.meta ? <small className="hx-w-list__meta">{it.meta}</small> : null}
            {it.url ? <Icon name="chevron-right" size="sm" /> : null}
          </>
        );
        return it.url ? (
          <a key={i} className="hx-w-list__row" href={it.url} target="_blank" rel="noreferrer">
            {body}
          </a>
        ) : (
          <div key={i} className="hx-w-list__row">
            {body}
          </div>
        );
      })}
      {limit < items.length ? (
        <button type="button" className="hx-w-more" onClick={() => setOpen(true)}>
          Ещё {items.length - limit}
        </button>
      ) : null}
    </div>
  );
}

function Stages({ items, now: nowText, eta, meta }: IWStagesProps) {
  const now = useWidgetClock();
  const cur = items.findIndex((s) => s.progress < 100);
  const current = cur < 0 ? items.length - 1 : cur;
  const etaAt = parseTime(eta);
  return (
    <div className="hx-w-stages">
      {nowText || etaAt !== null ? (
        <div className="hx-w-stages__now">
          {cur >= 0 ? <i className="hx-w-pulse" /> : <Icon name="check" size="sm" />}
          <b>{items[current]?.label}</b>
          {nowText ? <span>{nowText}</span> : null}
          {etaAt !== null && cur >= 0 ? (
            <time className="hx-w-stages__eta" dateTime={eta}>
              {etaAt > now ? `готово ${relativeTime(etaAt, now)}` : `ожидалось в ${clockTime(etaAt, now)}`}
            </time>
          ) : null}
        </div>
      ) : null}
      <ol className="hx-w-stages__track">
        {items.map((s, i) => {
          const state = s.progress >= 100 ? 'done' : i === current ? 'current' : 'next';
          return (
            <li key={i} data-state={state} style={{ flexGrow: s.weight ?? 1 }}>
              <span className="hx-w-stages__bar">
                <i style={{ width: `${Math.max(0, Math.min(100, s.progress))}%` }} />
              </span>
              <span className="hx-w-stages__label">{s.label}</span>
            </li>
          );
        })}
      </ol>
      {meta?.length ? (
        <div className="hx-w-stages__meta">
          {meta.map((m, i) => (
            <span key={i}>
              {m.icon ? <Icon name={m.icon} size="sm" /> : null}
              {m.text}
            </span>
          ))}
        </div>
      ) : null}
    </div>
  );
}

function Options({ id, mode = 'single', options, selected, other }: IWOptionsProps) {
  const host = useContext(HostContext);
  const pick = host?.picks[id] ?? { selected: selected ?? [], other: '' };
  const toggle = (i: number) => {
    if (!host || host.readOnly) return;
    const next =
      mode === 'multi'
        ? pick.selected.includes(i)
          ? pick.selected.filter((x) => x !== i)
          : [...pick.selected, i]
        : [i];
    host.setPick(id, { ...pick, selected: next });
  };
  return (
    <div className="hx-w-options" role={mode === 'multi' ? 'group' : 'radiogroup'}>
      {options.map((o, i) => (
        <button
          key={i}
          type="button"
          className="hx-w-option"
          role={mode === 'multi' ? 'checkbox' : 'radio'}
          aria-checked={pick.selected.includes(i)}
          data-mode={mode}
          disabled={host?.readOnly}
          onClick={() => toggle(i)}
        >
          <span className="hx-w-option__mark">
            {mode === 'multi' ? <Icon name="check" size="sm" /> : null}
          </span>
          <span className="hx-w-option__text">
            <b>
              {o.label}
              {o.recommended ? <span className="hx-w-rec">советую</span> : null}
            </b>
            {o.sub ? <small>{o.sub}</small> : null}
          </span>
        </button>
      ))}
      {other ? (
        <input
          className="hx-w-option__other"
          placeholder={other}
          value={pick.other}
          disabled={host?.readOnly}
          onChange={(e) =>
            host?.setPick(id, { selected: mode === 'multi' ? pick.selected : [], other: e.target.value })
          }
        />
      ) : null}
    </div>
  );
}

/** A text field as tall as its text: the whole draft is on the screen, with no scrollbar and no resize corner. */
export function GrowText(props: ComponentProps<'textarea'>) {
  const field = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const el = field.current;
    if (!el) return;
    const fit = () => {
      el.style.height = 'auto';
      el.style.height = `${el.scrollHeight}px`;
    };
    fit();
    if (typeof ResizeObserver === 'undefined') return;
    // The lines wrap anew when the width changes (a phone turned, a pane opened); the height it sets itself is no news.
    let width = el.clientWidth;
    const seen = new ResizeObserver(() => {
      if (el.clientWidth === width) return;
      width = el.clientWidth;
      fit();
    });
    seen.observe(el);
    return () => seen.disconnect();
  }, [props.value]);
  return <textarea ref={field} {...props} />;
}

function Draft({
  text,
  recipient,
  editable,
  copy = true,
}: {
  text: string;
  recipient?: string;
  editable?: boolean;
  copy?: boolean;
}) {
  const host = useContext(HostContext);
  const [value, setValue] = useState(text);
  return (
    <div className="hx-w-draft">
      {recipient || copy ? (
        <div className="hx-w-draft__head">
          <small>{recipient ? `Кому: ${recipient}` : 'Текст'}</small>
          {copy ? <CopyButton text={value} /> : null}
        </div>
      ) : null}
      {editable && !host?.readOnly ? (
        <GrowText
          className="hx-w-draft__text"
          aria-label="Текст черновика"
          value={value}
          rows={2}
          onChange={(e) => setValue(e.target.value)}
        />
      ) : (
        <p className="hx-w-draft__text">{value}</p>
      )}
    </div>
  );
}

function Meeting(p: {
  title: string;
  start: string;
  end: string;
  place?: string;
  placeIcon?: string;
  url?: string;
  people?: { name: string; initials?: string; status?: string }[];
  note?: string;
}) {
  const now = useWidgetClock();
  const start = parseTime(p.start) ?? now;
  const end = parseTime(p.end) ?? start;
  const state = meetingState(start, end, now);
  return (
    <div className="hx-w-meeting" data-phase={state.phase}>
      <div className="hx-w-meeting__when">
        <b>{clockTime(start, now)}</b>
        <span>– {new Date(end).toLocaleTimeString('ru', { hour: '2-digit', minute: '2-digit' })}</span>
        <small>
          {state.phase === 'live' ? <i className="hx-w-pulse" /> : null}
          {state.label}
        </small>
      </div>
      <div className="hx-w-meeting__body">
        {p.url ? (
          <a className="hx-w-meeting__title" href={p.url} target="_blank" rel="noreferrer">
            {p.title}
          </a>
        ) : (
          <b className="hx-w-meeting__title">{p.title}</b>
        )}
        {p.place ? (
          <span className="hx-w-meeting__place">
            <Icon name={p.placeIcon ?? 'camera'} size="sm" />
            {p.place}
          </span>
        ) : null}
        {p.people?.length ? (
          <span className="hx-w-meeting__people">
            {p.people.map((m, i) => (
              <span key={i} className="hx-w-avatar" data-status={m.status ?? 'unknown'} title={m.name}>
                {m.initials ?? m.name.slice(0, 1)}
              </span>
            ))}
            {p.note ? <small>{p.note}</small> : null}
          </span>
        ) : null}
      </div>
    </div>
  );
}

type TAgendaItem = {
  start?: string;
  end?: string;
  title: string;
  status?: string;
  note?: string;
  tone?: string;
};

/** An item's status: the one given, else by the clock — past, now or next (time is live, never a string). */
export function agendaStatus(it: TAgendaItem, now: number, nextStart: number | null): string {
  if (it.status) return it.status;
  const start = parseTime(it.start);
  if (start === null) return '';
  const end = parseTime(it.end) ?? nextStart ?? start + 30 * 60_000;
  if (now >= end) return 'done';
  if (now >= start) return 'now';
  return 'next';
}

function Agenda({ items }: { items: TAgendaItem[] }) {
  const now = useWidgetClock();
  return (
    <ol className="hx-w-agenda">
      {items.map((it, i) => {
        const at = parseTime(it.start);
        const status = agendaStatus(it, now, parseTime(items[i + 1]?.start));
        return (
          <li key={i} data-status={status} data-tone={it.tone ?? ''}>
            <span className="hx-w-agenda__time">{at !== null ? clockTime(at, now) : ''}</span>
            <span className="hx-w-agenda__bar" />
            <span>
              {it.title}
              {it.note ? <small>{it.note}</small> : null}
            </span>
          </li>
        );
      })}
    </ol>
  );
}

type TMediaItem = { image?: string; label?: string; video?: boolean; url?: string };

/** A grid of pictures and clips; a press opens the viewer over the page, a clip plays in it. */
function Media({ items }: { items: TMediaItem[] }) {
  const [open, setOpen] = useState<number | null>(null);
  const shown = open !== null ? items[open] : null;
  return (
    <>
      <div className="hx-w-media" data-n={String(Math.min(items.length, 4))}>
        {items.map((m, i) => (
          <button
            key={i}
            type="button"
            className="hx-w-media__cell"
            aria-label={m.label || (m.video ? 'Открыть видео' : 'Открыть картинку')}
            onClick={() => setOpen(i)}
          >
            {m.image ? (
              <img src={m.image} alt="" loading="lazy" referrerPolicy="no-referrer" />
            ) : (
              <span className="hx-w-media__blank" />
            )}
            {m.video ? (
              <span className="hx-w-media__play">
                <Icon name="play" size="sm" />
              </span>
            ) : null}
            {m.label ? <span className="hx-w-media__label">{m.label}</span> : null}
          </button>
        ))}
      </div>
      {shown ? (
        <div
          className="hx-w-viewer"
          role="dialog"
          aria-modal="true"
          aria-label={shown.label || 'Просмотр'}
          onClick={(e) => e.target === e.currentTarget && setOpen(null)}
          onKeyDown={(e) => e.key === 'Escape' && setOpen(null)}
        >
          <button
            type="button"
            className="hx-w-viewer__close"
            autoFocus
            aria-label="Закрыть просмотр"
            onClick={() => setOpen(null)}
          >
            <Icon name="x" size="sm" />
          </button>
          {shown.video ? (
            <video src={shown.url} poster={shown.image} controls autoPlay playsInline />
          ) : (
            <img src={shown.url || shown.image} alt={shown.label ?? ''} referrerPolicy="no-referrer" />
          )}
        </div>
      ) : null}
    </>
  );
}

function Silence({ text, at, icon }: { text: string; at?: string; icon?: string }) {
  const now = useWidgetClock();
  const when = parseTime(at);
  return (
    <div className="hx-w-silence">
      <Icon name={icon ?? 'clock'} size="sm" />
      <span>
        {text}
        {when !== null ? (
          <time dateTime={at}> ({when > now ? relativeTime(when, now) : 'уже сделано'})</time>
        ) : null}
      </span>
    </div>
  );
}

function Keys({ items: all }: { items: IWKeysPropsItemsItem[] }) {
  const host = useContext(HostContext);
  const [busy, setBusy] = useState<number | null>(null);
  const now = useWidgetClock();
  // A key with until (join, «опоздаю») goes away by itself once its time is over.
  const items = all.filter((k) => {
    const until = parseTime(k.until);
    return until === null || now < until;
  });
  if (!items.length) return null;
  const press = (key: IWKeysPropsItemsItem, i: number) => {
    if (!host || host.readOnly) return;
    if (key.action === 'copy' && key.text) {
      void writeClipboard(key.text);
      return;
    }
    const action: IWidgetAction = {
      action: key.action,
      label: key.label,
      url: key.url,
      text: key.text,
      choice: key.choice,
    };
    if (key.action === 'choose' && key.choice && host.forms[key.choice]) {
      action.picked = formLines(host.forms[key.choice], host.values[key.choice]);
    } else if (key.action === 'choose' && key.choice) {
      const opts = host.options[key.choice];
      const pick = host.picks[key.choice] ?? { selected: opts?.selected ?? [], other: '' };
      action.picked = [...pick.selected.map((n) => opts?.options[n]?.label ?? ''), pick.other].filter(
        Boolean,
      );
    }
    if (!host.onAction) {
      if (key.action === 'open' && key.url) window.open(key.url, '_blank', 'noopener');
      return;
    }
    setBusy(i);
    void Promise.resolve(host.onAction(action)).finally(() => setBusy(null));
  };
  return (
    <div className="hx-w-keys">
      {items.map((k, i) =>
        k.action === 'open' && k.url && !host?.onAction ? (
          <a
            key={i}
            className="hx-w-key"
            data-primary={String(!!k.primary)}
            href={k.url}
            target="_blank"
            rel="noreferrer"
          >
            {k.icon ? <Icon name={k.icon} size="sm" /> : null}
            {k.label}
          </a>
        ) : (
          <button
            key={i}
            type="button"
            className="hx-w-key"
            data-primary={String(!!k.primary)}
            disabled={host?.readOnly || busy !== null}
            aria-busy={busy === i}
            onClick={() => press(k, i)}
          >
            {k.icon ? <Icon name={k.icon} size="sm" /> : null}
            {k.label}
          </button>
        ),
      )}
    </div>
  );
}

/** «Ещё N» under a long list: shows the rest. */
function useCollapse<T>(items: T[], collapse?: number) {
  const [open, setOpen] = useState(false);
  const limit = collapse && items.length > collapse + 1 && !open ? collapse : items.length;
  const more =
    limit < items.length ? (
      <button type="button" className="hx-w-more" onClick={() => setOpen(true)}>
        Ещё {items.length - limit}
      </button>
    ) : null;
  return { shown: items.slice(0, limit), more };
}

function Table({ columns, rows, highlight, collapse, caption }: IWTableProps) {
  const { shown, more } = useCollapse(rows, collapse);
  return (
    <div className="hx-w-table">
      <div className="hx-w-table__scroll">
        <table>
          {caption ? <caption>{caption}</caption> : null}
          {columns.some((c) => c.label) ? (
            <thead>
              <tr>
                {columns.map((c, i) => (
                  <th key={i} data-align={c.align ?? 'start'} data-hl={String(i === highlight)}>
                    {c.label ?? ''}
                  </th>
                ))}
              </tr>
            </thead>
          ) : null}
          <tbody>
            {shown.map((r, i) => (
              <tr key={i}>
                {r.map((cell, j) => (
                  <td key={j} data-align={columns[j]?.align ?? 'start'} data-hl={String(j === highlight)}>
                    {cell}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {more}
    </div>
  );
}

const PROGRESS_ICON: Record<string, string> = {
  queued: 'circle-dashed',
  running: 'loader-circle',
  done: 'circle-check',
  failed: 'circle-x',
  skipped: 'ban',
};

function Progress({ items, collapse }: IWProgressProps) {
  const now = useWidgetClock();
  const { shown, more } = useCollapse(items, collapse);
  return (
    <div className="hx-w-progress">
      {shown.map((it, i) => {
        const eta = parseTime(it.eta);
        const body = (
          <>
            <span className="hx-w-progress__icon">
              <Icon name={PROGRESS_ICON[it.state] ?? 'circle'} size="sm" />
            </span>
            <span className="hx-w-progress__main">
              <b>{it.label}</b>
              {it.sub ? <small>{it.sub}</small> : null}
              {it.state === 'running' && it.progress !== undefined ? (
                <span className="hx-w-bar__track">
                  <i style={{ width: `${Math.max(0, Math.min(100, it.progress))}%` }} />
                </span>
              ) : null}
            </span>
            <small className="hx-w-progress__meta">
              {it.state === 'running'
                ? [
                    it.progress !== undefined ? `${it.progress}%` : '',
                    eta !== null && eta > now ? relativeTime(eta, now) : '',
                  ]
                    .filter(Boolean)
                    .join(' · ')
                : ''}
            </small>
          </>
        );
        return it.url ? (
          <a
            key={i}
            className="hx-w-progress__row"
            data-state={it.state}
            href={it.url}
            target="_blank"
            rel="noreferrer"
          >
            {body}
          </a>
        ) : (
          <div key={i} className="hx-w-progress__row" data-state={it.state}>
            {body}
          </div>
        );
      })}
      {more}
    </div>
  );
}

const DIFF_MARK: Record<string, string> = { add: '+', del: '−', ctx: ' ', hunk: '' };

function Diff({ file, added, removed, lines, collapse, url }: IWDiffProps) {
  const { shown, more } = useCollapse(lines, collapse);
  return (
    <div className="hx-w-diff">
      {file || added !== undefined || removed !== undefined ? (
        <div className="hx-w-diff__head">
          {url ? (
            <a href={url} target="_blank" rel="noreferrer">
              {file}
            </a>
          ) : (
            <span>{file}</span>
          )}
          {added !== undefined ? <b data-kind="add">+{added}</b> : null}
          {removed !== undefined ? <b data-kind="del">−{removed}</b> : null}
        </div>
      ) : null}
      <pre className="hx-w-diff__body">
        {shown.map((l, i) => (
          <span key={i} className="hx-w-diff__line" data-kind={l.kind}>
            <i aria-hidden="true">{DIFF_MARK[l.kind]}</i>
            {l.text}
            {'\n'}
          </span>
        ))}
      </pre>
      {more}
    </div>
  );
}

function Timeline({ items, collapse }: IWTimelineProps) {
  const now = useWidgetClock();
  const { shown, more } = useCollapse(items, collapse);
  return (
    <div className="hx-w-timeline">
      <ol>
        {shown.map((it, i) => {
          const at = parseTime(it.at);
          const title = it.url ? (
            <a href={it.url} target="_blank" rel="noreferrer">
              {it.title}
            </a>
          ) : (
            <b>{it.title}</b>
          );
          return (
            <li key={i} data-tone={tone(it.tone)}>
              <span className="hx-w-timeline__dot">{it.icon ? <Icon name={it.icon} size="sm" /> : null}</span>
              <span className="hx-w-timeline__main">
                {title}
                {it.sub ? <small>{it.sub}</small> : null}
              </span>
              {at !== null ? (
                <time className="hx-w-timeline__at" dateTime={it.at} title={relativeTime(at, now)}>
                  {/* Within the hour «5 мин назад»; older events keep their own time, or they all read «14 ч назад». */}
                  {Math.abs(now - at) < 3_600_000 ? relativeTime(at, now) : clockTime(at, now)}
                </time>
              ) : null}
            </li>
          );
        })}
      </ol>
      {more}
    </div>
  );
}

function Form({ id, fields }: IWFormProps) {
  const host = useContext(HostContext);
  const typed = host?.values[id] ?? {};
  const set = (field: string, v: string) => host?.setValue(id, field, v);
  const off = !host || host.readOnly;
  return (
    <div className="hx-w-form">
      {fields.map((f) => {
        const v = typed[f.id] ?? f.value ?? '';
        const fid = `hx-w-form-${id}-${f.id}`;
        if (f.kind === 'toggle')
          return (
            <label key={f.id} className="hx-w-form__toggle">
              <input
                type="checkbox"
                disabled={off}
                checked={v === 'true'}
                onChange={(e) => set(f.id, String(e.target.checked))}
              />
              <span>{f.label}</span>
            </label>
          );
        let control: ReactNode;
        if (f.kind === 'long')
          control = (
            <textarea
              id={fid}
              rows={3}
              disabled={off}
              value={v}
              placeholder={f.placeholder}
              onChange={(e) => set(f.id, e.target.value)}
            />
          );
        else if (f.kind === 'select')
          control = (
            <select id={fid} disabled={off} value={v} onChange={(e) => set(f.id, e.target.value)}>
              {v === '' ? <option value="">—</option> : null}
              {(f.options ?? []).map((o) => (
                <option key={o} value={o}>
                  {o}
                </option>
              ))}
            </select>
          );
        else
          control = (
            <input
              id={fid}
              type={f.kind === 'number' ? 'number' : f.kind === 'date' ? 'date' : 'text'}
              disabled={off}
              value={v}
              placeholder={f.placeholder}
              onChange={(e) => set(f.id, e.target.value)}
            />
          );
        return (
          <div key={f.id} className="hx-w-form__field">
            <label htmlFor={fid}>
              {f.label}
              {f.required ? <i aria-hidden="true"> *</i> : null}
            </label>
            {control}
          </div>
        );
      })}
    </div>
  );
}

const WEEKDAYS_MON = ['пн', 'вт', 'ср', 'чт', 'пт', 'сб', 'вс'];

/** The days of the month as a grid of weeks; null is a cell of another month. */
export function monthGrid(month: string, weekStart: 'mon' | 'sun' = 'mon'): (number | null)[] {
  const [y, m] = month.split('-').map(Number);
  const first = new Date(Date.UTC(y, m - 1, 1)).getUTCDay();
  const days = new Date(Date.UTC(y, m, 0)).getUTCDate();
  const lead = weekStart === 'mon' ? (first + 6) % 7 : first;
  const cells: (number | null)[] = Array.from({ length: lead }, () => null);
  for (let d = 1; d <= days; d++) cells.push(d);
  while (cells.length % 7) cells.push(null);
  return cells;
}

function Calendar({ month, days = [], weekStart = 'mon' }: IWCalendarProps) {
  const now = useWidgetClock();
  const today = new Date(now);
  const todayKey = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}-${String(today.getDate()).padStart(2, '0')}`;
  const marks = new Map(days.map((d) => [d.date, d]));
  const head = weekStart === 'mon' ? WEEKDAYS_MON : [WEEKDAYS_MON[6], ...WEEKDAYS_MON.slice(0, 6)];
  const [y, m] = month.split('-').map(Number);
  const title = `${new Intl.DateTimeFormat('ru-RU', { month: 'long' }).format(new Date(y, m - 1, 1))} ${y}`;
  return (
    <div className="hx-w-cal">
      <b className="hx-w-cal__title">{title}</b>
      <div className="hx-w-cal__grid" role="grid">
        {head.map((d) => (
          <small key={d} className="hx-w-cal__wd">
            {d}
          </small>
        ))}
        {monthGrid(month, weekStart).map((d, i) => {
          if (d === null) return <span key={i} />;
          const key = `${month}-${String(d).padStart(2, '0')}`;
          const mark = marks.get(key);
          return (
            <span
              key={i}
              className="hx-w-cal__day"
              data-today={String(key === todayKey)}
              data-mark={String(!!mark)}
              data-tone={mark ? (tone(mark.tone) ?? 'accent') : undefined}
              title={mark?.label}
            >
              {d}
            </span>
          );
        })}
      </div>
      {days.some((d) => d.label) ? (
        <ul className="hx-w-cal__marks">
          {days
            .filter((d) => d.label)
            .map((d) => (
              <li key={d.date} data-tone={tone(d.tone) ?? 'accent'}>
                <i aria-hidden="true" />
                <small>{Number(d.date.slice(8))}</small>
                <span>{d.label}</span>
              </li>
            ))}
        </ul>
      ) : null}
    </div>
  );
}

/** «14 мин», «1 ч 5 мин»: how long the runner works or worked. */
export function spanText(ms: number): string {
  const min = Math.max(1, Math.round(ms / 60_000));
  if (min < 60) return `${min} мин`;
  const h = Math.floor(min / 60);
  return min % 60 ? `${h} ч ${min % 60} мин` : `${h} ч`;
}

const AREA: Record<string, string> = { work: 'Работа', life: 'Жизнь' };

/**
 * What a runner that took work does now (the board «Дот — тихий (пузыри)», wk1/wk2): the step in words and
 * its last action, how long it goes; a bar and the list of the plan around the step; where the work came from and
 * who does it. Done or failed, the same place shows the result.
 */
function Work(p: IWWorkProps) {
  const now = useWidgetClock();
  const steps = p.steps ?? [];
  const over = p.state === 'done' || p.state === 'failed' || p.state === 'stopped';
  let cur = steps.findIndex((s) => s.state === 'now');
  if (cur < 0 && !over) cur = steps.findIndex((s) => s.state === 'next');
  if (over) cur = steps.length;
  const started = parseTime(p.started);
  const ended = parseTime(p.ended);
  const span = started !== null ? spanText((over && ended !== null ? ended : now) - started) : '';
  const head = over
    ? (p.result ??
      (p.state === 'failed' ? 'Не получилось' : p.state === 'stopped' ? 'Остановлено' : 'Готово'))
    : (p.now ?? steps[cur]?.text ?? 'Работаю');
  const first = Math.max(0, cur - 2);
  const last = Math.min(steps.length - 1, cur + 2);
  const shown = steps.map((s, k) => ({ s, k })).filter((r) => r.k >= first && r.k <= last);
  const stateOf = (k: number) => (over || k < cur ? 'done' : k === cur ? 'cur' : 'next');
  return (
    <div className="hx-w-work" data-state={p.state}>
      <div className="hx-w-work__top">
        {over ? (
          <Icon
            name={p.state === 'done' ? 'circle-check' : p.state === 'failed' ? 'circle-x' : 'ban'}
            size="sm"
          />
        ) : (
          <span className="hx-w-work__spin" aria-label="работает" />
        )}
        <span className="hx-w-work__now">
          <b>{head}</b>
          {!over && p.action ? (
            <span key={p.action} className="hx-w-work__act">
              {p.action}
            </span>
          ) : null}
        </span>
        {span ? <span className="hx-w-work__t">{over ? `за ${span}` : span}</span> : null}
      </div>
      {steps.length > 1 ? (
        <div className="hx-w-work__bar" aria-hidden="true">
          {steps.map((_, k) => (
            <i key={k} data-st={stateOf(k)} />
          ))}
        </div>
      ) : null}
      {steps.length > 0 && !over ? (
        <div className="hx-w-work__plan">
          {first > 0 ? (
            <div className="hx-w-work__row" data-st="done">
              <Icon name="check" size="sm" />
              <span>Ещё {first} сделано</span>
            </div>
          ) : null}
          {shown.map(({ s, k }) => (
            <div key={k} className="hx-w-work__row" data-st={stateOf(k)}>
              {k < cur ? (
                <Icon name="check" size="sm" />
              ) : (
                <span className={k === cur ? 'hx-w-work__dot' : 'hx-w-work__o'} />
              )}
              <span>{s.text}</span>
            </div>
          ))}
          {last < steps.length - 1 ? (
            <div className="hx-w-work__row" data-st="next">
              <span className="hx-w-work__o" />
              <span>ещё {steps.length - 1 - last}</span>
            </div>
          ) : null}
        </div>
      ) : null}
      {p.source ? (
        <div className="hx-w-work__src">
          <Icon name="corner-down-right" size="sm" />
          <span>{p.source}</span>
        </div>
      ) : null}
      {p.area || p.runner || p.task || p.until ? (
        <div className="hx-w-work__foot">
          {p.area ? (
            <span className="hx-w-work__area" data-a={p.area}>
              {AREA[p.area]}
            </span>
          ) : null}
          {p.runner ? (
            <span>
              <Icon name="cpu" size="sm" />
              {p.runner}
            </span>
          ) : null}
          {p.task ? (
            <span>
              <Icon name="list-checks" size="sm" />
              {p.task}
            </span>
          ) : null}
          {p.until && !over ? <span className="hx-w-work__until">{p.until}</span> : null}
        </div>
      ) : null}
    </div>
  );
}

const W = 600;
const H = 132;
const PAD = 8;

function Chart(c: IWChartProps) {
  const now = useWidgetClock();
  const [hover, setHover] = useState<number | null>(null);
  const v = c.points;
  const n = v.length;
  if (n < 2) return null;
  const band = c.band?.length === 2 ? (c.band as [number, number]) : null;
  const lo = Math.min(...v, band?.[0] ?? Infinity, c.threshold ?? Infinity);
  const hi = Math.max(...v, band?.[1] ?? -Infinity, c.threshold ?? -Infinity);
  const span = hi - lo || 1;
  const X = (i: number) => (i / (n - 1)) * W;
  const Y = (y: number) => PAD + (1 - (y - lo) / span) * (H - PAD * 2);
  const pct = (i: number) => `${(i / (n - 1)) * 100}%`;
  const path = (from: number) =>
    v
      .slice(from)
      .map((y, k) => `${k ? 'L' : 'M'}${X(from + k).toFixed(1)} ${Y(y).toFixed(1)}`)
      .join(' ');
  const out = (y: number) =>
    band ? y < band[0] || y > band[1] : c.threshold !== undefined && y > c.threshold;
  const firstBad = v.findIndex(out);
  const label = (i: number) => {
    const at = parseTime(c.times?.[i]);
    if (at !== null) return clockTime(at, now);
    return c.labels?.[i] ?? '';
  };
  const shown = hover ?? n - 1;
  const fmt = (y: number) => `${Number.isInteger(y) ? y : y.toFixed(1)}${c.unit ? ` ${c.unit}` : ''}`;
  const every = Math.max(1, Math.ceil(n / 5));
  const ticks = v.map((_, i) => i).filter((i) => i % every === 0 || i === n - 1);
  return (
    <div className="hx-w-chart">
      <div className="hx-w-chart__head">
        <div>
          {c.title ? <div className="hx-w-chart__title">{c.title}</div> : null}
          <div className="hx-w-chart__value">
            <b>{hover === null && c.value ? c.value : fmt(v[shown]!)}</b>
            <span>{hover === null ? 'сейчас' : label(hover) ? `в ${label(hover)}` : ''}</span>
          </div>
        </div>
        {c.delta ? (
          <span className="hx-w-delta" data-tone={tone(c.tone)}>
            {c.delta}
          </span>
        ) : null}
      </div>
      <div
        className="hx-w-chart__plot"
        onMouseMove={(ev) => {
          const r = ev.currentTarget.getBoundingClientRect();
          setHover(Math.max(0, Math.min(n - 1, Math.round(((ev.clientX - r.left) / r.width) * (n - 1)))));
        }}
        onMouseLeave={() => setHover(null)}
      >
        <svg width="100%" height={H} viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" aria-hidden="true">
          {band ? (
            <rect
              x={0}
              y={Y(band[1])}
              width={W}
              height={Y(band[0]) - Y(band[1])}
              className="hx-w-chart__band"
            />
          ) : null}
          {c.threshold !== undefined ? (
            <line
              x1={0}
              x2={W}
              y1={Y(c.threshold)}
              y2={Y(c.threshold)}
              className="hx-w-chart__thr"
              vectorEffect="non-scaling-stroke"
            />
          ) : null}
          {c.mark ? (
            <line
              x1={X(c.mark.index)}
              x2={X(c.mark.index)}
              y1={0}
              y2={H}
              className="hx-w-chart__mark"
              vectorEffect="non-scaling-stroke"
            />
          ) : null}
          <path d={path(0)} className="hx-w-chart__line" vectorEffect="non-scaling-stroke" />
          {firstBad >= 0 ? (
            <path
              d={path(Math.max(0, firstBad - 1))}
              className="hx-w-chart__line"
              data-bad="true"
              vectorEffect="non-scaling-stroke"
            />
          ) : null}
          {hover !== null ? (
            <line
              x1={X(hover)}
              x2={X(hover)}
              y1={0}
              y2={H}
              className="hx-w-chart__cross"
              vectorEffect="non-scaling-stroke"
            />
          ) : null}
        </svg>
        <span
          className="hx-w-chart__dot"
          data-bad={String(out(v[shown]!))}
          style={{ left: pct(shown), top: `${Y(v[shown]!)}px` }}
        />
        {band && c.bandLabel ? (
          <span className="hx-w-chart__bl" style={{ top: `${Y(band[1])}px` }}>
            {c.bandLabel}
          </span>
        ) : null}
        {c.threshold !== undefined && c.thresholdLabel ? (
          <span className="hx-w-chart__bl" data-thr="true" style={{ top: `${Y(c.threshold)}px` }}>
            {c.thresholdLabel}
          </span>
        ) : null}
        {c.mark?.label ? (
          <span className="hx-w-chart__ml" style={{ left: pct(c.mark.index) }}>
            {c.mark.label}
          </span>
        ) : null}
      </div>
      <div className="hx-w-chart__x">
        {ticks.map((i) => (
          <span key={i} style={{ left: pct(i) }}>
            {label(i)}
          </span>
        ))}
      </div>
      {c.foot ? <div className="hx-w-chart__foot">{c.foot}</div> : null}
    </div>
  );
}
