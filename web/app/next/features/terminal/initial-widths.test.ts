// @vitest-environment jsdom
import type { Terminal } from '@xterm/xterm';
import { afterEach, expect, it, vi } from 'vitest';
import { measureInitialWidths } from './initial-widths';

afterEach(() => {
  vi.restoreAllMocks();
  document.body.replaceChildren();
});

const setup = (text: string) => {
  const parent = document.createElement('div');
  document.body.appendChild(parent);
  const elements = Array.from({ length: 4 }, () => {
    const span = document.createElement('span');
    span.className = 'xterm-char-measure-element';
    parent.appendChild(span);
    return span;
  });
  let col = 0;
  const cell = {
    getWidth: () => 1,
    getChars: () => text[col],
    isBold: () => col & 1,
    isItalic: () => col & 2,
  };
  const widths: number[] = [];
  const original = vi.fn((_chars: string, _variant: number) => 8);
  const cache = {
    _measure: original,
    _measureElements: elements,
    get(chars: string, bold: boolean, italic: boolean) {
      widths.push(this._measure(chars, Number(bold) + 2 * Number(italic)));
    },
  };
  let parse: () => void = () => {};
  const dispose = vi.fn();
  const term = {
    _core: { _renderService: { _renderer: { value: { _widthCache: cache } } } },
    buffer: {
      active: {
        viewportY: 0,
        getNullCell: () => cell,
        getLine: () => ({
          getCell: (x: number) => {
            col = x;
            return cell;
          },
        }),
      },
    },
    cols: text.length,
    rows: 1,
    onWriteParsed: (cb: () => void) => {
      parse = cb;
      return { dispose };
    },
  };
  measureInitialWidths(term as unknown as Terminal);
  return { parse, parent, original, cache, widths, dispose };
};

const screen = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789абвгдеёжзийклмнопрстуфхцчшщ';
it('measures a viewport in one batch, keeps fractional spacing and returns the original function', () => {
  const { parse, parent, cache, original, widths, dispose } = setup(screen);
  const sizes: number[] = [];
  vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockImplementation(() => {
    sizes.push(parent.childElementCount);
    return 241;
  });
  parse();
  expect(new Set(sizes)).toEqual(new Set([screen.length + 4]));
  expect(widths).toEqual(Array(screen.length).fill(241 / 32));
  expect(parent.childElementCount).toBe(4);
  expect(cache._measure).toBe(original);
  expect(original).not.toHaveBeenCalled();
  expect(dispose).toHaveBeenCalledOnce();
});

it('retains the native path when the renderer changes, the grid is hidden, or a cache call fails', () => {
  const hidden = setup(screen);
  hidden.parse();
  expect(hidden.original).toHaveBeenCalled();
  const changed = setup(screen);
  changed.cache._measureElements = [];
  expect(changed.parse).not.toThrow();
  expect(changed.widths).toEqual([]);
  const broken = setup(screen);
  broken.cache.get = () => {
    throw new Error('incompatible renderer');
  };
  expect(broken.parse).not.toThrow();
  expect(broken.cache._measure).toBe(broken.original);
  expect(broken.parent.childElementCount).toBe(4);
});

it('stops scanning after the first few setup writes', () => {
  const { parse, dispose, widths } = setup('ok');
  for (let i = 0; i < 4; i++) parse();
  expect(dispose).toHaveBeenCalledOnce();
  expect(widths).toEqual([]);
});
