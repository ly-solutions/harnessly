// The board of Dot draws on the tokens: no colour literal of its own, every type size and radius from the scale
// (styles/tokens.css) or the card layer. A new off-scale size or a hex in dot.css fails here.
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const css =
  readFileSync(new URL('./dot.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '') +
  '\n' +
  readFileSync(new URL('./dot-rail.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
const tokens = readFileSync(new URL('../../styles/tokens.css', import.meta.url), 'utf8');

const RADIUS_PX = [8, 12, 18, 24, 999]; // --hx-radius-*
const SCALE_PX = [11, 12, 13, 14, 16, 20, 24, 28]; // --hx-text-* and the card's caption (11) and number (24)

const values = (prop: string) =>
  [...css.matchAll(new RegExp(`(?:^|[;{\\s])${prop}:\\s*([^;}]+)`, 'g'))].map((m) => m[1]!.trim());

describe('dot.css on tokens', () => {
  it('has no hex colour literal', () => {
    expect(css.match(/#[0-9a-fA-F]{3,8}\b/g) ?? []).toEqual([]);
  });

  it('takes every font-size from the scale', () => {
    for (const v of values('font-size')) {
      if (v === 'inherit' || v.startsWith('var(--hx-')) continue;
      const px = /^(\d+(?:\.\d+)?)px$/.exec(v);
      expect(px && SCALE_PX.includes(Number(px[1])), `font-size: ${v}`).toBe(true);
    }
  });

  it('takes every radius from the scale', () => {
    for (const v of values('border-radius')) {
      for (const part of v.split(/\s+(?![^(]*\))/)) {
        const px = /^(\d+)px$/.exec(part);
        const ok =
          part === '0' ||
          part === '50%' ||
          part.startsWith('var(--hx-') ||
          (px && RADIUS_PX.includes(Number(px[1])));
        expect(ok, `border-radius: ${v}`).toBeTruthy();
      }
    }
  });

  it('uses only card tokens that tokens.css defines', () => {
    for (const m of css.matchAll(/var\((--hx-(?:card|tone)-[\w-]+)/g)) expect(tokens).toContain(`${m[1]}:`);
  });
});
