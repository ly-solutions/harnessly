import { describe, expect, it } from 'vitest';
import { isChunkLoadError, reloadOnce, STALE_RELOAD_GAP_MS } from '@/lib/stale-chunks';

const memory = () => {
  const m = new Map<string, string>();
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) };
};

describe('reloadOnce (HRN-1471)', () => {
  it('reloads once, and again only after the gap', () => {
    const store = memory();
    expect(reloadOnce(store, 1000)).toBe(true);
    expect(reloadOnce(store, 1000 + STALE_RELOAD_GAP_MS - 1)).toBe(false);
    expect(reloadOnce(store, 1000 + STALE_RELOAD_GAP_MS)).toBe(true);
  });
  it('does not reload when nothing can be kept', () => {
    expect(reloadOnce(null, 1000)).toBe(false);
    const broken = {
      getItem: () => {
        throw new Error('denied');
      },
      setItem: () => undefined,
    };
    expect(reloadOnce(broken, 1000)).toBe(false);
  });
});

describe('isChunkLoadError (HRN-2199)', () => {
  it('detects dynamic import and preload failures across browsers', () => {
    expect(isChunkLoadError(new TypeError('Failed to fetch dynamically imported module: /assets/a.js'))).toBe(
      true,
    );
    expect(isChunkLoadError(new TypeError('Importing a module script failed.'))).toBe(true);
    expect(isChunkLoadError(new Error('error loading dynamically imported module'))).toBe(true);
    expect(isChunkLoadError(new Error('Unable to preload CSS for /assets/a.css'))).toBe(true);
    expect(isChunkLoadError(new Error('Regular runtime error'))).toBe(false);
    expect(isChunkLoadError(null)).toBe(false);
  });
});
