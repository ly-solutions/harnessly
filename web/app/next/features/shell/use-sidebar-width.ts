// The sidebar's width, dragged by its right edge (.hx-side-split): the app's --hx-sidebar-w follows the pointer once a
// frame and data-sdrag holds the page still meanwhile; a double click gives the design's width back. The page keeps
// the width per device (localStorage); Harnessly Desktop's shared sidebar hands it to the desktop instead, which lays
// its column out.
import {
  useEffect,
  useLayoutEffect,
  useRef,
  type PointerEvent as ReactPointerEvent,
  type RefObject,
} from 'react';

export const SIDEBAR_MIN_W = 200;
export const SIDEBAR_MAX_W = 480;
/** The window beside the sidebar keeps at least this much. */
const WINDOW_MIN_W = 420;
const KEY = 'hx-sidebar-width';

/** The width the sidebar may take in a window this wide. */
export const clampSidebarWidth = (width: number, viewport: number): number =>
  Math.round(Math.max(SIDEBAR_MIN_W, Math.min(SIDEBAR_MAX_W, viewport - WINDOW_MIN_W, width)));

export const readSidebarWidth = (): number | null => {
  try {
    const value = Number(localStorage.getItem(KEY));
    return value >= SIDEBAR_MIN_W && value <= SIDEBAR_MAX_W ? value : null;
  } catch {
    return null;
  }
};

export const writeSidebarWidth = (width: number | null) => {
  try {
    if (width === null) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, String(width));
  } catch {
    // Private mode or full storage: the width holds for this page.
  }
};

/** Puts the width on the app (null: the stylesheet's own). */
export const paintSidebarWidth = (app: HTMLElement | null, width: number | null) => {
  if (!app) return;
  if (width === null) app.style.removeProperty('--hx-sidebar-w');
  else app.style.setProperty('--hx-sidebar-w', `${width}px`);
};

export interface ISidebarResize {
  onPointerDown: (event: ReactPointerEvent<HTMLElement>) => void;
  onDoubleClick: () => void;
}

export interface ISidebarResizeOptions {
  /** The width the drag is measured against, in px of the viewport (default: the window's width). */
  viewport?: () => number;
  /** The drag starts (Harnessly Desktop lays the sidebar over the whole window meanwhile). */
  onStart?: () => void;
  /** The drag ended with this width, or the double click asked for the design's (null). */
  onCommit: (width: number | null) => void;
}

/** Answers the edge's pointerdown and double click; the width is painted on `app` while the pointer moves. */
const useSidebarResize = (
  app: RefObject<HTMLElement | null>,
  { viewport, onStart, onCommit }: ISidebarResizeOptions,
): ISidebarResize => {
  const frame = useRef(0);
  const options = useRef({ viewport, onStart, onCommit });
  useLayoutEffect(() => {
    options.current = { viewport, onStart, onCommit };
  });
  useEffect(() => () => cancelAnimationFrame(frame.current), []);

  const onPointerDown = (event: ReactPointerEvent<HTMLElement>) => {
    const appEl = app.current;
    const side = appEl?.querySelector<HTMLElement>(':scope > .hx-sidebar');
    if (!appEl || !side || event.button !== 0) return;
    event.preventDefault();
    const handle = event.currentTarget;
    handle.setPointerCapture(event.pointerId);
    const room = options.current.viewport?.() ?? window.innerWidth;
    const from = { x: event.clientX, w: side.getBoundingClientRect().width };
    let width = 0;
    appEl.setAttribute('data-sdrag', 'true');
    options.current.onStart?.();
    const move = (e: PointerEvent) => {
      width = clampSidebarWidth(from.w + e.clientX - from.x, room);
      frame.current ||= requestAnimationFrame(() => {
        frame.current = 0;
        paintSidebarWidth(appEl, width);
      });
    };
    const up = () => {
      handle.removeEventListener('pointermove', move);
      handle.removeEventListener('pointerup', up);
      handle.removeEventListener('pointercancel', up);
      cancelAnimationFrame(frame.current);
      frame.current = 0;
      appEl.removeAttribute('data-sdrag');
      if (width) paintSidebarWidth(appEl, width);
      // A click on the edge without a move commits the width it had: the desktop still gets its column back.
      options.current.onCommit(width || Math.round(from.w));
    };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', up);
    handle.addEventListener('pointercancel', up);
  };

  const onDoubleClick = () => {
    paintSidebarWidth(app.current, null);
    options.current.onCommit(null);
  };

  return { onPointerDown, onDoubleClick };
};

export default useSidebarResize;
