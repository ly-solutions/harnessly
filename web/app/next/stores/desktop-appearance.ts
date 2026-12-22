// Harnessly Desktop keeps the look of its window itself: the theme, the palette and the looks (backgrounds, effects)
// live in the app (desktop.call ops `appearance` and `appearance.set`, carried back in `desktop.state`), not in the
// person's settings on the server. So a look picked in the app is the app's on every server it shows, and a browser
// keeps its own: neither follows the other. Every other choice still goes through the settings (stores/synced-prefs.ts).
//
// - the first page of an app that has no look yet moves its browser's values in;
// - every page then takes the app's values over its own, and follows them as they change (another server's page);
// - a store's write (next/core/pref-write.ts) of one of these keys goes to the app.
import { appConfig } from '@/platform/config';
import { PREF_WRITE_EVENT } from '@/next/core/pref-write';
import { nativeShell, type INativeShell } from '@/next/lib/native/native';
import { keepPrefsElsewhere, readLocal, writeLocal, type TSyncedPref } from '@/next/stores/synced-prefs';

/** The look's keys: the theme (platform/theme.tsx), the palette over it, and the person's looks (features/looks). */
export const APPEARANCE_PREFS = [
  'hl-theme',
  'hl-palette',
  'hx-looks',
] as const satisfies readonly TSyncedPref[];
type TAppearancePref = (typeof APPEARANCE_PREFS)[number];

const isAppearance = (key: string): key is TAppearancePref =>
  (APPEARANCE_PREFS as readonly string[]).includes(key);

type TValues = Partial<Record<TAppearancePref, string | null>>;

/** The app's look out of its answer or its state: null when it keeps none yet (or is too old to keep one). */
export const readAppearance = (raw: unknown): TValues | null => {
  if (typeof raw !== 'object' || raw === null) return null;
  const values = (raw as { appearance?: unknown }).appearance;
  if (typeof values !== 'object' || values === null || Array.isArray(values)) return null;
  const out: TValues = {};
  for (const key of APPEARANCE_PREFS) {
    const v = (values as Record<string, unknown>)[key];
    out[key] = typeof v === 'string' ? v : null;
  }
  return out;
};

/** A page of Harnessly Desktop's server (not its shared sidebar, which wears the look of the page in front). */
export const isDesktopPage = (): boolean => {
  const desktop = appConfig().desktop;
  return !!desktop && desktop.role !== 'sidebar';
};

/** What the app last said of each key: a state that says it again is no change (no echo over a newer local write). */
const known: TValues = {};

const follow = (values: TValues | null): void => {
  if (!values) return;
  for (const key of APPEARANCE_PREFS) {
    const want = values[key] ?? null;
    if (key in known && known[key] === want) continue;
    known[key] = want;
    if (readLocal(key) !== want) writeLocal(key, want);
  }
};

const send = (shell: INativeShell, values: TValues): void => {
  Object.assign(known, values);
  void shell.call('desktop.call', { op: 'appearance.set', args: { values } }).catch(() => undefined);
};

let started = false;

/** In Harnessly Desktop, takes the look out of the settings' sync and keeps it in the app; elsewhere does nothing.
 *  Called before startPrefsSync, so the settings never paint over the app's look. */
export const startDesktopAppearance = (): void => {
  if (started || typeof window === 'undefined' || !isDesktopPage()) return;
  started = true;
  // At once: even an app too old to keep a look keeps this browser's look out of the settings.
  keepPrefsElsewhere(APPEARANCE_PREFS);
  void nativeShell().then(async (shell) => {
    if (!shell?.has('desktop.call')) return;
    const kept = await shell
      .call('desktop.call', { op: 'appearance', args: {} })
      .then(readAppearance, () => undefined);
    // undefined: the app does not know the op; the look then stays this page's own.
    if (kept === undefined) return;
    if (kept === null) {
      const values: TValues = {};
      for (const key of APPEARANCE_PREFS) values[key] = readLocal(key);
      send(shell, values);
    } else follow(kept);
    if (shell.has('desktop.state')) shell.on('desktop.state', (raw) => follow(readAppearance(raw)));
    window.addEventListener(PREF_WRITE_EVENT, (event) => {
      const key = (event as CustomEvent<string>).detail;
      if (!isAppearance(key)) return;
      const value = readLocal(key);
      if (known[key] === value) return;
      send(shell, { [key]: value });
    });
  });
};
