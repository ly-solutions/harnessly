// Widget primitives draw on the tokens only: no colour literal, every type size from the scale, every
// radius from the scale, and every --hx-* they name is defined in styles/tokens.css.
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const css = readFileSync(new URL('./widgetkit.css', import.meta.url), 'utf8').replace(
  /\/\*[\s\S]*?\*\//g,
  '',
);
const tokens = readFileSync(new URL('../../styles/tokens.css', import.meta.url), 'utf8');

const values = (prop: string) =>
  [...css.matchAll(new RegExp(`(?:^|[;{\\s])${prop}:\\s*([^;}]+)`, 'g'))].map((m) => m[1]!.trim());

describe('widgetkit.css on tokens', () => {
  it('has no colour literal', () => {
    expect(css.match(/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(|\boklch\(/g) ?? []).toEqual([]);
    for (const named of ['white', 'black', 'red', 'green', 'blue', 'gray', 'grey']) {
      expect(css).not.toMatch(new RegExp(`:\\s*${named}\\b`));
    }
  });

  it('takes every font-size and font-family from tokens', () => {
    for (const v of values('font-size')) expect(v.startsWith('var(--hx-'), `font-size: ${v}`).toBe(true);
    for (const v of values('font-family'))
      expect(v.startsWith('var(--hx-font-'), `font-family: ${v}`).toBe(true);
  });

  it('takes every radius from tokens', () => {
    for (const v of values('border-radius')) {
      for (const part of v.split(/\s+(?![^(]*\))/)) {
        expect(part === '50%' || part === '5px' || part.startsWith('var(--hx-'), `border-radius: ${v}`).toBe(
          true,
        );
      }
    }
  });

  it('names only tokens that exist', () => {
    for (const m of css.matchAll(/var\((--hx-[\w-]+)/g)) expect(tokens, m[1]).toContain(`${m[1]}:`);
  });
});
