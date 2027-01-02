import { describe, expect, it } from 'vitest';
import { isBye, isWake, wakeSequence } from '@/next/features/voice-live/wake';

describe('wake phrase', () => {
  it('only joins the greeting and name on the same short audio timeline', () => {
    const matches = wakeSequence();
    const hello = { word: 'привет', start: 1, end: 1.55, conf: 0.9 };
    const name = [
      { word: 'хар', start: 2.2, end: 2.4, conf: 0.95 },
      { word: 'несли', start: 2.4, end: 2.9, conf: 1 },
    ];
    expect(matches('хар несли', name)).toBe(false);
    expect(matches('привет', [hello])).toBe(false);
    expect(matches('хар несли', name)).toBe(true);
    expect(matches('хар несли', name)).toBe(false);
    for (const change of [{ end: 0.95 }, { end: 3 }, { conf: 0.5 }]) {
      expect(matches('привет', [{ ...hello, ...change }])).toBe(false);
      expect(matches('хар несли', name)).toBe(false);
    }
    matches('привет', [hello]);
    matches('день');
    expect(matches('хар несли', name)).toBe(false);
    matches('привет', [hello]);
    expect(
      matches(
        'хар несли',
        name.map((word) => ({ ...word, conf: 0.4 })),
      ),
    ).toBe(false);
    matches('привет', [hello]);
    expect(wakeSequence()('хар несли', name)).toBe(false);
  });
  it('is heard only as the whole phrase', () => {
    expect(isWake('привет хар несли')).toBe(true);
    expect(isWake('привет')).toBe(false);
    expect(isWake('хар несли')).toBe(false);
    expect(isWake('Привет, Харнесли!')).toBe(true);
    expect(isWake('Привет, Harnessly, покажи чат')).toBe(true);
    expect(isWake('привет хар неслись')).toBe(false);
    expect(isWake('непривет хар несли')).toBe(false);
  });
});

describe('bye', () => {
  it('ends on a short line closed by «пока» or «спасибо, всё»', () => {
    for (const s of ['Пока!', 'Всё, пока.', 'Спасибо, всё.', 'Ну всё, спасибо', 'ладно спасибо всё'])
      expect(isBye(s)).toBe(true);
  });
  it('does not end on «пока» inside a request or a long line', () => {
    for (const s of [
      'Пока ты это делаешь, открой доску',
      'Пока не надо',
      'спасибо',
      '',
      'сделай заголовок крупнее и проверь отступы, пока',
    ])
      expect(isBye(s)).toBe(false);
  });
});

it('does not open a voice call for a weak name match or somebody quoting the command', () => {
  const matches = wakeSequence();
  const word = (word: string, conf = 1) => ({ word, start: 0, end: 1, conf });
  const greeting = word('привет');
  expect(matches('привет хар несли', [greeting, word('хар', 0.52), word('несли', 0.52)])).toBe(false);
  expect(matches('скажи привет хар несли', [word('скажи'), greeting, word('хар'), word('несли')])).toBe(
    false,
  );
  expect(matches('привет арсений', [greeting, word('арсений')])).toBe(false);
  expect(matches('привет хар несли', [greeting, word('хар', 0.66), word('несли', 0.66)])).toBe(true);
});
