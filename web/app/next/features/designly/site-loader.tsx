// A miniature layout assembles while the board opens. Swap hides it on fast loads.
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { readBridgeMessage } from '@/next/features/designly/page-bridge';
import { LOAD_STAGE, type TLoadStage } from '@/next/features/designly/site-load';
import { usePresence } from '@/next/ui/presence';
import LoaderGuide from './loader-guide';
import { t } from '@/next/i18n';

/** The lines of a usual wait, in turn. */
export const LOADER_LINES = ['next.site.loadDesign', 'next.site.loadPages', 'next.site.loadFiles'] as const;
/** How long a line stays before the next. */
const LINE_MS = 4_000;

/** The line for this moment of the wait: the usual ones go round; a long wait has its own. */
export const loaderLine = (stage: TLoadStage, tick: number): string =>
  stage === LOAD_STAGE.slow ? 'next.site.loadSlow' : LOADER_LINES[tick % LOADER_LINES.length];

// Two agents share the same storefront. Each takes a free element, walks to
// its current handle and moves it. No frame-by-frame React renders.
function Drafting() {
  const surface = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const root = surface.current;
    if (!root || !root.animate || !window.matchMedia || !window.ResizeObserver) return;
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)');
    const agents = root.querySelectorAll<HTMLElement>('[data-worker]');
    const pieces = Array.from(root.querySelectorAll<SVGGElement>('[data-piece]'));
    const running = new Set<Animation>();
    let revision = 0;
    const stop = () => {
      revision++;
      for (const animation of running) animation.cancel();
      running.clear();
    };
    const layout = () => {
      stop();
      const current = revision;
      const w = root.clientWidth,
        h = root.clientHeight;
      if (!w || !h || reduce.matches || document.hidden) return;
      const available = new Set(pieces);
      const move = async (el: Element, frames: Keyframe[], duration: number) => {
        const action = el.animate(frames, { duration, easing: 'cubic-bezier(.42,0,.24,1)' });
        running.add(action);
        try {
          await action.finished;
        } catch {
          return false;
        } finally {
          running.delete(action);
        }
        return current === revision;
      };
      const position = (x: number, y: number) => `translate(${x}px,${y}px)`;
      const work = async (agent: HTMLElement, index: number) => {
        let cursor = position(index ? w * 0.82 : w * 0.13, index ? h * 0.65 : h * 0.32);
        agent.style.transform = cursor;
        while (current === revision) {
          const choices = Array.from(available);
          const piece = choices[Math.floor(Math.random() * choices.length)];
          available.delete(piece);
          const bounds = piece.getBoundingClientRect(),
            area = root.getBoundingClientRect();
          const x = ((bounds.left - area.left + bounds.width * 0.75) * w) / area.width;
          const y = ((bounds.top - area.top + bounds.height * 0.5) * h) / area.height;
          const handle = position(x, y);
          agent.style.transform = handle;
          if (
            !(await move(agent, [{ transform: cursor }, { transform: handle }], 1700 + Math.random() * 1800))
          )
            return;
          const old = piece.style.transform || position(0, 0);
          const prev = new DOMMatrix(old);
          const dx = (Math.random() - 0.5) * 68,
            dy = (Math.random() - 0.5) * 46;
          const next = position(dx, dy);
          cursor = position(x + ((dx - prev.e) * w) / 1280, y + ((dy - prev.f) * h) / 840);
          agent.style.transform = cursor;
          piece.style.transform = next;
          const duration = 1400 + Math.random() * 900;
          const [, done] = await Promise.all([
            move(
              piece,
              [{ transform: old, opacity: 0.65 }, { opacity: 1 }, { transform: next, opacity: 0.65 }],
              duration,
            ),
            move(agent, [{ transform: handle }, { transform: cursor }], duration),
          ]);
          if (!done) return;
          available.add(piece);
        }
      };
      agents.forEach((agent, i) => void work(agent, i));
    };
    const observer = new ResizeObserver(layout);
    observer.observe(root);
    reduce.addEventListener('change', layout);
    document.addEventListener('visibilitychange', layout);
    return () => {
      stop();
      observer.disconnect();
      reduce.removeEventListener('change', layout);
      document.removeEventListener('visibilitychange', layout);
    };
  }, []);
  return (
    <div ref={surface} className="hx-drafting" aria-hidden="true">
      <svg viewBox="0 0 1280 840" preserveAspectRatio="none" fill="currentColor">
        <g data-piece="">
          <path d="M92 93v54m-27-27h54m-46-19 38 38m0-38-38 38" stroke="currentColor" strokeWidth="10" />
          <rect x="134" y="106" width="116" height="28" rx="8" />
        </g>
        <g data-piece="">
          {[0, 1, 2].map((n) => (
            <rect key={n} x={396 + n * 164} y="115" width="112" height="10" rx="5" />
          ))}
        </g>
        <g data-piece="">
          <rect x="1026" y="97" width="181" height="49" rx="24" />
          <circle cx="1176" cy="122" r="13" fill="#14141a" />
        </g>
        <g data-piece="">
          <rect x="86" y="248" width="191" height="12" rx="6" />
          <rect x="86" y="295" width="474" height="49" rx="10" />
          <rect x="86" y="363" width="361" height="49" rx="10" />
        </g>
        <g data-piece="">
          <rect x="86" y="473" width="186" height="56" rx="28" />
          <path d="M215 501h32m-13-13 13 13-13 13" fill="none" stroke="#14141a" strokeWidth="4" />
        </g>
        <g data-piece="" fill="#9b94e4">
          <path d="M934 184l26 43 47-20 1 54 51 9-27 46 37 36-49 20 9 52-52-7-21 49-41-34-41 30-14-50-53 3 12-51-48-25 41-34-22-48 53-4 5-52 45 26z" />
          <path d="M922 234q8 72 77 84-68 5-77 78-8-72-76-78 68-11 76-84" fill="#14141a" />
        </g>
        <g data-piece="" fill="#76cfaf">
          <path d="M1034 372q104-2 119-108 4 101 106 108-102 5-106 107-12-103-119-107" />
        </g>
        <g data-piece="">
          <path
            d="M940 492l55-70 43 52 49-69 45 57"
            fill="none"
            stroke="#e0b996"
            strokeWidth="38"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </g>
        <g data-piece="">
          <rect x="81" y="638" width="312" height="63" rx="14" />
          <rect x="81" y="724" width="185" height="14" rx="7" />
        </g>
        <g data-piece="">
          <rect x="478" y="638" width="312" height="63" rx="14" />
          <rect x="478" y="724" width="100" height="14" rx="7" />
        </g>
        <g data-piece="">
          <rect x="875" y="638" width="315" height="63" rx="14" />
          <rect x="875" y="724" width="155" height="14" rx="7" />
        </g>
      </svg>
      {[1, 2].map((n) => (
        <span key={n} data-worker="">
          {t('next.site.loadAgent', { number: n })}
        </span>
      ))}
    </div>
  );
}

function MiniLayout() {
  return (
    <span className="hx-site-load__mark" aria-hidden="true">
      <span className="hx-site-load__rail" />
      <span className="hx-site-load__grid">
        <span className="hx-site-load__tile" data-tile="image" />
        <span className="hx-site-load__tile" data-tile="chart" />
        <span className="hx-site-load__tile" data-tile="copy" />
        <span className="hx-site-load__tile" data-tile="swatch" />
        <span className="hx-site-load__pointer">
          <span className="hx-site-load__tag">{t('next.site.loadAgent', { number: 1 })}</span>
        </span>
      </span>
      <span className="hx-site-load__pointer hx-site-load__resize">
        <span className="hx-site-load__tag">{t('next.site.loadAgent', { number: 2 })}</span>
      </span>
    </span>
  );
}

export interface LoadIssue {
  title: ReactNode;
  reason: ReactNode;
  details?: string;
  onRetry?: () => void;
  onReport?: (() => void) | null;
  reported?: boolean;
  /** A delivery acknowledgement alone does not mean the agent has started work. */
  repair?: 'sending' | 'working' | 'undelivered';
}

export function SiteLoadError({
  title,
  reason,
  details,
  onRetry,
  onReport,
  reported,
  repair,
  closing = false,
  onDismiss,
}: LoadIssue & { closing?: boolean; onDismiss?: () => void }) {
  const [expanded, toggle] = useState(false);
  const inline = !!onDismiss;
  const automatic = repair === 'sending' || repair === 'working';
  const code =
    expanded && details ? (
      <pre className="hx-site-load__details" tabIndex={0}>
        {details}
      </pre>
    ) : null;
  return (
    <div
      className={inline ? 'hx-site-issue' : 'hx-site-load__summary hx-site-load__failure'}
      role={closing ? undefined : automatic ? 'status' : 'alert'}
      data-repair={repair}
      aria-hidden={closing || undefined}
      data-closing={closing}
    >
      <h3>{title}</h3>
      {inline ? (
        <button
          type="button"
          className="hx-site-issue__close"
          aria-label={t('next.site.loadIssue.close')}
          onClick={onDismiss}
        >
          ×
        </button>
      ) : (
        code || <MiniLayout />
      )}
      <div className="hx-site-load__insight">
        <p className="hx-site-load__hint" key={repair} aria-live="polite">
          {repair ? t('next.site.loadIssue.' + repair) : reason}
        </p>
        {details && (
          <button
            type="button"
            className="hx-site-load__more"
            disabled={closing}
            aria-expanded={expanded}
            onClick={() => toggle(!expanded)}
          >
            {t(expanded ? 'next.site.loadIssue.less' : 'next.site.loadIssue.more')}
            <svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
              <path
                d="m3.5 6 4.5 4.5L12.5 6"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.7"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </button>
        )}
        {inline && code}
        {!automatic && (
          <div className="hx-site-load__actions">
            {onRetry && (
              <button type="button" disabled={closing} onClick={onRetry}>
                <svg
                  width="16"
                  height="16"
                  viewBox="0 0 20 20"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.8"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  aria-hidden="true"
                >
                  <path d="M3 8a7 7 0 1 1 1 7M3 3v5h5" />
                </svg>
                {t('next.load.retry')}
              </button>
            )}
            {onReport && (
              <button type="button" disabled={closing} onClick={onReport}>
                {t('next.site.dev.sendToChat')}
              </button>
            )}
            {reported && <span className="hx-site-load__sent">{t('next.site.loadIssue.sent')}</span>}
          </div>
        )}
      </div>
    </div>
  );
}

const TIPS = [
  'next.site.loadTip.settings',
  'next.site.loadTip.share',
  'next.site.loadTip.device',
  'next.site.loadTip.edit',
  'next.site.loadTip.pages',
  'next.site.loadTip.comment',
  'next.site.loadTip.download',
] as const;

const SiteLoader = ({
  stage,
  onboarding = false,
  editing = false,
  publicView = false,
  progressKey,
  tipIndex,
  failure = null,
}: {
  failure?: LoadIssue | null;
  stage: TLoadStage;
  onboarding?: boolean;
  editing?: boolean;
  publicView?: boolean;
  progressKey?: string;
  tipIndex?: number;
}) => {
  const previous = usePresence(failure, 420);
  const [tick, setTick] = useState(0);
  if (failure && tick !== 0) setTick(0);
  useEffect(() => {
    if (failure) return;
    const timer = window.setInterval(() => setTick((n) => n + 1), LINE_MS);
    return () => window.clearInterval(timer);
  }, [failure]);
  const line =
    editing && tick % 3 === 0 && stage !== LOAD_STAGE.slow
      ? 'next.site.loadEdit'
      : onboarding
        ? loaderLine(stage, tick)
        : stage === LOAD_STAGE.slow
          ? 'next.site.loadSlow'
          : tick % 3 === 0
            ? editing
              ? 'next.site.loadEdit'
              : 'next.site.loadOpening'
            : stage === LOAD_STAGE.resources || tick % 3 === 2
              ? 'next.site.loadFiles'
              : 'next.site.loadPages';
  const tips = publicView
    ? ['next.site.loadTip.device', 'next.site.loadTip.pages', 'next.site.loadTip.full']
    : TIPS;
  const tip = tips[tipIndex ?? Math.floor(tick / 3) % tips.length];
  const status = (
    <span key={line} className="hx-site-load__text">
      {t(line)}
    </span>
  );
  return (
    <div className="hx-site-load" data-failed={!!failure}>
      <Drafting />
      {onboarding ? (
        <div className="hx-site-load__layout">
          <div className="hx-site-load__top">
            <div className="hx-site-load__status" role="status" aria-live="off">
              <span className="hx-site-load__dots" aria-hidden="true">
                <i />
                <i />
                <i />
              </span>
              {status}
            </div>
          </div>
          <LoaderGuide key={progressKey} storageKey={progressKey} />
        </div>
      ) : (
        <div className="hx-site-load__summary hx-site-load__opening" aria-hidden={!!failure}>
          <h3 role="status" aria-live="off">
            {status}
          </h3>
          <MiniLayout />
          <div className="hx-site-load__insight">
            <span className="hx-site-load__kicker">
              <svg width="19" height="19" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
                <path d="M8 3Q9 10 16 11Q9 12 8 19Q7 12 0 11Q7 10 8 3M16 0Q16.5 3.5 20 4Q16.5 4.5 16 8Q15.5 4.5 12 4Q15.5 3.5 16 0" />
              </svg>
              {t('next.site.loadTip.title')}
            </span>
            <p className="hx-site-load__hint">
              <span key={tip}>{t(tip)}</span>
            </p>
          </div>
        </div>
      )}
      {previous.value && <SiteLoadError {...previous.value} closing={!failure} />}
    </div>
  );
};

/**
 * The board as it was last saved, while the editing frame opens: the person sees the design at once and reads it; the
 * active editing session stays on the last good revision. It cannot be clicked: the picks belong to the frame that comes.
 * The copy shows only once its runtime says it is drawn (tk:drawn): until then it is the bare template of the board
 * (`{{ c.title }}`, no styles), never to be seen. A copy that never says so stays unseen, the loader stands.
 */
export const SiteHeld = ({
  src,
  title,
  placeholder = <SiteLoader stage={LOAD_STAGE.opening} />,
}: {
  src: string;
  title: string;
  placeholder?: ReactNode;
}) => {
  const frame = useRef<HTMLIFrameElement>(null);
  /** The address whose copy said it is drawn: a new address is unseen again until its own word. */
  const [drawnFor, setDrawnFor] = useState<string | null>(null);
  const drawn = drawnFor === src;
  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      const win = frame.current?.contentWindow;
      if (!win || event.source !== win) return;
      if (readBridgeMessage(event.data)?.k === 'drawn') setDrawnFor(src);
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [src]);
  return (
    <div className="hx-site-held" data-drawn={drawn}>
      {!drawn && placeholder}
      <iframe
        ref={frame}
        className="hx-site-held__frame"
        src={src}
        title={title}
        tabIndex={-1}
        aria-hidden="true"
      />
    </div>
  );
};

export default SiteLoader;
