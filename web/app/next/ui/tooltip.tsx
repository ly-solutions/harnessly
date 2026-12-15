// A hint over a control, on the shared hover intent (use-hover-intent.ts), no library: it waits 450 ms like the CSS hints
// (.hx-tipped), opens at once when another hint was just open (moving along a row of buttons), only dedicated help triggers open on tap,
// mounts inside .hx-root and leaves with an animation. It prefers the top and flips below when there is no room: it
// never covers the control it explains.
import {
  cloneElement,
  useId,
  useLayoutEffect,
  useRef,
  type FocusEvent,
  type PointerEvent,
  type ReactElement,
  type ReactNode,
  type Ref,
} from 'react';
import { createPortal } from 'react-dom';
import { HOVER, placeFloating, rectOf, SIDE, TIP_WARMTH, type TSide } from '@/next/ui/hover-intent';
import { usePortalContainer } from '@/next/ui/portal';
import { usePresentFlag } from '@/next/ui/presence';
import { useHoverIntent } from '@/next/ui/use-hover-intent';

const EXIT_MS = 140;

interface ITooltipProps {
  label: string;
  /** Dedicated help controls can also pin the hint with a tap. */
  tappable?: boolean;
  /** Optional rich floating content (e.g. structured limit breakdown card); falls back to label when omitted. */
  content?: ReactNode;
  keys?: string[];
  /** A quieter second part after the label: how else the control can be used («Right click — settings»). */
  note?: string;
  /** The preferred side; the hint flips when there is no room there. */
  side?: TSide;
  /** No hint now (a menu is open over the control, a drag is on): an open one leaves. */
  disabled?: boolean;
  children: ReactElement;
}

type THandler<E> = ((event: E) => void) | undefined;

interface IChildProps {
  ref?: Ref<HTMLElement>;
  onPointerEnter?: THandler<PointerEvent<HTMLElement>>;
  onPointerLeave?: THandler<PointerEvent<HTMLElement>>;
  onFocus?: THandler<FocusEvent<HTMLElement>>;
  onBlur?: THandler<FocusEvent<HTMLElement>>;
  onClick?: THandler<unknown>;
  'aria-describedby'?: string;
}

const both =
  <E,>(own: THandler<E>, ours: (event: E) => void) =>
  (event: E) => {
    own?.(event);
    ours(event);
  };

const assign = <T,>(ref: Ref<T> | undefined, value: T | null) => {
  if (typeof ref === 'function') ref(value);
  else if (ref) ref.current = value;
};

const Tooltip = ({
  label,
  tappable = false,
  content,
  keys,
  note,
  side = SIDE.top,
  disabled = false,
  children,
}: ITooltipProps) => {
  const container = usePortalContainer();
  const { open, getTrigger, setTrigger, triggerProps } = useHoverIntent({
    openDelay: HOVER.tipDelay,
    interactive: tappable,
    warmth: TIP_WARMTH,
  });
  const { mounted, state } = usePresentFlag(open && !disabled, EXIT_MS);
  const posRef = useRef<HTMLDivElement>(null);
  const tipRef = useRef<HTMLDivElement>(null);
  const id = useId();

  useLayoutEffect(() => {
    const pos = posRef.current;
    const tip = tipRef.current;
    const anchor = getTrigger();
    if (!pos || !tip || !anchor || !open) return;
    const anchorRect = rectOf(anchor);
    const tipW = tip.offsetWidth;
    const tipH = tip.offsetHeight;
    const place = placeFloating({
      anchor: anchorRect,
      size: { width: tipW, height: tipH },
      viewport: { width: window.innerWidth, height: window.innerHeight },
      side,
    });
    const anchorCenter = (anchorRect.left + anchorRect.right) / 2;
    const arrowX = Math.max(12, Math.min(Math.max(12, tipW - 12), Math.round(anchorCenter - place.x)));
    pos.style.setProperty('--x', `${Math.round(place.x)}px`);
    pos.style.setProperty('--y', `${Math.round(place.y)}px`);
    tip.style.setProperty('--arrow-x', `${arrowX}px`);
    tip.dataset.side = place.side;
  }, [open, getTrigger, mounted, side, label]);

  const own = children.props as IChildProps;
  const trigger = cloneElement(children as ReactElement<IChildProps>, {
    ref: (el: HTMLElement | null) => {
      setTrigger(el);
      assign(own.ref, el);
    },
    onPointerEnter: both(own.onPointerEnter, triggerProps.onPointerEnter),
    onPointerLeave: both(own.onPointerLeave, triggerProps.onPointerLeave),
    onFocus: both(own.onFocus, triggerProps.onFocus),
    onBlur: both(own.onBlur, triggerProps.onBlur),
    onClick: both(own.onClick, triggerProps.onClick),
    'aria-describedby': mounted ? id : own['aria-describedby'],
  });

  const fullscreenEl =
    typeof document !== 'undefined' ? (document.fullscreenElement as HTMLElement | null) : null;
  const host = fullscreenEl ?? container?.current;
  return (
    <>
      {trigger}
      {mounted &&
        host &&
        createPortal(
          <div ref={posRef} className="hx-tip-pos" data-tappable={tappable || undefined}>
            <div
              ref={tipRef}
              id={id}
              className={content ? 'hx-tip hx-tip--rich' : 'hx-tip'}
              role="tooltip"
              data-state={state}
            >
              {content ?? (
                <span className="hx-tip__text">
                  {label}
                  {note && <span className="hx-tip__note">{note}</span>}
                </span>
              )}
              {!content && !!keys?.length && (
                <span className="hx-tip__keys">
                  {keys.map((key) => (
                    <kbd key={key}>{key}</kbd>
                  ))}
                </span>
              )}
              <span className="hx-tip__arrow" aria-hidden="true" />
            </div>
          </div>,
          host,
        )}
    </>
  );
};

export default Tooltip;
