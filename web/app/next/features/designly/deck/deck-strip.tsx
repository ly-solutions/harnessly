// The slides down the left of the editor (the board's .pr-strip): a numbered picture of each board, the one on screen
// ringed, and «＋ слайд», which asks the agent for a slide after the current one. In the chat's sidebar the same strip
// runs along the bottom without numbers (deck.css).
import { useEffect, useRef, useState } from 'react';
import { t } from '@/next/i18n';
import type { IKitLayout } from '@/next/features/designly/deck/api';
import type { IDeckBoard } from '@/next/features/designly/deck/deck-view';

export interface IDeckStripProps {
  boards: readonly IDeckBoard[];
  index: number;
  onGo: (index: number) => void;
  /** The picture of a board; null while it cannot be had (the deck not read yet, nothing drawn on it). */
  thumb: (path: string) => string | null;
  /** The boards the agent is drawing now: a shimmer in place of their picture. */
  making: (path: string) => boolean;
  /** Placeholders while the agent makes the first slides (a deck with none yet); 0 for none. */
  pending: number;
  /** Absent where the agent cannot be asked. */
  onAdd?: () => void;
  /** The layouts of the installed kits: «＋ слайд» then opens a list of them (and the agent's blank slide). */
  layouts?: readonly IKitLayout[];
  onLayout?: (layout: IKitLayout) => void;
}

/** How many placeholders stand for the first slides being made. */
export const DECK_PENDING_THUMBS = 3;

/** Backoff delays (ms) when a fresh thumbnail is still rendering (503) or transiently fails. */
export const THUMB_RETRY_MS = [2000, 3000, 5000, 8000, 12000] as const;

/** Appends a retry counter to a thumbnail URL so the browser re-requests it after a 503. */
export const withThumbTry = (src: string, attempt: number): string =>
  attempt <= 0 ? src : `${src}${src.includes('?') ? '&' : '?'}try=${attempt}`;

/**
 * How many slide pictures are asked for at once. The platform's address is served over HTTP/1.1 (Teleport's app proxy),
 * so the browser has six connections to it, and a picture not drawn yet holds one for up to 20 s while the machine draws
 * it: a strip of 17 asked all together kept the slide itself, the library and every other call waiting.
 */
export const STRIP_PICTURES_AT_ONCE = 2;

/**
 * Which pictures of the strip are asked for now: every one already loaded (or failed), and the first
 * STRIP_PICTURES_AT_ONCE of the others in the strip's order. A picture the browser keeps answers at once and frees its
 * turn as fast.
 */
export const stripTurns = (
  srcs: readonly (string | null)[],
  settled: ReadonlySet<string>,
  atOnce = STRIP_PICTURES_AT_ONCE,
): boolean[] => {
  let asking = 0;
  return srcs.map((src) => {
    if (src === null) return false;
    if (settled.has(src)) return true;
    if (asking >= atOnce) return false;
    asking += 1;
    return true;
  });
};

const DeckStrip = ({
  boards,
  index,
  onGo,
  thumb,
  making,
  pending,
  onAdd,
  layouts,
  onLayout,
}: IDeckStripProps) => {
  const ref = useRef<HTMLElement>(null);
  const [menu, setMenu] = useState(false);
  const [settled, setSettled] = useState<ReadonlySet<string>>(() => new Set());
  const [loadedByPath, setLoadedByPath] = useState<Record<string, string>>({});
  const [retries, setRetries] = useState<Record<string, number>>({});
  const retryTimers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  useEffect(() => {
    const timers = retryTimers.current;
    return () => {
      for (const timer of timers.values()) clearTimeout(timer);
      timers.clear();
    };
  }, []);
  const settle = (src: string) => setSettled((was) => (was.has(src) ? was : new Set(was).add(src)));
  const scheduleRetry = (baseSrc: string) => {
    const attempt = retries[baseSrc] ?? 0;
    if (attempt >= THUMB_RETRY_MS.length) {
      settle(baseSrc);
      return false;
    }
    if (!retryTimers.current.has(baseSrc)) {
      const delay = THUMB_RETRY_MS[attempt];
      const timer = setTimeout(() => {
        retryTimers.current.delete(baseSrc);
        setRetries((was) => ({ ...was, [baseSrc]: (was[baseSrc] ?? 0) + 1 }));
      }, delay);
      retryTimers.current.set(baseSrc, timer);
    }
    return true;
  };
  const srcs = boards.map((board) => (making(board.path) ? null : thumb(board.path)));
  const turns = stripTurns(srcs, settled);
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
        return (
          <button
            key={board.path}
            type="button"
            className="hx-deck-th"
            data-on={i === index ? '1' : '0'}
            aria-current={i === index ? 'true' : undefined}
            aria-label={t('next.deck.strip.slide', { n: i + 1 })}
            title={board.title}
            onClick={() => onGo(i)}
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
            </div>
          </button>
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
        <div className="hx-deck-layouts" role="menu" aria-label={t('next.deck.strip.layouts')}>
          {onAdd && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setMenu(false);
                onAdd();
              }}
            >
              {t('next.deck.strip.askAgent')}
            </button>
          )}
          {offered.map((l) => (
            <button
              key={l.address}
              type="button"
              role="menuitem"
              onClick={() => {
                setMenu(false);
                onLayout?.(l);
              }}
            >
              <span>{l.name}</span>
              <small>{[l.theme, l.mode, l.purpose].filter(Boolean).join(' · ')}</small>
            </button>
          ))}
        </div>
      )}
    </nav>
  );
};

export default DeckStrip;
