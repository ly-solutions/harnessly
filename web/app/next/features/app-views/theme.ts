// The theme a view is given: the spec's --t-* tokens, read from the page's own (--hx-*) at the moment, plus the mode.
import type { IViewContext } from '@/next/features/app-views/bridge';

/** What a view's --t-* token takes from the page. */
export const THEME_TOKENS = {
  '--t-bg': '--hx-bg-pane',
  '--t-surface': '--hx-bg-raised',
  '--t-surface-hover': '--hx-bg-hover',
  '--t-text': '--hx-fg-1',
  '--t-text-secondary': '--hx-fg-2',
  '--t-text-muted': '--hx-fg-3',
  '--t-border': '--hx-border',
  '--t-border-strong': '--hx-border-strong',
  '--t-accent': '--hx-accent',
  '--t-danger': '--hx-danger',
  '--t-success': '--hx-success',
  '--t-warning': '--hx-warning',
  '--t-info': '--hx-info',
  // Type and shape: a widget draws in the page's font, scale and radii, not in system-ui
  '--t-font': '--hx-font-ui',
  '--t-font-mono': '--hx-font-mono',
  '--t-text-xs': '--hx-text-xs',
  '--t-text-sm': '--hx-text-sm',
  '--t-text-md': '--hx-text-md',
  '--t-text-lg': '--hx-text-lg',
  '--t-text-xl': '--hx-text-xl',
  '--t-text-2xl': '--hx-text-2xl',
  '--t-radius': '--hx-radius-sm',
  '--t-radius-card': '--hx-card-radius',
  // The card: its ground, the caption (11) and the number (24), and the four tones with their text and soft ground
  '--t-card-bg': '--hx-card-bg',
  '--t-card-line': '--hx-card-line',
  '--t-label-size': '--hx-card-label-size',
  '--t-number-size': '--hx-card-number-size',
  '--t-tone-good': '--hx-tone-good',
  '--t-tone-good-fg': '--hx-tone-good-fg',
  '--t-tone-good-soft': '--hx-tone-good-soft',
  '--t-tone-bad': '--hx-tone-bad',
  '--t-tone-bad-fg': '--hx-tone-bad-fg',
  '--t-tone-bad-soft': '--hx-tone-bad-soft',
  '--t-tone-warn': '--hx-tone-warn',
  '--t-tone-warn-fg': '--hx-tone-warn-fg',
  '--t-tone-warn-soft': '--hx-tone-warn-soft',
  '--t-tone-accent': '--hx-tone-accent',
  '--t-tone-accent-fg': '--hx-tone-accent-fg',
  '--t-tone-accent-soft': '--hx-tone-accent-soft',
} as const;

export const viewTheme = (
  mode: 'light' | 'dark',
  root: Element | null = document.documentElement,
): IViewContext['theme'] => {
  const tokens: Record<string, string> = {};
  if (root) {
    const style = getComputedStyle(root);
    for (const [name, source] of Object.entries(THEME_TOKENS)) {
      const value = style.getPropertyValue(source).trim();
      if (value !== '') tokens[name] = value;
    }
  }
  return { mode, tokens };
};
