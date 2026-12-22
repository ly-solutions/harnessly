// The look a server's page wears, for Harnessly Desktop's shared sidebar to wear the very same: the light or the dark
// (platform/theme.tsx: the `dark` class), the palette (data-palette), and the person's look of the place
// (features/looks/look-layer.tsx: its tokens as custom properties on <html>, its variants as data-look-*).
import { setForcedMode } from '@/platform/theme';

export interface ISkin {
  mode: 'light' | 'dark';
  palette: string | null;
  /** The look's variants: data-look-* of <html> by their dataset name (lookSidebar…). */
  looks: Record<string, string>;
  /** The look's tokens: the custom properties set on <html> (without the leading dashes' name change). */
  vars: Record<string, string>;
}

/** data-look-* that are no part of a look: set for a moment while it changes. */
const TRANSIENT = new Set(['lookSwitch']);

/** The skin of this page, as <html> carries it now. */
export const captureSkin = (root: HTMLElement = document.documentElement): ISkin => {
  const looks: Record<string, string> = {};
  for (const [name, value] of Object.entries(root.dataset))
    if (/^look[A-Z]/.test(name) && !TRANSIENT.has(name) && value !== undefined) looks[name] = value;
  const vars: Record<string, string> = {};
  for (let i = 0; i < root.style.length; i++) {
    const name = root.style.item(i);
    if (name.startsWith('--')) vars[name] = root.style.getPropertyValue(name).trim();
  }
  return {
    mode: root.classList.contains('dark') || root.dataset.theme === 'dark' ? 'dark' : 'light',
    palette: root.dataset.palette ?? null,
    looks,
    vars,
  };
};

const str = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null);
const strings = (v: unknown, valid: (key: string) => boolean): Record<string, string> => {
  const out: Record<string, string> = {};
  if (typeof v !== 'object' || v === null || Array.isArray(v)) return out;
  for (const [key, value] of Object.entries(v)) if (valid(key) && typeof value === 'string') out[key] = value;
  return out;
};

/** A skin as published, read defensively; null when there is none. */
export const parseSkin = (raw: unknown): ISkin | null => {
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) return null;
  const s = raw as Record<string, unknown>;
  if (s.mode !== 'light' && s.mode !== 'dark') return null;
  return {
    mode: s.mode,
    palette: str(s.palette),
    looks: strings(s.looks, (key) => /^look[A-Z][A-Za-z]*$/.test(key) && !TRANSIENT.has(key)),
    vars: strings(s.vars, (key) => /^--[\w-]+$/.test(key)),
  };
};

const PALETTE_KEY = 'hl-palette';

/** What this page painted last, to write only what changed and take away what went. */
let painted: { looks: Record<string, string>; vars: Record<string, string> } = { looks: {}, vars: {} };

/**
 * Wears a skin on this page: the light or dark through the theme (it wins over the page's own choice, as a look's
 * does), the palette through the theme's own storage (the theme repaints by it), the look's variants and tokens on
 * <html>. null: the page's own theme, or `fallback` when the desktop names one.
 */
export const paintSkin = (skin: ISkin | null, fallback: 'light' | 'dark' | null = null): void => {
  const root = document.documentElement;
  setForcedMode(skin?.mode ?? fallback);
  if (skin?.palette) {
    try {
      if (localStorage.getItem(PALETTE_KEY) !== skin.palette) {
        localStorage.setItem(PALETTE_KEY, skin.palette);
        window.dispatchEvent(new StorageEvent('storage', { key: PALETTE_KEY }));
      }
    } catch {
      // No storage: the palette stays the page's own.
    }
    if (root.dataset.palette !== skin.palette) root.dataset.palette = skin.palette;
  }
  const looks = skin?.looks ?? {};
  const vars = skin?.vars ?? {};
  for (const name of Object.keys(painted.looks)) if (!(name in looks)) delete root.dataset[name];
  for (const [name, value] of Object.entries(looks))
    if (root.dataset[name] !== value) root.dataset[name] = value;
  for (const name of Object.keys(painted.vars)) if (!(name in vars)) root.style.removeProperty(name);
  for (const [name, value] of Object.entries(vars))
    if (root.style.getPropertyValue(name).trim() !== value) root.style.setProperty(name, value);
  painted = { looks, vars };
};
