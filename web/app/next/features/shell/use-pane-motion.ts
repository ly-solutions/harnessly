import { useLayoutEffect, useRef, type RefObject } from 'react';
import { PHONE_QUERY } from '@/next/features/shell/gestures';
import { SIDE_MOTION_EASING, SIDE_MOTION_MS } from '@/next/features/shell/use-side-motion';

/** The content's fade-in while the pane goes to its whole width and back: shorter than the edge's slide. */
const PANE_FADE_MS = 180;

/** The phone's sheet leaves by its own CSS motion (styles/shell.css), this long. */
const SHEET_EXIT_MS = 300;

/** The scroll box of the chat and the field centre in the stage: they go half the way, as the window does in the sidebar's slide. */
const CENTRED = '.hx-feed, .hx-dock, .hx-hello';
/** The column at the stage's top right keeps its distance from the pane's edge: it goes the whole way. */
const BESIDE = '.hx-side';
/** The header's buttons that stay (the bell, a new chat) stand at the pane's edge as it moves. */
const HEADER_END = '.hx-header__end';

const reduced = (): boolean => matchMedia('(prefers-reduced-motion: reduce)').matches;
const phone = (): boolean => matchMedia(PHONE_QUERY).matches;

export interface PaneGeometry {
  span: number;
  wideSpan: number;
}

/** Give the frame queued after the commit time to start before unmounting. */
export const paneExitMs = (): number => {
  if (phone()) return SHEET_EXIT_MS;
  return reduced() ? 0 : SIDE_MOTION_MS + 80;
};

interface Shift {
  animation: Animation;
  from: number;
  to: number;
}

const position = ({ animation, from, to }: Shift): number => {
  const progress = animation.effect?.getComputedTiming().progress ?? 0;
  return from + (to - from) * progress;
};

interface Slide {
  pane: Shift;
  chat: Map<HTMLElement, Shift>;
  finished: boolean;
}

/** Animate the previous layout, then let the chat occupy its new width once. */
const usePaneMotion = (
  pane: RefObject<HTMLElement | null>,
  open: boolean,
  geometry: RefObject<PaneGeometry>,
  layoutOpen: boolean,
  delayedLayout: boolean,
  onSettled: (open: boolean) => void,
): void => {
  const previous = useRef(open);
  const frame = useRef(0);
  const running = useRef<Slide | null>(null);

  useLayoutEffect(() => {
    if (previous.current === open) return;
    previous.current = open;
    const paneEl = pane.current;
    const stage = paneEl?.closest<HTMLElement>('.hx-main__body');
    cancelAnimationFrame(frame.current);
    const cancel = (slide: Slide | null) => {
      slide?.pane.animation.cancel();
      slide?.chat.forEach(({ animation }) => animation.cancel());
    };
    const { span, wideSpan } = geometry.current;
    if (!paneEl || !stage || phone() || reduced() || span <= 0) {
      cancel(running.current);
      running.current = null;
      paneEl?.removeAttribute('data-panim');
      onSettled(open);
      return;
    }

    const away = paneEl.dataset.max === 'true' && wideSpan > 0 ? wideSpan : span;
    const moving = running.current !== null && !running.current.finished;
    paneEl.setAttribute('data-panim', open && !moving ? 'pending' : 'true');
    frame.current = requestAnimationFrame(() => {
      paneEl.setAttribute('data-panim', 'true');
      const current = running.current;
      const sliding = current !== null && !current.finished;
      const paneFrom = sliding ? position(current.pane) : open ? away : 0;
      const parts = Array.from(
        stage.querySelectorAll<HTMLElement>(`${CENTRED}, ${BESIDE}, ${HEADER_END}`),
        (el) => {
          const motion = sliding ? current.chat.get(el) : undefined;
          const now = motion ? position(motion) : 0;
          const shift = (el.matches(CENTRED) ? 0.5 : 1) * span;
          const from = delayedLayout ? now : now + (open ? shift : -shift);
          const to = delayedLayout && layoutOpen !== open ? (open ? -shift : shift) : 0;
          return { el, from, to };
        },
      );
      cancel(current);
      const timing: KeyframeAnimationOptions = {
        duration: SIDE_MOTION_MS,
        easing: SIDE_MOTION_EASING,
        fill: 'both',
      };
      const chat = new Map(
        parts.map(({ el, from, to }) => [
          el,
          {
            from,
            to,
            animation: el.animate([{ translate: `${from}px 0` }, { translate: `${to}px 0` }], timing),
          },
        ]),
      );
      const paneTo = open ? 0 : away;
      const slide: Slide = {
        pane: {
          from: paneFrom,
          to: paneTo,
          animation: paneEl.animate(
            [{ transform: `translateX(${paneFrom}px)` }, { transform: `translateX(${paneTo}px)` }],
            timing,
          ),
        },
        chat,
        finished: false,
      };
      running.current = slide;
      void slide.pane.animation.finished.then(
        () => {
          if (running.current !== slide) return;
          slide.finished = true;
          paneEl.removeAttribute('data-panim');
          if (open) slide.pane.animation.cancel();
          if (!delayedLayout || layoutOpen === open) {
            chat.forEach(({ animation }) => animation.cancel());
          }
          onSettled(open);
        },
        () => undefined,
      );
    });
  }, [open, pane, geometry, layoutOpen, delayedLayout, onSettled]);

  useLayoutEffect(() => {
    const slide = running.current;
    if (slide?.finished) slide.chat.forEach(({ animation }) => animation.cancel());
  }, [layoutOpen]);

  useLayoutEffect(
    () => () => {
      cancelAnimationFrame(frame.current);
      const slide = running.current;
      slide?.pane.animation.cancel();
      slide?.chat.forEach(({ animation }) => animation.cancel());
      running.current = null;
      pane.current?.removeAttribute('data-panim');
    },
    [pane],
  );
};

export default usePaneMotion;

const inset = (left: number): string => `inset(0px 0px 0px ${left}px round 16px)`;

/** Move the edge at compositor speed while keeping the wider box available. */
export const usePaneMax = (
  pane: RefObject<HTMLElement | null>,
  maxed: boolean,
  mounted: boolean,
  geometry: RefObject<PaneGeometry>,
): void => {
  const previous = useRef(maxed);
  const frame = useRef(0);
  const running = useRef<{ edge: Shift; fade: Animation | null; box: number } | null>(null);

  useLayoutEffect(() => {
    if (previous.current === maxed) return;
    previous.current = maxed;
    const el = pane.current;
    if (!mounted || !el) return;
    cancelAnimationFrame(frame.current);
    const now = running.current;
    const { span, wideSpan } = geometry.current;
    const previousWidth = (maxed ? span : wideSpan) - 12;
    const from = now ? now.box - position(now.edge) : previousWidth;
    now?.edge.animation.cancel();
    now?.fade?.cancel();
    running.current = null;
    el.style.removeProperty('width');
    el.removeAttribute('data-resizing');
    if (phone() || reduced() || span <= 0 || wideSpan <= 0) return;

    const to = (maxed ? wideSpan : span) - 12;
    if (Math.abs(from - to) < 1) return;
    frame.current = requestAnimationFrame(() => {
      const box = Math.max(from, to);
      el.style.setProperty('width', `${box}px`);
      el.style.setProperty('--hx-inner-w', `${to}px`);
      el.setAttribute('data-resizing', 'true');
      const timing: KeyframeAnimationOptions = { duration: SIDE_MOTION_MS, easing: SIDE_MOTION_EASING };
      const edge: Shift = {
        from: box - from,
        to: box - to,
        animation: el.animate(
          [
            {
              clipPath: inset(box - from),
            },
            {
              clipPath: inset(box - to),
            },
          ],
          { ...timing, fill: 'forwards' },
        ),
      };
      const inner = el.querySelector<HTMLElement>(':scope > .hx-browser');
      const fade =
        inner?.animate([{ opacity: 0 }, { opacity: 1 }], {
          duration: PANE_FADE_MS,
          easing: 'ease-out',
        }) ?? null;
      const slide = { edge, fade, box };
      running.current = slide;
      void edge.animation.finished.then(
        () => {
          if (running.current !== slide) return;
          running.current = null;
          el.style.removeProperty('width');
          el.removeAttribute('data-resizing');
          edge.animation.cancel();
        },
        () => undefined,
      );
    });
  }, [maxed, pane, mounted, geometry]);

  useLayoutEffect(
    () => () => {
      cancelAnimationFrame(frame.current);
      running.current?.edge.animation.cancel();
      running.current?.fade?.cancel();
      running.current = null;
    },
    [pane],
  );
};
