import { useEffect, useRef, type RefObject } from 'react';

// A board that was drawn can be gone later: its own reload after an edit did not come back, the browser dropped the
// frame of a page out of sight, an edit left its root empty. The person then sees a white screen. While the frame is in
// sight the host asks the board whether it is there (`tk:alive`, design/texts/client.js) and opens it anew when it
// keeps silent or says it is blank. A board of an older runtime that never answered is left alone.

export const ALIVE_EVERY_MS = 2500;
/** This many silent or blank answers in a row are a lost board: one may be a long script or a reload on its way. */
export const ALIVE_MISSES = 2;
/** A board that stays blank after this many new openings in a row is blank by itself. */
export const ALIVE_TRIES = 3;

export const ALIVE = { ok: 'ok', silent: 'silent', blank: 'blank' } as const;
export type TAlive = (typeof ALIVE)[keyof typeof ALIVE];

/** The count of the asks in a row that found no board; `lost` when it is enough. */
export class AliveWatch {
  private known = false;
  private misses = 0;
  private tries = 0;
  /** A board answered that it is drawn. */
  alive() {
    this.known = true;
    this.misses = 0;
    this.tries = 0;
  }
  /** Out of sight or loading: what was missed until now does not count. */
  rest() {
    this.misses = 0;
  }
  /** An ask that found the board silent or blank; true when the board is to be opened anew. */
  miss(how: TAlive): boolean {
    if (how === ALIVE.blank) this.known = true;
    if (!this.known || this.tries >= ALIVE_TRIES) return false;
    this.misses += 1;
    if (this.misses < ALIVE_MISSES) return false;
    this.misses = 0;
    this.tries += 1;
    return true;
  }
}

export const readAlive = (data: unknown): TAlive | null => {
  if (typeof data !== 'object' || data === null) return null;
  const said = data as { type?: unknown; blank?: unknown };
  if (said.type !== 'tk:alive' || typeof said.blank !== 'boolean') return null;
  return said.blank ? ALIVE.blank : ALIVE.ok;
};

export const useFrameAlive = (
  frameRef: RefObject<HTMLIFrameElement | null>,
  /** Where the board's messages come from; null while the frame has no address. */
  origin: () => string | null,
  /** The page is loaded: a wait for it is not a lost board. */
  on: boolean,
  /** The board shown; another one starts anew. */
  page: string | null,
  onLost: (how: TAlive) => void,
) => {
  const latest = useRef({ origin, onLost });
  useEffect(() => {
    latest.current = { origin, onLost };
  });
  const watch = useRef(new AliveWatch());
  // A design kept hidden behind another tab runs its effects again when it is shown: that is the same board.
  const watched = useRef(page);
  useEffect(() => {
    if (watched.current === page) return;
    watched.current = page;
    watch.current = new AliveWatch();
  }, [page]);
  useEffect(() => {
    if (!on) return;
    watch.current.rest();
    let answer: TAlive | null = null;
    let asked = false;
    const inSight = () => !document.hidden && (frameRef.current?.clientWidth ?? 0) > 0;
    const ask = () => {
      const to = latest.current.origin();
      answer = null;
      asked = to !== null && inSight();
      if (asked) frameRef.current?.contentWindow?.postMessage({ type: 'tk:alive' }, to ?? '');
    };
    const look = () => {
      if (!asked || !inSight()) watch.current.rest();
      else if (answer === ALIVE.ok) watch.current.alive();
      else {
        const how = answer ?? ALIVE.silent;
        if (watch.current.miss(how)) latest.current.onLost(how);
      }
      ask();
    };
    const hear = (event: MessageEvent) => {
      if (event.source !== frameRef.current?.contentWindow) return;
      answer = readAlive(event.data) ?? answer;
    };
    window.addEventListener('message', hear);
    ask();
    const timer = window.setInterval(look, ALIVE_EVERY_MS);
    // Back to the page: the first ask at once, not after a whole turn.
    const back = () => ask();
    document.addEventListener('visibilitychange', back);
    return () => {
      window.removeEventListener('message', hear);
      document.removeEventListener('visibilitychange', back);
      window.clearInterval(timer);
    };
  }, [on, frameRef]);
};
