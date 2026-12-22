import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';

// The tests run without CSS (vite.config.ts: css: false), so the sheet is read as text.
const css = readFileSync(join(__dirname, 'composer.css'), 'utf8');

/** The blocks of the at-rules whose prelude starts with `at`, with what they hold. */
const blocksOf = (source: string, at: string): string[] => {
  const out: string[] = [];
  let from = source.indexOf(at);
  while (from >= 0) {
    const open = source.indexOf('{', from);
    let depth = 0;
    let end = open;
    for (; end < source.length; end++) {
      if (source[end] === '{') depth++;
      if (source[end] === '}' && --depth === 0) break;
    }
    out.push(source.slice(from, end + 1));
    from = source.indexOf(at, end);
  }
  return out;
};

// jsdom lays nothing out, so the field's look by its own width is checked in its rules: one place, a container query.
describe('the narrow field', () => {
  const field = blocksOf(css, '@container hx-field');
  const media = blocksOf(css, '@media (max-width:');

  it('is a query container of its own width, the field of a chat and the start of a design alike', () => {
    expect(css).toMatch(/\.hx-composer\s*\{\s*container: hx-field \/ inline-size;/);
  });

  it("has the phone's look under one container query: the pill with its name, the ring gone, the limit down to its tightest window", () => {
    expect(field).toHaveLength(1);
    const [rules] = field;
    expect(rules).toMatch(/^@container hx-field \(max-width: 580px\)/);
    for (const part of [
      '--hx-composer-h: 96px',
      '.hx-model__effort,\n  .hx-model__chev {\n    display: none;',
      '.hx-composer__bar .hx-lim__win:not([data-least]):not(:only-of-type)',
      '.hx-composer__bar .hx-ctx',
      '.hx-dock .hx-composer__field',
    ])
      expect(rules).toContain(part);
  });

  it('gives nothing in the bar but the pill, and the pill down to a name one can tell; else the right group goes under', () => {
    expect(css).toMatch(/\.hx-dock \.hx-composer__bar:not\(\.hx-recbar\) \{\s*flex-wrap: wrap;/);
    expect(css).toMatch(/\.hx-composer__lead \{\s*flex: 1 1 min-content;\s*min-width: 0;/);
    expect(css).toMatch(
      /\.hx-tuck\[data-part='model'\] \{[^}]*flex: 1 1 auto;\s*width: var\(--hx-pill-min\);/,
    );
    // The least counts every mark the pill can have beside the name.
    for (const mark of ['fast', 'warn', 'more']) {
      expect(css).toMatch(new RegExp(`--hx-pill-min: [^;]*var\\(--hx-pill-${mark}, 0px\\)`));
      expect(css).toMatch(new RegExp(`:has\\(\\.hx-model__${mark}\\) \\{\\s*--hx-pill-${mark}: `));
    }
    expect(css).toMatch(
      /\.hx-tuck:not\(\[data-part='model'\], \[data-tucked\]\) \{\s*min-width: max-content;/,
    );
    // A mode that is on is its mark alone, of a finger's size.
    expect(field[0]).toMatch(/\.hx-ubadge \{[^}]*width: 40px;\s*height: 40px;/);
    expect(field[0]).toMatch(/\.hx-ubadge > :is\(span, \.hx-ubadge__x\) \{\s*display: none;/);
  });

  it('is not written again for the window: no viewport rule repeats the field or the pill', () => {
    for (const rules of media) {
      expect(rules).not.toMatch(
        /\.hx-model\b|\.hx-composer__(layer|bar|field|input)\b|\.hx-lim\b|\.hx-ctx\b/,
      );
    }
  });
});

// One sheet's class meant two things once: the handed-over context card took `.hx-ctx` (a left rule and padding) and drew
// a purple bar at the left edge of the context ring. A name of the ring belongs to the ring's sheet alone.
describe('the context ring', () => {
  it('has its class names to itself: no other sheet styles .hx-ctx or its parts', () => {
    const owners = readdirSync(__dirname)
      .filter((name) => name.endsWith('.css') && name !== 'composer.css' && name !== 'motion.css')
      .filter((name) => /\.hx-ctx(?![\w-])|\.hx-ctx__/.test(readFileSync(join(__dirname, name), 'utf8')));
    expect(owners).toEqual([]);
  });

  it('is drawn by composer.css without a border or padding of its own', () => {
    const rule = css.match(/\n\.hx-ctx\s*\{[^}]*\}/)?.[0] ?? '';
    expect(rule).not.toMatch(/border|padding/);
  });
});
