// The page on screen as it stands, for a PNG or a PDF of it: the size of the device's window and the board's
// own markup with the settings and the state of this moment (tk:snapshot, design/texts/client.js).

import { uuidv7 } from '@/next/core/ids';

export interface IPageView {
  w: number;
  h: number;
  /** Where the page is scrolled to. */
  y: number;
  /** The page's markup; empty when the board gave none: it is then opened afresh at this size. */
  html: string;
}

const WAIT_MS = 5000;
/** The machine takes 16 MB with the rest of the request. */
export const PAGE_HTML_MAX = 12 * 1024 * 1024;

export const readPageView = (data: unknown, req: string): IPageView | null => {
  if (typeof data !== 'object' || data === null) return null;
  const said = data as {
    type?: unknown;
    req?: unknown;
    w?: unknown;
    h?: unknown;
    y?: unknown;
    html?: unknown;
  };
  if (said.type !== 'tk:snapshot' || said.req !== req) return null;
  if (typeof said.w !== 'number' || typeof said.h !== 'number' || typeof said.html !== 'string') return null;
  const fits = new Blob([said.html]).size <= PAGE_HTML_MAX;
  return { w: said.w, h: said.h, y: typeof said.y === 'number' ? said.y : 0, html: fits ? said.html : '' };
};

/** Asks the board; one that keeps silent gives the size of its frame alone. */
export const askPageView = (frame: HTMLIFrameElement, origin: string): Promise<IPageView> =>
  new Promise((resolve) => {
    const req = uuidv7();
    const done = (view: IPageView) => {
      window.clearTimeout(timer);
      window.removeEventListener('message', hear);
      resolve(view);
    };
    const hear = (event: MessageEvent) => {
      if (event.source !== frame.contentWindow) return;
      const view = readPageView(event.data, req);
      if (view) done(view);
    };
    const timer = window.setTimeout(
      () => done({ w: frame.clientWidth, h: frame.clientHeight, y: 0, html: '' }),
      WAIT_MS,
    );
    window.addEventListener('message', hear);
    frame.contentWindow?.postMessage({ type: 'tk:snapshot', req }, origin);
  });

export type TBoardView = 'phone' | 'desktop';

/** An agent's `design panel --view`, told by the board (tk:view). */
export const readBoardView = (data: unknown): TBoardView | null => {
  if (typeof data !== 'object' || data === null) return null;
  const said = data as { type?: unknown; view?: unknown };
  if (said.type !== 'tk:view') return null;
  return said.view === 'phone' || said.view === 'desktop' ? said.view : null;
};

type TTakePage = (board: string) => Promise<IPageView | null>;

/** Where the downloads take a page from: the view that shows it sets `from`, a download calls `take`. */
export const pageViewer = () => {
  let source: TTakePage = () => Promise.resolve(null);
  return {
    take: ((board) => source(board)) as TTakePage,
    from: (next: TTakePage) => {
      source = next;
    },
  };
};
