import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import { usePresence } from '@/next/ui/presence';
import usePaneSwipe from '@/next/features/shell/use-pane-swipe';
import usePaneWidth from '@/next/features/shell/use-pane-width';
import usePaneMotion, {
  paneExitMs,
  usePaneMax,
  type PaneGeometry,
} from '@/next/features/shell/use-pane-motion';

export interface IPaneDrawerProps {
  open: boolean;
  layoutOpen?: boolean;
  onLayout?: (open: boolean) => void;
  onClose: () => void;
  /** Wide: the pane takes the whole stage on desktop. */
  wide?: boolean;
  /** The width kept for what the pane shows (the chat's); null: the device's. */
  width?: number | null;
  /** The person dragged the pane to this width. */
  onWidth?: (width: number) => void;
  /** On the phone the sheet takes the whole screen at once (a design); else it rises to two thirds. */
  full?: boolean;
  children: ReactNode;
}

/**
 * The right pane's frame: a column at the right of the stage on desktop; on the phone a bottom sheet over the chat
 * that rises to two thirds of the screen (a design: to all of it), opens to the whole screen with a drag up
 * and folds, then closes, with a drag down or a tap on the scrim. Its content is the pane feature's.
 */
const PaneDrawer = ({
  open,
  layoutOpen = open,
  onLayout,
  onClose,
  wide = false,
  width = null,
  onWidth,
  full = false,
  children,
}: IPaneDrawerProps) => {
  const paneRef = useRef<HTMLElement>(null);
  const scrimRef = useRef<HTMLDivElement>(null);
  const presence = usePresence(open ? true : null, paneExitMs());
  const measure = useRef<HTMLDivElement>(null);
  const wideMeasure = useRef<HTMLSpanElement>(null);
  const geometry = useRef<PaneGeometry>({ span: 0, wideSpan: 0 });
  const onSplit = usePaneWidth(paneRef, measure, width, onWidth);
  useEffect(() => {
    const normal = measure.current;
    const wide = wideMeasure.current;
    if (!normal || !wide) return;
    const observer = new ResizeObserver((entries) => {
      for (const entry of entries) {
        if (entry.target === wide) geometry.current.wideSpan = entry.contentRect.width;
        else geometry.current.span = entry.contentRect.width;
      }
    });
    observer.observe(normal);
    observer.observe(wide);
    return () => observer.disconnect();
  }, []);
  const metrics = (
    <div ref={measure} className="hx-pane-measure" aria-hidden="true">
      <span ref={wideMeasure} />
    </div>
  );
  const [contentReady, setContentReady] = useState(open);
  const pendingContent = useRef<(() => void) | null>(null);
  useLayoutEffect(() => () => pendingContent.current?.(), [open]);
  const onSettled = useCallback(
    (visible: boolean) => {
      pendingContent.current?.();
      if (!visible && !onLayout) return;
      // Give the final animation frame to the compositor before mounting the
      // tools, including any CEF view. A reversed transition cancels the mount.
      const frame = requestAnimationFrame(() => {
        const mount = () => {
          pendingContent.current = null;
          onLayout?.(visible);
          if (visible) setContentReady(true);
        };
        if (typeof requestIdleCallback === 'function') {
          const idle = requestIdleCallback(mount, { timeout: 500 });
          pendingContent.current = () => cancelIdleCallback(idle);
        } else {
          const timer = setTimeout(mount, 0);
          pendingContent.current = () => clearTimeout(timer);
        }
      });
      pendingContent.current = () => cancelAnimationFrame(frame);
    },
    [onLayout],
  );
  usePaneMotion(paneRef, open, geometry, layoutOpen, Boolean(onLayout), onSettled);
  usePaneMax(paneRef, wide, presence.value !== null, geometry);
  usePaneSwipe(paneRef, scrimRef, open, onClose, full);
  if (presence.value === null) {
    if (contentReady) setContentReady(false);
    return <>{metrics}</>;
  }
  return (
    <>
      {metrics}
      <div
        ref={scrimRef}
        className="hx-pane-scrim"
        data-state={presence.state}
        aria-hidden="true"
        onClick={onClose}
      />
      <aside
        ref={paneRef}
        className="hx-pane"
        data-state={presence.state}
        data-max={wide || undefined}
        aria-label={t('next.pane.label')}
        aria-busy={!contentReady && open ? true : undefined}
      >
        <div className="hx-pane__split" aria-hidden="true" onPointerDown={onSplit}>
          <span />
        </div>
        {/* The phone's handle: the grip to drag the sheet by, and a plain way back to the chat (a design's own «←» is
            its history, not the way out). */}
        <div className="hx-pane__grip">
          <span className="hx-pane__grip-bar" aria-hidden="true" />
          <button
            type="button"
            className="hx-head-btn hx-pane__grip-x"
            aria-label={t('next.pane.toChat')}
            onClick={onClose}
          >
            <Icon name="x" size="sm" />
          </button>
        </div>
        {contentReady ? (
          children
        ) : (
          <div className="hx-pane__surface">
            <button
              type="button"
              className="hx-head-btn hx-pane__x"
              aria-label={t('next.pane.close')}
              onClick={onClose}
            >
              <Icon name="x" size="sm" />
            </button>
          </div>
        )}
      </aside>
    </>
  );
};

export default PaneDrawer;
