// The slides down the left of the editor (the board's .pr-strip): a numbered picture of each board, the one on screen
// ringed, and «＋ слайд», which asks the agent for a slide after the current one. In the chat's sidebar the same strip
// runs along the bottom without numbers (deck.css).
import { useDataSaver } from '@/next/core/net/data-saver';
import { useEffect, useRef, useState } from 'react';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import Tooltip from '@/next/ui/tooltip';
import { SIDE } from '@/next/ui/hover-intent';
import type { IKitLayout } from '@/next/features/designly/deck/api';
import type { IDeckBoard } from '@/next/features/designly/deck/deck-view';
import type { IDeckStepInfo, TDeckTransition } from '@/next/features/designly/deck/types';

export interface IDeckStripProps {
  boards: readonly IDeckBoard[];
  index: number;
  onGo: (index: number) => void;
  /** Currently previewed/shown step on the active slide (`null` = full slide). */
  activeStep?: number | null;
  /** Reveal steps parsed from a board's HTML; empty/undefined for slides without steps. */
  stepsOf?: (path: string) => readonly IDeckStepInfo[] | undefined;
  /** Slide-level transition (`data-transition`), if any. */
  transitionOf?: (path: string) => TDeckTransition | undefined;
  /** Jump to a specific slide and step (`null` = full final slide). */
  onGoStep?: (index: number, step: number | null) => void;
  /** The picture of a board; null while it cannot be had (the deck not read yet, nothing drawn on it). */
  thumb: (path: string) => string | null;
  /** The boards the agent is drawing now: a shimmer in place of their picture. */
  making: (path: string) => boolean;
  /** Placeholders while the agent makes the first slides (a deck with none yet); 0 for none. */
  pending: number;
  /** Absent where the agent cannot be asked. */
  onAdd?: () => void;
  /** Delete a slide (with confirmation modal). */
  onDelete?: (board: IDeckBoard) => void;
  /** Reorder slides by dragging from `fromIndex` to `toIndex`. */
  onReorder?: (fromIndex: number, toIndex: number) => void;
  /** The layouts of the installed kits: «＋ слайд» then opens a list of them (and the agent's blank slide). */
  layouts?: readonly IKitLayout[];
  onLayout?: (layout: IKitLayout) => void;
}

/** How many placeholders stand for the first slides being made. */
export const DECK_PENDING_THUMBS = 3;

/** Backoff delays (ms) when a fresh thumbnail is still rendering (503) or transiently fails. */
export const THUMB_RETRY_MS = [1000, 2000, 3000, 5000, 8000] as const;

/** Appends a retry counter to a thumbnail URL so the browser re-requests it after a 503. */
export const withThumbTry = (src: string, attempt: number): string =>
  attempt <= 0 ? src : `${src}${src.includes('?') ? '&' : '?'}try=${attempt}`;

/**
 * How many slide pictures are asked for at once. The platform's address is served over HTTP/1.1 (Teleport's app proxy),
 * so the browser has six connections to it, and a picture not drawn yet holds one for up to 20 s while the machine draws
 * it: a strip of 17 asked all together kept the slide itself, the library and every other call waiting.
 */
export const STRIP_PICTURES_AT_ONCE = 4;

/**
 * Which pictures of the strip are asked for now: every one already loaded (or failed), and the first
 * STRIP_PICTURES_AT_ONCE of the others in the strip's order. Pictures waiting on a 503 retry timer do not hold a slot
 * so the rest of the strip keeps loading instead of stalling one-by-one.
 */
export const stripTurns = (
  srcs: readonly (string | null)[],
  settled: ReadonlySet<string>,
  atOnce = STRIP_PICTURES_AT_ONCE,
  waiting?: ReadonlySet<string>,
): boolean[] => {
  let asking = 0;
  return srcs.map((src) => {
    if (src === null) return false;
    if (settled.has(src)) return true;
    if (waiting?.has(src)) return true;
    if (asking >= atOnce) return false;
    asking += 1;
    return true;
  });
};

const DeckStrip = ({
  boards,
  index,
  onGo,
  activeStep = null,
  stepsOf,
  transitionOf,
  onGoStep,
  thumb,
  making,
  pending,
  onAdd,
  onDelete,
  onReorder,
  layouts,
  onLayout,
}: IDeckStripProps) => {
  const ref = useRef<HTMLElement>(null);
  const [menu, setMenu] = useState(false);
  const [confirmDel, setConfirmDel] = useState<IDeckBoard | null>(null);
  const [dragIdx, setDragIdx] = useState<number | null>(null);
  const [dropAt, setDropAt] = useState<{ index: number; pos: 'before' | 'after' } | null>(null);
  const [settled, setSettled] = useState<ReadonlySet<string>>(() => new Set());
  const [waitingRetry, setWaitingRetry] = useState<ReadonlySet<string>>(() => new Set());
  const [loadedByPath, setLoadedByPath] = useState<Record<string, string>>({});
  const [retries, setRetries] = useState<Record<string, number>>({});
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const retryTimers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  useEffect(() => {
    const timers = retryTimers.current;
    return () => {
      for (const timer of timers.values()) clearTimeout(timer);
      timers.clear();
    };
  }, []);
  const settle = (src: string) => {
    setWaitingRetry((was) => {
      if (!was.has(src)) return was;
      const next = new Set(was);
      next.delete(src);
      return next;
    });
    setSettled((was) => (was.has(src) ? was : new Set(was).add(src)));
  };
  const scheduleRetry = (baseSrc: string) => {
    const attempt = retries[baseSrc] ?? 0;
    if (attempt >= THUMB_RETRY_MS.length) {
      settle(baseSrc);
      return false;
    }
    if (!retryTimers.current.has(baseSrc)) {
      const delay = THUMB_RETRY_MS[attempt];
      setWaitingRetry((was) => (was.has(baseSrc) ? was : new Set(was).add(baseSrc)));
      const timer = setTimeout(() => {
        retryTimers.current.delete(baseSrc);
        setWaitingRetry((was) => {
          if (!was.has(baseSrc)) return was;
          const next = new Set(was);
          next.delete(baseSrc);
          return next;
        });
        setRetries((was) => ({ ...was, [baseSrc]: (was[baseSrc] ?? 0) + 1 }));
      }, delay);
      retryTimers.current.set(baseSrc, timer);
    }
    return true;
  };
  // The slot queue must see only visible thumbnails. Native lazy images outside the
  // viewport would hold all its slots and starve a jump straight to the last slide.
  const saving = useDataSaver();
  const observe = saving && typeof IntersectionObserver !== 'undefined';
  const [visible, setVisible] = useState<ReadonlySet<string>>(() => new Set());
  const paths = JSON.stringify(boards.map((board) => board.path));
  useEffect(() => {
    const root = ref.current;
    if (!observe || !root) return;
    const observer = new IntersectionObserver(
      (entries) => {
        setVisible((previous) => {
          const next = new Set(previous);
          for (const entry of entries) {
            const path = (entry.target as HTMLElement).dataset.path!;
            if (entry.isIntersecting) next.add(path);
            else next.delete(path);
          }
          return next;
        });
      },
      { root, rootMargin: '64px' },
    );
    for (const row of root.querySelectorAll('.hx-deck-th__wrap')) observer.observe(row);
    return () => observer.disconnect();
  }, [observe, paths]);
  const srcs = boards.map((board, i) =>
    making(board.path) || (observe && i !== index && !visible.has(board.path)) ? null : thumb(board.path),
  );
  const turns = stripTurns(srcs, settled, saving ? 2 : STRIP_PICTURES_AT_ONCE, waitingRetry);
  const offered = onLayout && layouts && layouts.length > 0 ? layouts : null;
  // The slide on screen stays in view as the arrows turn the slides.
  useEffect(() => {
    ref.current
      ?.querySelector<HTMLElement>('[data-on="1"]')
      ?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }, [index]);
  return (
    <nav ref={ref} className="hx-deck__strip" aria-label={t('next.deck.strip.label')}>
      {boards.map((board, i) => {
        const busy = making(board.path);
        const baseSrc = turns[i] ? srcs[i] : null;
        const attempt = baseSrc ? (retries[baseSrc] ?? 0) : 0;
        const activeSrc = baseSrc ? withThumbTry(baseSrc, attempt) : null;
        const prevSrc = loadedByPath[board.path] ?? null;
        const showPrev = !busy && prevSrc !== null && prevSrc !== activeSrc;
        const canDelete = Boolean(onDelete && boards.length > 1);
        const canDrag = Boolean(onReorder && boards.length > 1);
        const dropPos = dropAt?.index === i ? dropAt.pos : undefined;
        const slideSteps = stepsOf?.(board.path);
        const hasSteps = Boolean(slideSteps && slideSteps.length > 0);
        const slideTr = transitionOf?.(board.path);
        const isOpen = hasSteps && Boolean(expanded[board.path]);
        return (
          <div
            key={board.path}
            className="hx-deck-th__wrap"
            data-path={board.path}
            data-dragging={dragIdx === i ? '1' : undefined}
            data-drop={dropPos}
            data-open={isOpen ? '1' : undefined}
            draggable={canDrag}
            onDragStart={(event) => {
              if (!canDrag) return;
              setDragIdx(i);
              event.dataTransfer.effectAllowed = 'move';
              event.dataTransfer.setData('text/plain', String(i));
            }}
            onDragOver={(event) => {
              if (dragIdx === null || dragIdx === i) return;
              event.preventDefault();
              event.dataTransfer.dropEffect = 'move';
              const rect = event.currentTarget.getBoundingClientRect();
              const pos = event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
              setDropAt((cur) => (cur?.index === i && cur.pos === pos ? cur : { index: i, pos }));
            }}
            onDrop={(event) => {
              event.preventDefault();
              if (dragIdx === null || !dropAt || !onReorder) return;
              let target = dropAt.index + (dropAt.pos === 'after' ? 1 : 0);
              if (dragIdx < target) target -= 1;
              if (target !== dragIdx) onReorder(dragIdx, target);
              setDragIdx(null);
              setDropAt(null);
            }}
            onDragEnd={() => {
              setDragIdx(null);
              setDropAt(null);
            }}
          >
            <div className="hx-deck-th__row">
              <button
                type="button"
                className="hx-deck-th"
                data-on={i === index ? '1' : '0'}
                aria-current={i === index ? 'true' : undefined}
                aria-label={t('next.deck.strip.slide', { n: i + 1 })}
                title={board.title}
                onClick={() => onGo(i)}
                onKeyDown={(event) => {
                  if (canDelete && (event.key === 'Delete' || event.key === 'Backspace')) {
                    event.preventDefault();
                    setConfirmDel(board);
                  }
                }}
              >
                <span>{i + 1}</span>
                <div className="hx-deck-mini" data-making={busy ? '1' : undefined}>
                  {busy && <span className="hx-sk hx-deck-mini__sk" aria-hidden="true" />}
                  {showPrev && <img src={prevSrc} alt="" draggable={false} aria-hidden="true" />}
                  {!busy && activeSrc && baseSrc && (
                    <img
                      key={activeSrc}
                      src={activeSrc}
                      alt=""
                      // Not lazy: a picture out of view would hold its turn without ever being asked for.
                      fetchPriority="low"
                      draggable={false}
                      // A picture that could not be drawn leaves the previous/slide's own colour, retrying while the fresh one renders.
                      onError={(event) => {
                        event.currentTarget.setAttribute('data-failed', '1');
                        scheduleRetry(baseSrc);
                      }}
                      onLoad={(event) => {
                        event.currentTarget.removeAttribute('data-failed');
                        const pendingTimer = retryTimers.current.get(baseSrc);
                        if (pendingTimer) {
                          clearTimeout(pendingTimer);
                          retryTimers.current.delete(baseSrc);
                        }
                        setLoadedByPath((was) =>
                          was[board.path] === activeSrc ? was : { ...was, [board.path]: activeSrc },
                        );
                        settle(baseSrc);
                      }}
                    />
                  )}
                  {(hasSteps || slideTr) && (
                    <span className="hx-deck-mini__badges" aria-hidden="true">
                      {slideTr && slideTr !== 'none' && (
                        <span className="hx-deck-mini__badge">{slideTr}</span>
                      )}
                      {hasSteps && <span className="hx-deck-mini__badge">+{slideSteps!.length}</span>}
                    </span>
                  )}
                </div>
              </button>
              {hasSteps && (
                <button
                  type="button"
                  className="hx-deck-th__fold"
                  aria-expanded={isOpen}
                  aria-label={isOpen ? 'Свернуть шаги слайда' : 'Раскрыть шаги слайда'}
                  title={isOpen ? 'Свернуть шаги' : `Показать шаги (${slideSteps!.length})`}
                  onClick={(event) => {
                    event.stopPropagation();
                    setExpanded((was) => ({ ...was, [board.path]: !was[board.path] }));
                  }}
                >
                  <Icon name={isOpen ? 'chevron-down' : 'chevron-right'} size="sm" />
                  <span>{slideSteps!.length}</span>
                </button>
              )}
              {canDelete && (
                <Tooltip label={t('next.deck.strip.delete')} side={SIDE.top}>
                  <button
                    type="button"
                    className="hx-deck-th__del"
                    aria-label={t('next.deck.strip.delete')}
                    onClick={(event) => {
                      event.stopPropagation();
                      setConfirmDel(board);
                    }}
                  >
                    <Icon name="trash-2" size="sm" />
                  </button>
                </Tooltip>
              )}
            </div>
            {isOpen && slideSteps && (
              <div className="hx-deck-steps" role="list" aria-label={`Шаги слайда ${i + 1}`}>
                <button
                  type="button"
                  role="listitem"
                  className="hx-deck-steps__item"
                  data-on={i === index && activeStep === 0 ? '1' : '0'}
                  onClick={() => (onGoStep ? onGoStep(i, 0) : onGo(i))}
                >
                  <span className="hx-deck-steps__n">0</span>
                  <span className="hx-deck-steps__lbl">База</span>
                </button>
                {slideSteps.map((st, stIdx) => {
                  const stepNum = stIdx + 1;
                  const on = i === index && activeStep === stepNum;
                  return (
                    <button
                      key={st.n}
                      type="button"
                      role="listitem"
                      className="hx-deck-steps__item"
                      data-on={on ? '1' : '0'}
                      onClick={() => (onGoStep ? onGoStep(i, stepNum) : onGo(i))}
                    >
                      <span className="hx-deck-steps__n">{stepNum}</span>
                      <span className="hx-deck-steps__lbl">{st.label || `Шаг ${stepNum}`}</span>
                      {st.motion && <span className="hx-deck-steps__tag">{st.motion}</span>}
                    </button>
                  );
                })}
                <button
                  type="button"
                  role="listitem"
                  className="hx-deck-steps__item hx-deck-steps__item--all"
                  data-on={i === index && activeStep === null ? '1' : '0'}
                  onClick={() => (onGoStep ? onGoStep(i, null) : onGo(i))}
                >
                  <span className="hx-deck-steps__n">✓</span>
                  <span className="hx-deck-steps__lbl">Финал</span>
                </button>
              </div>
            )}
          </div>
        );
      })}
      {Array.from({ length: pending }, (_, i) => (
        <div key={`pending-${i}`} className="hx-deck-th" data-pending="1" aria-hidden="true">
          <span>{boards.length + i + 1}</span>
          <div className="hx-deck-mini" data-making="1">
            <span className="hx-sk hx-deck-mini__sk" />
          </div>
        </div>
      ))}
      {(onAdd || offered) && (
        <button
          type="button"
          className="hx-deck-th__add"
          aria-haspopup={offered ? 'menu' : undefined}
          aria-expanded={offered ? menu : undefined}
          onClick={() => (offered ? setMenu((open) => !open) : onAdd?.())}
        >
          {t('next.deck.strip.add')}
        </button>
      )}
      {offered && menu && (
        <div
          className="hx-deck-layouts-backdrop"
          onClick={(event) => {
            if (event.target === event.currentTarget) setMenu(false);
          }}
        >
          <div
            className="hx-deck-layouts hx-deck-layouts--grid"
            role="menu"
            aria-label={t('next.deck.strip.layouts')}
          >
            <div className="hx-deck-layouts__head">
              <span>{t('next.deck.strip.layouts')}</span>
              <button
                type="button"
                className="hx-head-btn"
                aria-label={t('next.deck.full.close')}
                onClick={() => setMenu(false)}
              >
                <Icon name="x" size="sm" />
              </button>
            </div>
            <div className="hx-deck-layouts__grid">
              {onAdd && (
                <button
                  type="button"
                  role="menuitem"
                  className="hx-deck-layout-card hx-deck-layout-card--blank"
                  onClick={() => {
                    setMenu(false);
                    onAdd();
                  }}
                >
                  <div className="hx-deck-layout-card__thumb">
                    <Icon name="sparkles" size="sm" />
                  </div>
                  <span className="hx-deck-layout-card__name">{t('next.deck.strip.askAgent')}</span>
                </button>
              )}
              {offered.map((l) => (
                <button
                  key={l.address}
                  type="button"
                  role="menuitem"
                  className="hx-deck-layout-card"
                  onClick={() => {
                    setMenu(false);
                    onLayout?.(l);
                  }}
                >
                  <div className="hx-deck-layout-card__thumb" data-mode={l.mode || 'dark'}>
                    <span className="hx-deck-layout-card__wire-head" />
                    <span className="hx-deck-layout-card__wire-line" />
                    <span className="hx-deck-layout-card__wire-line short" />
                  </div>
                  <span className="hx-deck-layout-card__name">{l.name}</span>
                  <small className="hx-deck-layout-card__meta">
                    {[l.theme, l.mode].filter(Boolean).join(' · ')}
                  </small>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}
      {confirmDel && (
        <div
          className="hx-deck-del-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={t('next.deck.strip.deleteTitle')}
          onClick={(event) => {
            if (event.target === event.currentTarget) setConfirmDel(null);
          }}
        >
          <div className="hx-deck-del-modal">
            <h3>{t('next.deck.strip.deleteTitle')}</h3>
            <p>{t('next.deck.strip.deleteBody', { title: confirmDel.title })}</p>
            <div className="hx-deck-del-actions">
              <button
                type="button"
                className="hx-btn"
                data-variant="ghost"
                data-size="sm"
                onClick={() => setConfirmDel(null)}
              >
                {t('next.deck.comments.cancel')}
              </button>
              <button
                type="button"
                className="hx-btn"
                data-variant="danger"
                data-size="sm"
                onClick={() => {
                  const target = confirmDel;
                  setConfirmDel(null);
                  onDelete?.(target);
                }}
              >
                {t('next.deck.strip.delete')}
              </button>
            </div>
          </div>
        </div>
      )}
    </nav>
  );
};

export default DeckStrip;
