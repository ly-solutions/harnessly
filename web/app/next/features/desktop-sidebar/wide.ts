// Harnessly Desktop's shared sidebar is a page as narrow as the column (≈264 px), but it is the sidebar of a wide
// window, not a phone: the interface's narrow-window rules (the sidebar as a drawer, sheets for menus, bigger rows)
// must not apply. The page answers every width query as a window this wide would, in its stylesheets (each @media rule
// with a width is rewritten) and in script (window.matchMedia), and goes on doing so for the stylesheets that come
// later (a lazy chunk's).

/** The width the page pretends to have. */
export const WIDE_PX = 1440;

/** A width feature of a media query: (max-width: 900px), (min-width:901px), (width <= 900px)… */
const FEATURE = /\(\s*(min-|max-)?width\s*(:|<=|>=|<|>)\s*([\d.]+)px\s*\)/g;
/** Always true and always false, for any real width of the page. */
const ALWAYS = '(min-width: 0px)';
const NEVER = '(max-width: 0px)';

const holds = (prefix: string | undefined, op: string, px: number, width: number): boolean => {
  if (op === ':') return prefix === 'min-' ? width >= px : prefix === 'max-' ? width <= px : width === px;
  if (op === '<=') return width <= px;
  if (op === '>=') return width >= px;
  if (op === '<') return width < px;
  return width > px;
};

/** A media query with every width feature decided as for a window `width` wide. */
export const widenQuery = (query: string, width = WIDE_PX): string =>
  query.replace(FEATURE, (_all, prefix: string | undefined, op: string, px: string) =>
    holds(prefix, op, Number(px), width) ? ALWAYS : NEVER,
  );

const widenRules = (rules: CSSRuleList) => {
  for (const rule of Array.from(rules)) {
    if (rule instanceof CSSMediaRule) {
      const text = rule.media.mediaText;
      const wide = widenQuery(text);
      if (wide !== text) rule.media.mediaText = wide;
    }
    if ('cssRules' in rule && rule.cssRules) widenRules(rule.cssRules as CSSRuleList);
  }
};

const widened = new WeakSet<CSSStyleSheet>();

const widenSheets = () => {
  for (const sheet of Array.from(document.styleSheets)) {
    if (widened.has(sheet)) continue;
    try {
      widenRules(sheet.cssRules);
      widened.add(sheet);
    } catch {
      // Not readable yet (still loading) or another origin's: tried again when the next sheet comes.
    }
  }
};

let installed = false;

/** Makes this page a wide window's for its styles and scripts; once per page. */
export const installWide = (): void => {
  if (installed || typeof window === 'undefined') return;
  installed = true;
  const real = window.matchMedia.bind(window);
  window.matchMedia = (query: string) => real(widenQuery(query));
  widenSheets();
  // A stylesheet that comes later: a <style> or a <link> added, or a <link> that finished loading.
  new MutationObserver(widenSheets).observe(document.head, { childList: true, subtree: true });
  document.addEventListener('load', widenSheets, true);
};
