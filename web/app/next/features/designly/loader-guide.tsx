import { useEffect, useRef, useState, type CSSProperties } from 'react';
import { locale, t } from '@/next/i18n';

// A complete SiteView with a demo store at 1072 × 604 CSS pixels (captured at 2x).
// Both the camera and the annotation use the same coordinate system.
const W = 1072,
  H = 604;
type Box = readonly [number, number, number, number];
interface Frame {
  picture: string;
  ring: Box | null;
  label: string;
  zoom: number;
  shareFocus?: Box;
}
const frame = (picture: string, label: string, ring: Box, zoom = 2.55): Frame => ({
  picture,
  label,
  ring,
  zoom,
});
const result = (picture: string, label: string, zoom = 1): Frame => ({ picture, label, zoom, ring: null });
const shareStep = (picture: string, label: string, shareFocus: Box, zoom = 1): Frame => ({
  ...result(picture, label, zoom),
  shareFocus,
});
function sequence(ru: boolean) {
  const tools = (name: string, x: number, picture = 'site') => frame(picture, name, [x - 16, 20, 32, 32]);
  const sliders = tools('sliders', 922, 'editor');
  const monitor = frame('site', 'size', [755, 20, 104, 32]);
  const view = result('site', 'view');
  const button: Box = [389, 347, ru ? 137 : 146, 54];

  const light: Box = ru ? [900, 186, 75, 34] : [935, 186, 57, 34];
  return [
    [
      'editor',
      [
        tools('editing', 424, 'editor'),
        frame('ask', 'request', [16, 480, 332, 108], 2.35),
        result('wide', 'result'),
      ],
    ],
    [
      'word',
      [
        frame('editor', 'text', button, 2.4),
        frame('selection', 'typing', button, 2.4),
        frame('word', 'saveText', ru ? [792, 254, 109, 44] : [831, 254, 70, 44], 1.8),
        frame('done', 'saved', [389, 347, ru ? 113 : 126, 54], 1.8),
      ],
    ],
    [
      'note',
      [
        frame('editor', 'pick', [256, 537, 36, 36]),
        result('pick', 'target'),
        result('note', 'prompt'),
        frame('note', 'attach', ru ? [783, 254, 118, 44] : [820, 254, 81, 44], 1.8),
        frame('attached', 'send', [290, 530, 50, 50], 2.2),
        result('wide', 'result'),
      ],
    ],
    [
      'device',
      [
        monitor,
        frame('device', 'phone', [570, 266, 96, 34], 1.63),
        frame('models', 'model', [600, 364, 244, 35], 1.9),
        result('iphone', 'mobile', 1.33),
      ],
    ],
    ['screens', [monitor, frame('device', 'all', [570, 234, 130, 34], 1.63), result('overview', 'compare')]],

    [
      'states',
      [
        sliders,
        frame('settings', 'custom', [290, 530, 50, 50], 2.2),
        frame('full', 'theme', light, 1.88),
        result('day', 'light'),
      ],
    ],
    [
      'pages',
      [
        frame('editor', 'title', [495, 20, ru ? 70 : 85, 32]),
        frame('picker', 'choose', [500, 171, ru ? 100 : 75, 33], 1.8),
        result('basket', 'page'),
      ],
    ],
    [
      'share',
      [
        tools('share', 960, 'editor'),
        shareStep('resource', 'access', [300, 68, 472, 43]),
        shareStep('invite', 'invite', ru ? [444, 82, 333, 61] : [552, 65, 224, 51], 1.18),
        shareStep('restricted', 'restricted', [341, 349, ru ? 166 : 112, 38]),
        shareStep('audience', 'audience', [348, 433, ru ? 232 : 214, 36], 1.22),
        shareStep('rights', 'rights', [549, 400, 224, 84], 1.22),
        shareStep('public', 'link', [293, 545, ru ? 173 : 126, 41]),
      ],
    ],
    ['view', [tools('preview', 392, 'editor'), view, tools('edit', ru ? 144 : 111)]],
    ['comments', [tools('comment', 884), frame('pin', 'discuss', [269, 330, 47, 45], 1.68)]],
    [
      'panel',
      [
        tools('panel', 1036),
        frame('pane', 'layout', [655, 5, ru ? 86 : 95, 35], 1.7),
        frame('thread', 'threads', [ru ? 785 : 793, 57, ru ? 113 : 103, 33], 1.7),
        frame('thread', 'question', [632, 99, ru ? 335 : 314, 68], 1.72),
        result('dialog', 'reply'),
      ],
    ],
    [
      'speed',
      [
        sliders,
        frame('full', 'rate', [898, 111, 48, 32], 1.72),
        frame('rates', 'slow', [972, 111, 64, 32], 1.72),
        result('editor', 'flight'),
      ],
    ],
    [
      'save',
      [
        tools('more', 998),
        frame('more', 'download', [731, 136, ru ? 104 : 119, 37], 1.84),
        frame('formats', 'formats', [751, 267, ru ? 186 : 184, 37], 1.38),
      ],
    ],
  ] as const;
}
const lessons = sequence(true),
  english = sequence(false);
const groups = [
  ['basics', 0, 3],
  ['tools', 3, 7],
  ['team', 7, 11],
  ['extras', 11, lessons.length],
] as const;
const shots = import.meta.glob<string>('./loader-shots/*/*.webp', {
  eager: true,
  query: '?url',
  import: 'default',
});

function screenshot(lang: string, picture: string) {
  return shots[`./loader-shots/${lang}/${picture}.webp`];
}

// Keep the target and the end of the arrow coincident at any viewport size.
function camera({ ring, zoom: requested, picture, label, shareFocus }: Frame) {
  if (shareFocus) {
    const y = label === 'invite' ? 0 : (1 - requested) * H;
    return {
      style: {
        '--focus': `translate(${(1 - requested) * 50}%,${(y / H) * 100}%) scale(${requested})`,
      } as CSSProperties,
    };
  }
  if (label === 'target' || label === 'prompt') {
    const focus = label === 'target' ? [-365, -132, 1.34] : [-648, -223, 1.8];
    return {
      style: {
        '--focus': `translate(${(focus[0] / W) * 100}%,${(focus[1] / H) * 100}%) scale(${focus[2]})`,
      } as CSSProperties,
    };
  }
  if (picture === 'dialog')
    return { style: { '--focus': 'translate(-14%, -80%) scale(1.8)' } as CSSProperties };
  if (!ring)
    return {
      style: {
        '--focus': `translate(${(1 - requested) * 50}%,${(1 - requested) * 47}%) scale(${requested})`,
      } as CSSProperties,
    };
  const [x, y, rw, rh] = ring;
  const rate = label === 'rate' || label === 'slow';
  const above = y < 45 || rate || label === 'threads';
  const side =
    !above && ['thread', 'more', 'formats', 'device', 'models', 'full', 'picker'].includes(picture);
  const zoom = above ? Math.min(requested, 2.2) : requested;
  // Keep the entire open list in shot, including the siblings of the selected item.
  const menuOffsets: Record<string, [number, number]> = {
    more: [W * (1 - zoom), 0],
    formats: [W * (1 - zoom), -16],
    device: [-383, -256],
    models: [-598, -438],

    thread: [W * (1 - zoom), 0],
    full: [W * (1 - zoom), 0],
    rates: [W * (1 - zoom), 0],
    picker: [-490, 0],
    settings: [0, -924],
    attached: [0, -929],
    note: [-648, -223],
    pin: [-93, -381],
    word: [-648, -223],
  };
  const [dx, offsetY] = menuOffsets[picture] ?? [
    Math.max(W * (1 - zoom), Math.min(0, W / 2 - (x + rw / 2) * zoom)),
    Math.min(0, 200 - (y + rh / 2) * zoom),
  ];
  const dy = above ? (rate ? 102 : 158) : offsetY;
  const a = dx + x * zoom,
    b = dy + y * zoom,
    c = rw * zoom,
    d = rh * zoom;
  const pt = (u: number, v: number) => [a + c * u, b + d * v].join(' ');
  const loop = `M${pt(0.73, 0.03)} C${pt(0.43, -0.02)} ${pt(0.01, 0)} ${pt(0.01, 0.44)} S${pt(0.16, 1.04)} ${pt(0.56, 0.99)} C${pt(0.89, 0.97)} ${pt(1, 0.93)} ${pt(0.99, 0.44)} C${pt(0.98, 0.04)} ${pt(0.81, 0)} ${pt(0.49, 0.04)} Q${pt(0.32, 0.05)} ${pt(0.24, 0.12)}`;
  // Put toolbar notes above the chrome and route around the outside of menus.
  const u = a + 0.56 * c;
  const anchor = Math.max(355, Math.min(717, u));
  const startX = picture === 'thread' ? 207 : Math.max(321, Math.min(a - 135, 390));
  const tip = above ? pt(0.49, 0.04) : side ? pt(0.01, 0.44) : pt(0.56, 0.99);
  const stem = above
    ? `M${anchor} 96 Q${a + 0.49 * c} 100 ${tip}`
    : side
      ? `M${startX} 475 Q${startX} ${b + 0.44 * d} ${tip}`
      : `M${anchor} 478 C${anchor - 65} 447 ${u} ${b + d + 60} ${tip}`;
  const head = above
    ? `M${tip} l-13 -21 M${tip} l14 -22`
    : side
      ? `M${tip} l-22 -13 M${tip} l-22 13`
      : `M${tip} l-13 22 M${tip} l14 20`;
  const style = {
    '--note-x': `${((side ? Math.max(336, startX) : anchor) / W) * 100}%`,
    '--note-y': above ? '1%' : '84%',
    '--magnify': zoom,
    '--focus': `translate(${(dx / W) * 100}%,${(dy / H) * 100}%) scale(${zoom})`,
    '--overview': `translate(${(-dx / zoom / W) * 100}%,${(-dy / zoom / H) * 100}%) scale(${1 / zoom})`,
  } as CSSProperties;
  return { style, loop, stem, head };
}
// The sticker follows the same arc on both runs. Only its travel time changes.
function Flight({ lang }: { lang: string }) {
  const src = screenshot(lang, 'editor');
  const [slow, change] = useState(false);
  const [manual, choose] = useState(false);
  const [ready, load] = useState(false);
  return (
    <div className="hx-guide__stage hx-guide__flight" data-manual={manual}>
      <div className="hx-guide__shot">
        <img alt={t('next.site.guide.sketch.flight')} src={src} draggable={false} onLoad={() => load(true)} />
        {ready && (
          <svg viewBox="0 0 1072 604" aria-hidden="true">
            <g
              key={String(slow)}
              data-slow={slow}
              onAnimationEnd={() => {
                if (!manual) change(!slow);
              }}
            >
              <path
                fill="#704cdc"
                stroke="#fff9ef"
                strokeWidth="4"
                strokeLinejoin="round"
                d="M0 -34 9 -23 24 -25 24 -10 35 0 24 10 24 25 9 23 0 34 -9 23 -24 25 -24 10 -35 0 -24 -10 -24 -25 -9 -23Z"
              />
              <path fill="#fff3c9" d="M-19 0Q-3 -3 0 -19Q3 -3 19 0Q3 3 0 19Q-3 3 -19 0" />
            </g>
          </svg>
        )}
      </div>
      <div className="hx-guide__rates">
        {[false, true].map((value) => (
          <button
            type="button"
            key={String(value)}
            aria-pressed={slow === value}
            onClick={() => {
              choose(true);
              change(value);
            }}
          >
            {value ? (lang === 'ru' ? '0,5×' : '0.5×') : '1×'}
          </button>
        ))}
      </div>
    </div>
  );
}

// The picker in the board bridge labels the element under the pointer.
function Annotation({ label, lang, paused }: { label: string; lang: string; paused: boolean }) {
  const width = lang === 'ru' ? 125 : 132;
  const typing = label === 'prompt';
  const picking = label === 'target';
  const message = t('next.site.guide.request');
  const [length, show] = useState(() =>
    typing && !window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches ? 0 : message.length,
  );
  const typed = useRef(0);
  useEffect(() => {
    if (
      paused ||
      typed.current >= message.length ||
      !typing ||
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    )
      return;
    let timer = window.setTimeout(next, typed.current ? 95 : 1550);
    function next() {
      show(++typed.current);
      if (typed.current < message.length) timer = window.setTimeout(next, 95);
    }
    return () => window.clearTimeout(timer);
  }, [typing, message, paused]);
  const boxes: readonly [string, string, Box][] = [
    ['i', 'Catalog', [365, 494, 221, 100]],
    ['main', 'Storefront', [365, 134, 694, 340]],
    ['svg', 'Stickers', [739, 169, 290, 270]],
    ['h1', 'Product', [395, 244, 300, 82]],
    ['button', 'Product', [395, 353, width, 42]],
  ];
  return (
    <svg className="hx-guide__annotation" viewBox="0 0 1072 604" aria-hidden="true">
      {picking &&
        boxes.map(([tag, component, [x, y, w, h]]) => (
          <g key={tag} data-hover={tag} transform={`translate(${x} ${y})`}>
            <rect
              width={w}
              height={h}
              fill="#8b5cf61f"
              stroke="#8b5cf6"
              strokeWidth="2"
              strokeDasharray="4 3"
            />
            <rect
              y="-23"
              width={(component.length + tag.length) * 8 + 28}
              height="23"
              rx="3"
              fill="#8b5cf6"
            />
            <text x="7" y="-6" fontSize="14" fontWeight="500" fill="white">
              {component} · {tag}
            </text>
          </g>
        ))}
      <g className="hx-guide__selected">
        <rect
          x="392"
          y="350"
          width={width + 6}
          height="48"
          rx="3"
          fill="#8b5cf61f"
          stroke="#7845ec"
          strokeWidth="3"
        />
        <circle cx="394" cy="350" r="13" fill="#7041dd" stroke="#fff" strokeWidth="2" />
        <text x="394" y="355" fontSize="15" fontWeight="600" fill="white" textAnchor="middle">
          1
        </text>
      </g>
      {typing && (
        <g>
          <rect x="574" y="178" width="234" height="31" fill="#201f24" />
          <text x="578" y="198" fontWeight="400" fontSize="14" fill="white">
            {message.slice(0, length)}
            <tspan className="hx-guide__caret">│</tspan>
          </text>
        </g>
      )}
      <g className="hx-guide__pointer">
        <circle r="19" fill="#ad91ff99" stroke="#fff" strokeWidth="2" />
        <path
          d="M0 0L9 35L17 23L32 20Z"
          fill="#6038c9"
          stroke="#fff"
          strokeWidth="3"
          strokeLinejoin="round"
        />
      </g>
    </svg>
  );
}

function EditResult({ lang, annotated }: { lang: string; annotated: boolean }) {
  return (
    <span className="hx-guide__response" aria-hidden="true">
      <img alt="" src={screenshot(lang, 'editor')} />
      <span className="hx-guide__exchange">
        <span>{t(annotated ? 'next.site.guide.request' : 'next.site.guide.directRequest')}</span>
        <span className="hx-guide__working">{t('next.site.guide.working')}</span>
        <span className="hx-guide__finished">{t('next.site.guide.finished')}</span>
      </span>
    </span>
  );
}

interface PageTurn {
  backward: boolean;
  crop: CSSProperties;
  mask: CSSProperties;
}

// Horizontal input belongs to the guide. React's delegated wheel and touch
// handlers are passive, so cancel the native pan on the guide itself.
function useGuideGestures() {
  const section = useRef<HTMLElement>(null);
  useEffect(() => {
    const node = section.current;
    if (!node) return;
    let start: Touch | undefined;
    const begin = (e: TouchEvent) => {
      start = e.touches.length === 1 ? e.touches[0] : undefined;
    };
    const move = (e: TouchEvent) => {
      if (!start || e.touches.length !== 1 || !e.cancelable) return;
      const point = e.touches[0];
      if (Math.abs(point.clientX - start.clientX) > Math.abs(point.clientY - start.clientY))
        e.preventDefault();
    };
    const wheel = (e: WheelEvent) => {
      if (e.cancelable && !e.ctrlKey && Math.abs(e.deltaX) > Math.abs(e.deltaY)) e.preventDefault();
    };
    node.addEventListener('touchstart', begin, { passive: true });
    node.addEventListener('touchmove', move, { passive: false });
    node.addEventListener('wheel', wheel, { passive: false });
    return () => {
      node.removeEventListener('touchstart', begin);
      node.removeEventListener('touchmove', move);
      node.removeEventListener('wheel', wheel);
    };
  }, []);
  return section;
}

function Sketch({
  frame,
  lang,
  opening,
  annotated,
  paused,
  turn,
  onTurnEnd,
}: {
  paused: boolean;
  turn: PageTurn | null;
  onTurnEnd: () => void;
  frame: Frame;
  lang: string;
  opening: boolean;
  annotated: boolean;
}) {
  const { style, loop, stem, head } = camera(frame);
  const { picture, label } = frame;
  const src = screenshot(lang, picture);
  const note = t('next.site.guide.sketch.' + label);
  const [ready, setReady] = useState('');
  const loaded = ready === src;
  const [focused, setFocused] = useState<Frame | null>(null);
  const remaining = useRef(2600);
  useEffect(() => {
    remaining.current = 2600;
    return () => setFocused(null);
  }, [frame]);
  useEffect(() => {
    if (!opening || !loaded || paused || focused === frame) return;
    const start = performance.now();
    const timer = window.setTimeout(() => setFocused(frame), remaining.current);
    return () => {
      window.clearTimeout(timer);
      remaining.current = Math.max(0, remaining.current - (performance.now() - start));
    };
  }, [opening, loaded, frame, paused, focused]);
  // Only the old bitmap crosses the seam. Selection marks belong to the new step.
  return (
    <span
      className="hx-guide__sketch"
      data-wide={focused !== frame}
      data-detail={label}
      data-sharing={!!frame.shareFocus}
      data-result={!frame.ring}
      data-opening={opening}
      data-loaded={loaded}
      style={style}
    >
      {turn && (
        <span
          key={src}
          className="hx-guide__turn"
          aria-hidden="true"
          data-backward={turn.backward}
          data-loaded={loaded}
          style={turn.mask}
          onAnimationEnd={onTurnEnd}
        >
          <span style={turn.crop} />
        </span>
      )}
      <span className="hx-guide__shot">
        <span className="hx-guide__plane">
          {!loaded && ready && <img key={ready} alt="" draggable={false} src={ready} />}
          <img key={src} alt={note} draggable={false} src={src} onLoad={() => setReady(src)} />
          {loaded && frame.shareFocus && (
            <svg key={'share-' + label} viewBox="0 0 1072 604" className="hx-guide__share" aria-hidden="true">
              <rect
                x={frame.shareFocus[0]}
                y={frame.shareFocus[1]}
                width={frame.shareFocus[2]}
                height={frame.shareFocus[3]}
                rx="12"
              />
            </svg>
          )}
          {loaded && ['target', 'prompt', 'attach'].includes(label) && (
            <Annotation key={label} label={label} lang={lang} paused={paused} />
          )}
          {loaded && label === 'result' && <EditResult lang={lang} annotated={annotated} />}
          {loaded && label === 'text' && (
            <svg className="hx-guide__annotation" viewBox="0 0 1072 604" aria-hidden="true">
              <g className="hx-guide__text-pointer">
                <path
                  d="M0 0L8 30L15 20L27 17Z"
                  fill="#6044c8"
                  stroke="white"
                  strokeWidth="2.5"
                  strokeLinejoin="round"
                />
              </g>
            </svg>
          )}
          {loaded && label === 'typing' && (
            <svg className="hx-guide__typing" viewBox="0 0 1072 604" aria-hidden="true">
              <rect x="395" y="353" width={lang === 'ru' ? 125 : 136} height="42" rx="21" fill="#241a35" />
              <text x="417" y="378.5" fill="white" fontSize="14" fontWeight="600">
                {(lang === 'ru' ? 'Купить' : 'Buy now').split('').map((letter, i) => (
                  <tspan key={i} style={{ animationDelay: 1.55 + i * 0.21 + 's' }}>
                    {letter}
                  </tspan>
                ))}
              </text>
              <path stroke="white" strokeWidth="1.3" d="M417 365v18" />
            </svg>
          )}
          {loaded && frame.ring && (
            <svg key={'ink-' + label} className="hx-guide__ink" viewBox="0 0 1072 604" aria-hidden="true">
              <path className="hx-guide__loop" pathLength="1" d={loop} />
              {[
                'question',
                'discuss',
                'threads',
                'pick',
                'send',
                'saveText',
                'text',
                'theme',
                'choose',
                'rate',
                'download',
              ].includes(label) && (
                <circle
                  className="hx-guide__tap"
                  cx={frame.ring[0] + frame.ring[2] / 2}
                  cy={frame.ring[1] + frame.ring[3] / 2}
                  r="14"
                />
              )}
            </svg>
          )}
        </span>
      </span>
      {loaded && frame.ring && (
        <span key={label} className="hx-guide__figure">
          <svg className="hx-guide__ink" viewBox="0 0 1072 604" aria-hidden="true">
            <path pathLength="1" className="hx-guide__stem" d={stem} />
            <path className="hx-guide__headstroke" d={head} />
          </svg>
          <span className="hx-guide__scribble">{note}</span>
        </span>
      )}
    </span>
  );
}

// Persist the identity of the step, not a position that can shift as lessons change.
function resumeGuide(storageKey?: string) {
  if (storageKey)
    try {
      const id = localStorage.getItem(storageKey);
      for (const [index, [topic, frames]] of lessons.entries()) {
        const frameIndex = frames.findIndex((f) => topic + '/' + f.label === id);
        if (frameIndex >= 0) return { index, frameIndex };
      }
    } catch {
      /* Storage can be blocked. */
    }
  return { index: 0, frameIndex: 0 };
}

export default function LoaderGuide({ storageKey }: { storageKey?: string }) {
  const [{ index, frameIndex }, seek] = useState(() => resumeGuide(storageKey));
  const section = useGuideGestures();
  const [turn, setTurn] = useState<PageTurn | null>(null);
  const [menu, setMenu] = useState(false);
  const [mode, setMode] = useState<'playing' | 'paused' | 'manual'>('playing');
  const paused = mode !== 'playing';
  const frozen = mode === 'paused';
  const [hoverHold, hold] = useState(false);
  const hoverTimer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(hoverTimer.current), []);
  function releaseHover() {
    window.clearTimeout(hoverTimer.current);
    hold(false);
  }
  // One brief hold on entry. Moving between tracks never extends it.
  function enterGuide(pointerType: string) {
    if (pointerType !== 'mouse' || paused || menu) return;
    window.clearTimeout(hoverTimer.current);
    hold(true);
    hoverTimer.current = window.setTimeout(() => hold(false), 750);
  }
  useEffect(() => {
    if (!frozen) return;
    // CSS play state handles keyframes. The camera also has live transitions.
    const running =
      section.current
        ?.querySelector('.hx-guide__stage')
        ?.getAnimations?.({ subtree: true })
        .filter((a) => a.playState === 'running') ?? [];
    running.forEach((a) => a.pause());
    return () =>
      running.forEach((a) => {
        if (a.playState === 'paused') a.play();
      });
  }, [frozen, section]);
  const touch = useRef<{ x: number; y: number } | null>(null);
  const handledTouch = useRef(false);
  const lastSwipe = useRef(-Infinity);
  const menuButton = useRef<HTMLButtonElement>(null);
  // Keep the last readable label while the pointer crosses intermediate tracks.
  const [hint, setHint] = useState<number | null>(null);
  const hintTimer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(hintTimer.current), []);
  const previewTopic = (next: number | null) => {
    window.clearTimeout(hintTimer.current);
    if (next === null) setHint(null);
    else hintTimer.current = window.setTimeout(() => setHint(next), 95);
  };
  const lang = locale() === 'ru' ? 'ru' : 'en';
  const [key, frames] = (lang === 'ru' ? lessons : english)[index];
  const detail = frames[frameIndex].label;
  useEffect(() => {
    if (!storageKey) return;
    try {
      localStorage.setItem(storageKey, key + '/' + detail);
    } catch {
      /* Session-only playback. */
    }
  }, [storageKey, key, detail]);
  const flight = detail === 'flight';
  const duration = flight
    ? 10
    : detail === 'target'
      ? 6.8
      : detail === 'result'
        ? 4
        : frameIndex === 0
          ? 7
          : 5.5;
  const drag = useRef<{ x: number; y: number } | null>(null);
  const wheel = useRef({ at: -Infinity, delta: 0, advanced: false });
  const [hidden, hide] = useState(false);
  useEffect(() => {
    const sync = () => hide(document.hidden);
    sync();
    document.addEventListener('visibilitychange', sync);
    return () => document.removeEventListener('visibilitychange', sync);
  }, []);
  function jump(n: number, part = 0) {
    releaseHover();
    // A manually selected demonstration can run without restarting autoplay.
    if (paused) setMode('manual');
    if (menu) menuButton.current?.focus({ preventScroll: true });
    setMenu(false);
    const next = (n + lessons.length) % lessons.length;
    const from = frames[frameIndex];
    const to = lessons[next][1][part];
    // For a different view, freeze only the bitmap at its actual zoom (a swipe
    // can interrupt a zoom). Related steps keep their continuous camera move.
    const plane = section.current?.querySelector<HTMLElement>('.hx-guide__plane');
    const bitmap = plane?.querySelector<HTMLImageElement>('img');
    if (
      plane &&
      bitmap &&
      !paused &&
      from.picture !== to.picture &&
      !(from.shareFocus && to.shareFocus) &&
      (index !== next || !from.ring || !to.ring) &&
      !flight &&
      to.label !== 'flight' &&
      window.matchMedia?.('(prefers-reduced-motion: no-preference)')?.matches
    ) {
      const current = getComputedStyle(plane);
      const shot = getComputedStyle(plane.parentElement!);
      setTurn({
        backward: n < index || (n === index && part < frameIndex),
        crop: {
          width: current.width,
          height: current.height,
          left: current.left,
          translate: current.translate,
          transform: current.transform,
          backgroundImage: `url("${bitmap.src}")`,
        },
        mask: { height: shot.height, maskImage: shot.maskImage, maskSize: shot.maskSize },
      });
    } else setTurn(null);
    seek({ index: next, frameIndex: part });
  }
  const step = (by: number) => {
    const part = frameIndex + by;
    if (part < 0) jump(index - 1, lessons[(index + lessons.length - 1) % lessons.length][1].length - 1);
    else if (part >= frames.length) jump(index + 1);
    else jump(index, part);
  };
  const swipe = (dx: number, dy: number) => {
    if (menu || Math.abs(dx) < 34 || Math.abs(dx) < Math.abs(dy) * 1.5) return false;
    handledTouch.current = true;
    step(dx < 0 ? 1 : -1);
    return true;
  };
  const words = (part: string) => t('next.site.guide.' + part);
  return (
    <section
      className="hx-guide"
      ref={section}
      data-hidden={hidden}
      data-paused={paused}
      data-frozen={frozen}
      data-hold={hoverHold}
      onPointerEnter={(e) => enterGuide(e.pointerType)}
      onPointerLeave={releaseHover}
      aria-label={words('label')}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && menu) {
          e.stopPropagation();
          menuButton.current?.focus({ preventScroll: true });
          setMenu(false);
          return;
        }
        if (!menu && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
          e.stopPropagation();
          e.preventDefault();
          step(e.key === 'ArrowRight' ? 1 : -1);
        }
      }}
      onTouchCancel={() => {
        touch.current = null;
      }}
      onPointerDown={(e) => {
        handledTouch.current = false;
        if (!menu && e.pointerType === 'mouse' && e.button === 0) {
          drag.current = { x: e.clientX, y: e.clientY };
        }
      }}
      onPointerUp={(e) => {
        const start = drag.current;
        drag.current = null;
        if (start && e.pointerType === 'mouse') swipe(e.clientX - start.x, e.clientY - start.y);
      }}
      onPointerCancel={() => {
        drag.current = null;
      }}
      onWheel={(e) => {
        if (menu || e.ctrlKey || Math.abs(e.deltaX) <= Math.abs(e.deltaY) * 1.5) return;
        const w = wheel.current;
        if (e.timeStamp - w.at > 180) {
          w.delta = 0;
          w.advanced = false;
        }
        w.at = e.timeStamp;
        w.delta += e.deltaX;
        if (!w.advanced && Math.abs(w.delta) >= 45) {
          w.advanced = true;
          step(w.delta > 0 ? 1 : -1);
        }
      }}
      onTouchStart={(e) => {
        handledTouch.current = false;
        const t = e.touches[0];
        touch.current = e.touches.length === 1 ? { x: t.clientX, y: t.clientY } : null;
      }}
      onTouchEnd={(e) => {
        const start = touch.current;
        touch.current = null;
        if (!start || !e.changedTouches.length) return;
        const last = e.changedTouches[0],
          dx = last.clientX - start.x;
        if (swipe(dx, last.clientY - start.y)) {
          lastSwipe.current = e.timeStamp;
        } else if (e.timeStamp - lastSwipe.current < 450 && Math.hypot(dx, last.clientY - start.y) < 8) {
          // Chrome can discard the click right after a fling. Handle this tap once
          // and ignore any subsequent synthetic mouse click for the same gesture.
          const button = e.target instanceof Element ? e.target.closest('button') : null;
          if (button) {
            handledTouch.current = true;
            button.click();
          }
        }
      }}
      onClickCapture={(e) => {
        if (handledTouch.current && e.detail) {
          e.stopPropagation();
          handledTouch.current = false;
        }
      }}
    >
      <div className="hx-guide__head">
        <button type="button" ref={menuButton} aria-expanded={menu} onClick={() => setMenu(!menu)}>
          <svg width="19" height="16" viewBox="0 0 19 16" aria-hidden="true">
            <path d="M1 3h1m4 0 11-.5M1 8h1m4 0 10-.4M1 13h1m4 0 11-.5" />
          </svg>
          {words(menu ? 'close' : 'contents')}
        </button>
      </div>
      {menu ? (
        <div className="hx-guide__catalog">
          {groups.map(([group, start, end]) => (
            <div key={group}>
              <div>{words(group)}</div>
              {lessons.slice(start, end).map(([name], i) => (
                <button
                  type="button"
                  key={name}
                  aria-current={start + i === index ? 'step' : undefined}
                  onClick={() => jump(start + i)}
                >
                  <span>{String(start + i + 1).padStart(2, '0')}</span>
                  {words(name + '.title')}
                </button>
              ))}
            </div>
          ))}
        </div>
      ) : (
        <>
          <div className="hx-guide__lesson">
            <h3 key={key} aria-live="polite">
              {words(key + '.title')}
            </h3>
            {flight ? (
              <Flight lang={lang} />
            ) : (
              <button
                type="button"
                className="hx-guide__stage"
                aria-label={words('frame')}
                onClick={() => step(1)}
              >
                <Sketch
                  paused={frozen}
                  turn={turn}
                  onTurnEnd={() => setTurn(null)}
                  annotated={key === 'note'}
                  opening={frameIndex === 0}
                  frame={frames[frameIndex]}
                  lang={lang}
                />
              </button>
            )}
            <p key={key + frameIndex} aria-live="polite">
              {words(key + '.step' + (frameIndex + 1))}
            </p>
          </div>
          <div className="hx-guide__controls">
            <div
              className="hx-guide__nav"
              data-previewing={hint !== null || undefined}
              onPointerLeave={() => previewTopic(null)}
              onPointerCancel={() => previewTopic(null)}
            >
              {lessons.map(([topic], i) => (
                <button
                  type="button"
                  key={topic}
                  aria-label={words(topic + '.title')}
                  aria-current={i === index ? 'step' : undefined}
                  data-past={i < index}
                  data-preview={hint === i || undefined}
                  onPointerEnter={(event) => {
                    if (event.pointerType !== 'touch') previewTopic(i);
                  }}
                  onClick={() => jump(i)}
                >
                  <span className="hx-guide__topic" aria-hidden="true">
                    {words(topic + '.short')
                      .split(' ')
                      .map((word, position) => (
                        <span
                          key={position}
                          style={{ '--stagger': Math.min(position, 5) * 38 + 'ms' } as CSSProperties}
                        >
                          {position > 0 ? ' ' : ''}
                          {word}
                        </span>
                      ))}
                  </span>
                  <span className="hx-guide__track">
                    {i === index && (
                      <i
                        key={frameIndex}
                        style={
                          {
                            '--from': frameIndex / frames.length,
                            '--to': (frameIndex + 1) / frames.length,
                            animationDuration: duration + 's',
                          } as CSSProperties
                        }
                        onAnimationEnd={() => step(1)}
                      />
                    )}
                  </span>
                </button>
              ))}
            </div>
            <button
              type="button"
              className="hx-guide__pause"
              aria-label={words(paused ? 'resume' : 'pause')}
              onClick={() => {
                releaseHover();
                setMode(paused ? 'playing' : 'paused');
              }}
            >
              <svg width="18" height="18" viewBox="0 0 18 18" fill="currentColor" aria-hidden="true">
                {paused ? (
                  <path d="M4 3Q4 1.8 5.2 2.5L15 8.3Q16.2 9 15 9.7L5.2 15.5Q4 16.2 4 15Z" />
                ) : (
                  <>
                    <rect x="4" y="3" width="3.5" height="12" rx="1" />
                    <rect x="10.5" y="3" width="3.5" height="12" rx="1" />
                  </>
                )}
              </svg>
            </button>
          </div>
        </>
      )}
    </section>
  );
}
