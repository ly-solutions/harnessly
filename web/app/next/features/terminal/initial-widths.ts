import type { Terminal } from '@xterm/xterm';

// xterm 6's DOM renderer measures one new glyph at a time: write a span, read
// offsetWidth, repeat. A single multilingual screen can force hundreds of
// layouts on the same thread that handles typing. Measure those spans together
// before the first paint. Keep xterm's own cache, font settings and invalidation.
interface WidthCache {
  _measureElements: HTMLSpanElement[];
  _measure: (chars: string, variant: number) => number;
  get: (chars: string, bold: boolean, italic: boolean) => number;
}

const domCache = (terminal: unknown): WidthCache | null => {
  const core = (
    terminal as {
      _core?: { _renderService?: { _renderer?: { value?: { _widthCache?: Partial<WidthCache> } } } };
    }
  )?._core;
  const cache = core?._renderService?._renderer?.value?._widthCache;
  if (
    !cache ||
    typeof cache._measure !== 'function' ||
    typeof cache.get !== 'function' ||
    !Array.isArray(cache._measureElements) ||
    cache._measureElements.length !== 4 ||
    !cache._measureElements.every((el) => el?.classList?.contains('xterm-char-measure-element'))
  )
    return null;
  return cache as WidthCache;
};

// Bound both the DOM and the scan even for a very large grid or combining text.
const MAX_GLYPHS = 512;
const MAX_CELLS = 8192;
const REPEAT = 32; // xterm 6.0 WidthCache: same rounding for fractional advances

interface Glyph {
  chars: string;
  variant: number;
}

function visibleGlyphs(term: Terminal): Glyph[] {
  const buffer = term.buffer.active;
  const cell = buffer.getNullCell();
  const glyphs: Glyph[] = [];
  const seen = new Set<string>();
  let scanned = 0;
  for (let y = 0; y < term.rows; y++) {
    const line = buffer.getLine(buffer.viewportY + y);
    if (!line) break;
    for (let x = 0; x < term.cols; x++) {
      if (++scanned > MAX_CELLS || glyphs.length >= MAX_GLYPHS) return glyphs;
      if (!line.getCell(x, cell) || !cell.getWidth()) continue;
      const chars = cell.getChars() || ' ';
      if (chars.length > 16) continue;
      const variant = (cell.isBold() ? 1 : 0) | (cell.isItalic() ? 2 : 0);
      const key = variant + chars;
      if (seen.has(key)) continue;
      seen.add(key);
      glyphs.push({ chars, variant });
    }
  }
  return glyphs;
}

function fill(cache: WidthCache, glyphs: Glyph[]): void {
  const parent = cache._measureElements[0].parentElement;
  if (!parent?.isConnected || !cache._measureElements.every((el) => el.parentElement === parent)) return;
  const fragment = parent.ownerDocument.createDocumentFragment();
  const spans = glyphs.map(({ chars, variant }) => {
    const span = cache._measureElements[variant].cloneNode(false) as HTMLSpanElement;
    span.textContent = chars.repeat(REPEAT);
    fragment.appendChild(span);
    return span;
  });
  const original = cache._measure;
  const wasOwn = Object.hasOwn(cache, '_measure');
  // Only the synchronous get() below sees this lookup. The next frame, a new
  // character, a font change or a new renderer use the original implementation.
  let index = 0;
  try {
    parent.appendChild(fragment);
    const widths = spans.map((span) => span.offsetWidth / REPEAT);
    cache._measure = (chars, variant) => {
      const glyph = glyphs[index];
      return glyph?.chars === chars && glyph.variant === variant && widths[index] > 0
        ? widths[index]
        : original.call(cache, chars, variant);
    };
    for (; index < glyphs.length; index++) {
      const { chars, variant } = glyphs[index];
      cache.get(chars, !!(variant & 1), !!(variant & 2));
    }
  } finally {
    if (wasOwn) cache._measure = original;
    else Reflect.deleteProperty(cache, '_measure');
    for (const span of spans) span.remove();
  }
}

/** Skip small setup writes. Once a screen arrives there is no work on the streaming path. */
export function measureInitialWidths(term: Terminal): { dispose: () => void } {
  let attempts = 0;
  const listener = term.onWriteParsed(() => {
    try {
      const cache = domCache(term);
      if (!cache) return listener.dispose();
      const glyphs = visibleGlyphs(term);
      if (glyphs.length < 24 && ++attempts < 4) return;
      listener.dispose();
      if (glyphs.length >= 24) fill(cache, glyphs);
    } catch {
      // Private renderer details are optional. Never fail a terminal write.
      listener.dispose();
    }
  });
  return listener;
}
