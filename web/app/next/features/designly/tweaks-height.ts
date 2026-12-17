// How tall the settings over the preview may be: the person drags the panel's lower edge; kept in this browser.
const KEY = 'hx-tweaks-height';
export const TWEAKS_MIN_H = 140;

export const readTweaksHeight = (): number | null => {
  try {
    const kept = Number(localStorage.getItem(KEY));
    return Number.isFinite(kept) && kept >= TWEAKS_MIN_H ? kept : null;
  } catch {
    return null;
  }
};

/** null: as tall as its settings again. */
export const keepTweaksHeight = (height: number | null): void => {
  try {
    if (height === null) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, String(Math.round(height)));
  } catch {
    // Private mode or full storage: the height holds while the panel is open.
  }
};
