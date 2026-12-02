// The selected zoom's area over the picture: the part of the recorded page the camera shows. A drag moves it,
// the corner sets how close the camera goes; the runtime draws the drafted camera underneath, the save is on release.
import { useRef, type PointerEvent } from 'react';
import { useVars } from '@/next/features/designly/deck/use-vars';
import type { IVideoScreenInfo } from '@/next/features/designly/video/bridge';
import type { IVideoZoomEditor } from '@/next/features/designly/video/use-video-zooms';
import type { IVideoZoom } from '@/next/features/designly/video/types';
import { zoomArea, zoomMoved, zoomResized } from '@/next/features/designly/video/zooms-model';
import { t } from '@/next/i18n';

const pct = (v: number) => `${(v * 100).toFixed(3)}%`;
const SLOP_PX = 3;

interface IDrag {
  resize: boolean;
  px: number;
  py: number;
  pointer: number;
  from: IVideoZoom;
  moved: boolean;
}

export interface IVideoZoomAreaProps {
  editor: IVideoZoomEditor;
  page: string;
  zoom: IVideoZoom;
  info: IVideoScreenInfo;
}

const VideoZoomArea = ({ editor, page, zoom, info }: IVideoZoomAreaProps) => {
  const root = useRef<HTMLDivElement>(null);
  const drag = useRef<IDrag | null>(null);
  const [x, y, w, h] = zoomArea(zoom, info.box);
  const boxRef = useVars<HTMLDivElement>({ '--x': pct(x), '--y': pct(y), '--w': pct(w), '--h': pct(h) });

  const next = (event: PointerEvent<HTMLElement>, d: IDrag): IVideoZoom | null => {
    const frame = root.current?.getBoundingClientRect();
    if (!frame || frame.width <= 0 || frame.height <= 0) return null;
    const dx = (event.clientX - d.px) / frame.width;
    const dy = (event.clientY - d.py) / frame.height;
    if (d.resize) return { ...d.from, zoom: zoomResized(d.from, info.box, dx) };
    return { ...d.from, ...zoomMoved(d.from, info.box, dx, dy) };
  };
  const onDown = (event: PointerEvent<HTMLElement>, resize: boolean) => {
    if (event.button !== 0) return;
    event.stopPropagation();
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = {
      resize,
      px: event.clientX,
      py: event.clientY,
      pointer: event.pointerId,
      from: zoom,
      moved: false,
    };
  };
  const onMove = (event: PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || d.pointer !== event.pointerId) return;
    if (!d.moved && Math.hypot(event.clientX - d.px, event.clientY - d.py) < SLOP_PX) return;
    d.moved = true;
    const z = next(event, d);
    if (z) editor.preview(z);
  };
  const onUp = (event: PointerEvent<HTMLElement>) => {
    const d = drag.current;
    if (!d || d.pointer !== event.pointerId) return;
    drag.current = null;
    event.stopPropagation();
    if (!d.moved) return;
    const z = next(event, d);
    if (z === null || event.type === 'pointercancel') {
      editor.discard(zoom.id);
      return;
    }
    void editor.save(page, zoom.id, d.resize ? { zoom: z.zoom } : { x: z.x, y: z.y });
  };

  return (
    <div ref={root} className="hx-zoom-area">
      <div
        ref={boxRef}
        className="hx-zoom-area__box"
        role="button"
        tabIndex={-1}
        aria-label={t('next.video.zoom.area')}
        onPointerDown={(event) => onDown(event, false)}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onPointerCancel={onUp}
      >
        <span className="hx-zoom-area__label">{zoom.zoom.toFixed(2)}×</span>
        <span
          className="hx-zoom-area__grip"
          aria-hidden="true"
          onPointerDown={(event) => onDown(event, true)}
          onPointerMove={onMove}
          onPointerUp={onUp}
          onPointerCancel={onUp}
        />
      </div>
    </div>
  );
};

export default VideoZoomArea;
