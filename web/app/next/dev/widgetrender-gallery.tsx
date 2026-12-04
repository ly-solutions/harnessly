// One widget drawn by the interface's own renderer and measured (`?dev=widgetrender&w=400&theme=dark#<tree>`):
// `harnessly widget check --render` opens it in a headless browser and reads window.__widgetReport, a JSON string
// {height, findings: [{code, path, message}]}. The tree is the hash, base64url of its UTF-8 JSON.
//
//   W301 the card is wider than its column (something sticks out)    W302 taller than a card may be (480 px)
//   W303 text too faint against its background (under 3:1)              W304 the page failed to draw it
//   W305 the card draws nothing
import '@/next/styles/tokens.css';
import '@/next/styles/base.css';
import '@/next/styles/ui.css';
import '@/next/styles/icons.css';
import '@/next/styles/handoff.css';
import { Component, useEffect, useRef, type ReactNode } from 'react';
import { WidgetTree, type TWidgetNode } from '@/next/features/widgetkit/widget-tree';

interface IFinding {
  code: string;
  path: string;
  message: string;
}

declare global {
  interface Window {
    __widgetReport?: string;
  }
}

const MAX_HEIGHT = 480;
const params = new URLSearchParams(window.location.search);
const WIDTH = Number(params.get('w')) || 400;
const DARK = params.get('theme') === 'dark';
const errors: string[] = [];
window.addEventListener('error', (e) => errors.push(String(e.message)));
window.addEventListener('unhandledrejection', (e) => errors.push(String(e.reason)));
const consoleError = console.error.bind(console);
console.error = (...args: unknown[]) => {
  errors.push(args.map(String).join(' ').slice(0, 200));
  consoleError(...args);
};

const readTree = (): TWidgetNode | null => {
  try {
    const b64 = window.location.hash.slice(1).replace(/-/g, '+').replace(/_/g, '/');
    const bytes = Uint8Array.from(atob(b64), (ch) => ch.charCodeAt(0));
    return JSON.parse(new TextDecoder().decode(bytes)) as TWidgetNode;
  } catch {
    return null;
  }
};

const rgba = (css: string): [number, number, number, number] | null => {
  const m = css.match(/rgba?\(([^)]+)\)/);
  if (!m) return null;
  const p = m[1]
    .split(/[\s,/]+/)
    .filter(Boolean)
    .map(Number);
  return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1];
};

// The canvas resolves any colour (oklch, color-mix) to sRGB, which getComputedStyle may leave as it was written.
const ctx = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
const resolve = (css: string): [number, number, number, number] | null => {
  const direct = rgba(css);
  if (direct || !ctx) return direct;
  ctx.clearRect(0, 0, 1, 1);
  ctx.fillStyle = css;
  ctx.fillRect(0, 0, 1, 1);
  const d = ctx.getImageData(0, 0, 1, 1).data;
  return [d[0], d[1], d[2], d[3] / 255];
};

const lum = ([r, g, b]: number[]) => {
  const c = [r, g, b].map((v) => {
    const s = v / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
};

/** The colour behind an element: its own and its parents' backgrounds laid over each other, down to the page. */
const backdrop = (el: Element): number[] => {
  const layers: [number, number, number, number][] = [];
  for (let n: Element | null = el; n; n = n.parentElement) {
    const c = resolve(getComputedStyle(n).backgroundColor);
    if (c && c[3] > 0) {
      layers.push(c);
      if (c[3] >= 1) break;
    }
  }
  let out = DARK ? [0, 0, 0] : [255, 255, 255];
  for (const [r, g, b, a] of layers.reverse())
    out = [r * a + out[0] * (1 - a), g * a + out[1] * (1 - a), b * a + out[2] * (1 - a)];
  return out;
};

const where = (el: Element, root: Element): string => {
  const parts: string[] = [];
  for (let n: Element | null = el; n && n !== root; n = n.parentElement) {
    const cls = [...n.classList].find((c) => c.startsWith('hx-w-'));
    if (cls) parts.unshift(cls.replace(/^hx-w-/, ''));
  }
  return parts.slice(-3).join('>') || el.tagName.toLowerCase();
};

const measure = (frame: HTMLElement): { height: number; findings: IFinding[] } => {
  const findings: IFinding[] = [];
  const box = frame.getBoundingClientRect();
  const add = (code: string, path: string, message: string) => {
    if (!findings.some((f) => f.code === code && f.path === path)) findings.push({ code, path, message });
  };
  const all = [...frame.querySelectorAll<HTMLElement>('*')];
  for (const el of all) {
    const st = getComputedStyle(el);
    if (st.visibility === 'hidden' || st.opacity === '0' || st.position === 'fixed') continue;
    const r = el.getBoundingClientRect();
    if (r.width && r.right > box.right + 1)
      add(
        'W301',
        where(el, frame),
        `sticks out of a ${WIDTH}px card by ${Math.round(r.right - box.right)}px`,
      );
    const text = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent?.trim());
    if (!text || el.closest('[aria-hidden="true"]')) continue;
    const fg = resolve(st.color);
    if (!fg) continue;
    const bg = backdrop(el);
    const a = fg[3];
    const mixed = [fg[0] * a + bg[0] * (1 - a), fg[1] * a + bg[1] * (1 - a), fg[2] * a + bg[2] * (1 - a)];
    const [hi, lo] = [lum(mixed), lum(bg)].sort((x, y) => y - x);
    const ratio = (hi + 0.05) / (lo + 0.05);
    // 3:1 is where text turns faint to anyone; AA's 4.5:1 for small text is the design's own aim (its tone tokens).
    const need = 3;
    // Disabled controls and placeholders are faint on purpose.
    if (ratio < need && !el.closest(':disabled,[aria-disabled="true"]'))
      add(
        'W303',
        where(el, frame),
        `text «${el.textContent?.trim().slice(0, 24)}» has contrast ${ratio.toFixed(1)}:1, needs ${need}:1`,
      );
  }
  const height = Math.round(frame.scrollHeight);
  if (height > MAX_HEIGHT)
    add(
      'W302',
      'card',
      `the card is ${height}px tall, at most ${MAX_HEIGHT}: fold a list (collapse) or split it`,
    );
  if (height < 8 || (!frame.textContent?.trim() && !frame.querySelector('img,svg,video,canvas')))
    add('W305', 'card', 'the card draws nothing');
  for (const e of errors.slice(0, 3)) add('W304', 'page', e);
  return { height, findings };
};

class Boundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  componentDidCatch(error: unknown) {
    errors.push(String(error));
  }
  render() {
    return this.state.failed ? null : this.props.children;
  }
}

const tree = readTree();

const Render = () => {
  const frame = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // The page's boot screen fades out after the first frame; the picture is taken before that, so it goes at once.
    document.getElementById('hl-boot')?.remove();
    const root = document.documentElement;
    root.dataset.theme = DARK ? 'dark' : 'light';
    root.classList.toggle('dark', DARK);
    root.style.colorScheme = DARK ? 'dark' : 'light';
    let done = false;
    const report = () => {
      if (done || !frame.current) return;
      done = true;
      const out = tree
        ? measure(frame.current)
        : {
            height: 0,
            findings: [{ code: 'W304', path: 'page', message: 'the tree in the address is not JSON' }],
          };
      window.__widgetReport = JSON.stringify(out);
    };
    // After the fonts and two frames, when the card has its size; the pictures may still come, their boxes are set.
    void document.fonts.ready.then(() => requestAnimationFrame(() => requestAnimationFrame(report)));
    const timer = window.setTimeout(report, 3000);
    return () => window.clearTimeout(timer);
  }, []);
  return (
    <div className="hx-root" style={{ padding: 16, background: 'var(--hx-bg-app)', minHeight: '100vh' }}>
      <div ref={frame} style={{ width: WIDTH }} data-testid="widget">
        <Boundary>{tree ? <WidgetTree node={tree} readOnly /> : null}</Boundary>
      </div>
    </div>
  );
};

const WidgetrenderGallery = () => <Render />;

export default WidgetrenderGallery;
