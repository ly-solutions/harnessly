// The handle of a phone sheet with two heights (the chat's, the deck's and the video's panels): a tap toggles the tall
// sheet, a pull up makes it tall, a pull down brings it back or closes it (thresholds in ./panel-sheet.ts). The
// finger's travel goes to `--pd` on the sheet.
import { useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { PANEL_DROP, panelDrop, panelFollow } from '@/next/features/designly/deck/panel-sheet';

export const useSheetGrab = (panel: HTMLElement | null, onClose: () => void) => {
  const [tall, setTall] = useState(false);
  const [dragging, setDragging] = useState(false);
  const from = useRef<{ y: number; t: number } | null>(null);
  const reset = () => {
    from.current = null;
    setDragging(false);
    panel?.style.setProperty('--pd', '0px');
  };
  const onDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    event.currentTarget.setPointerCapture?.(event.pointerId);
    from.current = { y: event.clientY, t: performance.now() };
    setDragging(true);
    panel?.style.setProperty('--pd', '0px');
  };
  const onMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!from.current) return;
    const dy = event.clientY - from.current.y;
    panel?.style.setProperty('--pd', `${Math.round(panelFollow(dy, tall, window.innerHeight))}px`);
  };
  const onUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    const start = from.current;
    if (!start) return;
    const drop = panelDrop(event.clientY - start.y, performance.now() - start.t, tall);
    reset();
    if (drop === PANEL_DROP.tap) setTall(!tall);
    else if (drop === PANEL_DROP.tall) setTall(true);
    else if (drop === PANEL_DROP.normal) setTall(false);
    else if (drop === PANEL_DROP.close) {
      setTall(false);
      onClose();
    }
  };
  return {
    tall,
    setTall,
    dragging,
    grab: { onPointerDown: onDown, onPointerMove: onMove, onPointerUp: onUp, onPointerCancel: onUp },
  };
};
