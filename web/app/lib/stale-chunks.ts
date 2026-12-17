// A page opened before the runtime or hub was updated asks for chunks of the old build, which are no longer there:
// Safari says «Importing a module script failed», Chrome says «Failed to fetch dynamically imported module», and a
// screen or the whole interface did not open. Such a failure reloads the page once, which brings
// the new build; a second one within a minute is let through to the error boundary's «Повторить», so a chunk that is
// missing for another reason never makes the page reload over and over.

const KEY = 'hl-stale-chunk-reload';
const URL_PARAM = '_hlr';
/** A reload this soon after the last one is not done again. */
export const STALE_RELOAD_GAP_MS = 60_000;

interface IStore {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

const CHUNK_ERROR_RE =
  /Failed to fetch dynamically imported module|Importing a module script failed|error loading dynamically imported module|Unable to preload CSS|ChunkLoadError|Loading chunk \d+ failed/i;

/** True when `reason` looks like a missing or mismatched JS/CSS chunk from an older build. */
export const isChunkLoadError = (reason: unknown): boolean => {
  if (!reason) return false;
  if (typeof reason === 'string') return CHUNK_ERROR_RE.test(reason);
  if (typeof reason === 'object') {
    const rec = reason as { name?: unknown; message?: unknown };
    if (typeof rec.name === 'string' && CHUNK_ERROR_RE.test(rec.name)) return true;
    if (typeof rec.message === 'string' && CHUNK_ERROR_RE.test(rec.message)) return true;
  }
  return false;
};

/** Whether to reload now, writing down that it is done; false when it was done a moment ago or nothing can be kept. */
export const reloadOnce = (store: IStore | null, now: number): boolean => {
  if (store === null) return false;
  try {
    const kept = store.getItem(KEY);
    const last = kept === null ? Number.NaN : Number(kept);
    if (Number.isFinite(last) && now - last < STALE_RELOAD_GAP_MS) return false;
    store.setItem(KEY, String(now));
    return true;
  } catch {
    return false;
  }
};

const sessionStore = (): IStore | null => {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
};

/** Reloads the page once on a stale chunk; falls back to a URL timestamp when sessionStorage is unavailable. */
export const tryReloadForStaleChunk = (now = Date.now()): boolean => {
  if (typeof window === 'undefined') return false;
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return false;
  const store = sessionStore();
  if (store !== null) {
    if (!reloadOnce(store, now)) return false;
    window.location.reload();
    return true;
  }
  try {
    const url = new URL(window.location.href);
    const prev = Number(url.searchParams.get(URL_PARAM));
    if (Number.isFinite(prev) && now - prev < STALE_RELOAD_GAP_MS) return false;
    url.searchParams.set(URL_PARAM, String(now));
    window.location.replace(url.toString());
    return true;
  } catch {
    return false;
  }
};

let installed = false;

/** Listens for chunks of an old build that fail to load (Vite's `vite:preloadError` and dynamic import rejections). */
export const reloadOnStaleChunks = (): void => {
  if (typeof window === 'undefined' || installed) return;
  installed = true;
  window.addEventListener('vite:preloadError', (event) => {
    if (tryReloadForStaleChunk(Date.now())) event.preventDefault();
  });
  window.addEventListener('unhandledrejection', (event) => {
    if (!isChunkLoadError(event.reason)) return;
    if (tryReloadForStaleChunk(Date.now())) event.preventDefault();
  });
};
