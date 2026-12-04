// One source for the theme of a view: the page's --hx-* tokens (styles/tokens.css) are the truth, THEME_TOKENS
// names what a view's --t-* takes from them, and the guest host (internal/apps/sdk/guest-host.js), which has no --hx-*
// page, carries the same values resolved. This test resolves them and fails when the host's copy has drifted.
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { THEME_TOKENS } from '@/next/features/app-views/theme';

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');
const TOKENS_CSS = read('../../styles/tokens.css');
const GUEST_JS = read('../../../../../internal/apps/sdk/guest-host.js');

/** The declarations of the rules whose selector list holds a selector `matches` accepts (comments stripped). */
const declarations = (css: string, matches: (selector: string) => boolean): Map<string, string> => {
  const out = new Map<string, string>();
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, '');
  for (const m of clean.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const selectors = m[1]!.split(',').map((x) => x.trim());
    if (!selectors.some(matches)) continue;
    for (const d of m[2]!.split(/;(?![^(]*\))/)) {
      const i = d.indexOf(':');
      if (i < 0) continue;
      out.set(
        d.slice(0, i).trim(),
        d
          .slice(i + 1)
          .trim()
          .replace(/\s+/g, ' '),
      );
    }
  }
  return out;
};

const resolver = (mode: 'light' | 'dark') => {
  const vars = declarations(TOKENS_CSS, (s) => s === ':root');
  const themed = declarations(
    TOKENS_CSS,
    (s) => s === (mode === 'dark' ? "html[data-theme='dark']" : "html[data-theme='light']"),
  );
  for (const [k, v] of themed) vars.set(k, v);
  const resolve = (value: string): string =>
    value.replace(/var\((--[\w-]+)\)/g, (_, name: string) => {
      const v = vars.get(name);
      if (v === undefined) throw new Error(`${name} is not in tokens.css`);
      return resolve(v);
    });
  return (name: string) => resolve(`var(${name})`);
};

const expected = (mode: 'light' | 'dark') => {
  const get = resolver(mode);
  return Object.fromEntries(Object.entries(THEME_TOKENS).map(([t, hx]) => [t, get(hx)]));
};

const guestTokens = (): Record<'light' | 'dark', Record<string, string>> => {
  const m = /var TOKENS = (\{[\s\S]*?\n {2}\});/.exec(GUEST_JS);
  if (!m) throw new Error('TOKENS is not in guest-host.js');
  return JSON.parse(m[1]!);
};

describe('the theme of a view comes from one source', () => {
  it('every --t-* of THEME_TOKENS names a token that tokens.css defines', () => {
    for (const mode of ['light', 'dark'] as const) {
      const get = resolver(mode);
      for (const hx of Object.values(THEME_TOKENS)) expect(() => get(hx)).not.toThrow();
    }
  });

  it('the guest host carries the page tokens resolved, in both themes', () => {
    const guest = guestTokens();
    expect(guest.light).toEqual(expected('light'));
    expect(guest.dark).toEqual(expected('dark'));
  });
});

// Printed when the host's copy must be regenerated: `UPDATE_GUEST_TOKENS=1 vitest run theme-source`.
if (process.env.UPDATE_GUEST_TOKENS) {
  console.log(JSON.stringify({ light: expected('light'), dark: expected('dark') }, null, 2));
}
