// The zoom track of a recorded interface, as pure functions: where a dragged strip may go on the time line,
// where a zoom's area stands on the frame, and the zoom an area dragged on the frame means. No React here.
import type { IVideoScreenInfo, IVideoZoomSpan, TVideoRect } from '@/next/features/designly/video/bridge';
import { VIDEO_ZOOM, type IVideoZoom } from '@/next/features/designly/video/types';

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));
const step10 = (v: number) => Math.round(v / 10) * 10;

export const ZOOM_DRAG = { move: 'move', start: 'start', end: 'end' } as const;
export type TZoomDrag = (typeof ZOOM_DRAG)[keyof typeof ZOOM_DRAG];

/** The free time around a zoom: from the end of the one before to the start of the one after (the camera is one). */
export const zoomRoom = (
  list: readonly IVideoZoom[],
  id: string,
  dur: number,
): { lo: number; hi: number } => {
  const sorted = [...list].sort((a, b) => a.at - b.at);
  const i = sorted.findIndex((z) => z.id === id);
  return {
    lo: i > 0 ? sorted[i - 1].out : 0,
    hi: i >= 0 && i < sorted.length - 1 ? sorted[i + 1].at : dur,
  };
};

/** The time of a zoom after its edge or its middle moved by `delta` ms: whole 10 ms, inside its room. */
export const zoomSpan = (
  from: { at: number; out: number },
  mode: TZoomDrag,
  delta: number,
  room: { lo: number; hi: number },
): { at: number; out: number } => {
  const len = from.out - from.at;
  switch (mode) {
    case ZOOM_DRAG.move: {
      const at = clamp(step10(from.at + delta), room.lo, Math.max(room.lo, room.hi - len));
      return { at, out: at + len };
    }
    case ZOOM_DRAG.start:
      return { at: clamp(step10(from.at + delta), room.lo, from.out - VIDEO_ZOOM.minMs), out: from.out };
    case ZOOM_DRAG.end:
      return { at: from.at, out: clamp(step10(from.out + delta), from.at + VIDEO_ZOOM.minMs, room.hi) };
  }
};

/** A new zoom at the playhead: 2.5 s (less when the next zoom or the scene's end is nearer), null when there is no room. */
export const newZoomSpan = (
  list: readonly IVideoZoom[],
  local: number,
  dur: number,
): { at: number; out: number } | null => {
  const at = step10(clamp(local, 0, dur));
  if (list.some((z) => at >= z.at && at < z.out)) return null;
  const next = list.filter((z) => z.at >= at).reduce((m, z) => Math.min(m, z.at), dur);
  const out = Math.min(at + 2500, next);
  return out - at >= VIDEO_ZOOM.minMs ? { at, out } : null;
};

/** The zoom's area on the frame (fractions of the frame): the part of the page the camera shows, as the runtime clamps it. */
export const zoomArea = (z: { x: number; y: number; zoom: number }, box: TVideoRect): TVideoRect => {
  const [bx, by, bw, bh] = box;
  const w = bw / z.zoom;
  const h = bh / z.zoom;
  const x = clamp(bx + z.x * bw - w / 2, bx, bx + bw - w);
  const y = clamp(by + z.y * bh - h / 2, by, by + bh - h);
  return [x, y, w, h];
};

const round3 = (v: number) => Math.round(v * 1000) / 1000;

/** The centre of an area moved by (dx, dy) fractions of the frame, as fractions of the page. */
export const zoomMoved = (
  z: { x: number; y: number; zoom: number },
  box: TVideoRect,
  dx: number,
  dy: number,
): { x: number; y: number } => {
  const [x, y, w, h] = zoomArea(z, box);
  const [bx, by, bw, bh] = box;
  const cx = clamp(x + dx, bx, bx + bw - w) + w / 2;
  const cy = clamp(y + dy, by, by + bh - h) + h / 2;
  return { x: round3(clamp((cx - bx) / bw, 0, 1)), y: round3(clamp((cy - by) / bh, 0, 1)) };
};

/** How close the camera is when its area's corner is dragged by dx fractions of the frame (the centre stays). */
export const zoomResized = (
  z: { x: number; y: number; zoom: number },
  box: TVideoRect,
  dx: number,
): number => {
  const w = box[2] / z.zoom + 2 * dx;
  return Math.round(clamp(box[2] / Math.max(w, 1e-6), VIDEO_ZOOM.min, VIDEO_ZOOM.max) * 100) / 100;
};

/** The automatic camera's zooms as a track a person takes: the runtime's spans, kept apart and within the bounds. */
export const adoptSpans = (spans: readonly IVideoZoomSpan[], dur: number): Record<string, unknown>[] => {
  const out: Record<string, unknown>[] = [];
  let end = 0;
  for (const s of spans) {
    const at = Math.max(s.at, end);
    const stop = Math.min(s.out, dur);
    if (stop - at < VIDEO_ZOOM.minMs || out.length >= VIDEO_ZOOM.count) continue;
    out.push({
      at,
      out: stop,
      x: round3(s.x),
      y: round3(s.y),
      zoom: clamp(Math.round(s.zoom * 100) / 100, VIDEO_ZOOM.min, VIDEO_ZOOM.max),
      ease: VIDEO_ZOOM.ease,
    });
    end = stop;
  }
  return out;
};

/** The zooms as the runtime reads them. */
export const screenWire = (zooms: readonly IVideoZoom[]): { zooms: Record<string, unknown>[] } => ({
  zooms: zooms.map((z) => ({ id: z.id, at: z.at, out: z.out, x: z.x, y: z.y, zoom: z.zoom, ease: z.ease })),
});

/** Whether a scene has a recording to zoom: the runtime told where its page stands. */
export const hasRecording = (info: IVideoScreenInfo | undefined): info is IVideoScreenInfo =>
  info !== undefined;
