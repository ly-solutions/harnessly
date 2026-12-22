import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';

// What stands on the page for as long as an agent works. An endless animation of a painted property (a background moved
// inside the letters) keeps the main thread drawing every frame of that time; transform and opacity do not.
const WORKING = ['chat.css', 'sidebar.css', 'subagents.css', 'workflows.css'];
const PAINTED = /background-position|background-size|box-shadow|filter:/;

const dir = join(process.cwd(), 'app/next/styles');
const read = (name: string) => readFileSync(join(dir, name), 'utf8');

describe('endless motion', () => {
  it('moves only what the compositor moves while an agent works', () => {
    const all = readdirSync(dir)
      .filter((name) => name.endsWith('.css'))
      .map(read)
      .join('\n');
    const names = WORKING.flatMap((name) =>
      [...read(name).matchAll(/animation:\s*(hx-[\w-]+)[^;]*\binfinite\b/g)].map((m) => m[1]),
    );
    expect(names).toContain('hx-text-breathe');
    const painted = [...new Set(names)].filter((name) => {
      const at = all.indexOf(`@keyframes ${name} {`);
      expect(at, name).toBeGreaterThan(-1);
      return PAINTED.test(all.slice(at, all.indexOf('\n}', at)));
    });
    expect(painted).toEqual([]);
  });

  it('keeps the hint of a chat carried over the field still until it is shown', () => {
    const rules = read('composer.css').match(/[^{}]+\{[^{}]*hx-drop-nudge[^{}]*\}/g) ?? [];
    expect(rules).toHaveLength(1);
    expect(rules[0]).toContain("[data-drop-over='true']");
  });
});
