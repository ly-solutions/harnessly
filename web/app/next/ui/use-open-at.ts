// A long page that opens at one of its parts. What stands above the part loads later and would push it out of sight, so
// the page goes back to the part each time its height changes, until the person scrolls, clicks or types.
import { useEffect } from 'react';

const TAKES_OVER = ['wheel', 'pointerdown', 'keydown'] as const;

/** `id`: the element's id, null when the page opens at its top. The element must stand in the page at once. */
export const useOpenAt = (id: string | null) => {
  useEffect(() => {
    const part = id ? document.getElementById(id) : null;
    const page = part?.parentElement;
    if (!part || !page) return;
    const show = () => part.scrollIntoView({ block: 'start' });
    show();
    const watcher = new ResizeObserver(show);
    watcher.observe(page);
    const stop = () => {
      watcher.disconnect();
      for (const kind of TAKES_OVER) window.removeEventListener(kind, stop, true);
    };
    for (const kind of TAKES_OVER) window.addEventListener(kind, stop, { capture: true, passive: true });
    return stop;
  }, [id]);
};
