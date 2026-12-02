import { describe, expect, it } from 'vitest';
import type { IVideoZoom } from '@/next/features/designly/video/types';
import {
  ZOOM_DRAG,
  adoptSpans,
  newZoomSpan,
  zoomArea,
  zoomMoved,
  zoomResized,
  zoomRoom,
  zoomSpan,
} from '@/next/features/designly/video/zooms-model';

const zoom = (id: string, at: number, out: number, over: Partial<IVideoZoom> = {}): IVideoZoom => ({
  id,
  at,
  out,
  x: 0.5,
  y: 0.5,
  zoom: 2,
  ease: 700,
  author: 'agent',
  updatedAt: '',
  ...over,
});

describe('the zoom track', () => {
  const list = [zoom('b', 4000, 6000), zoom('a', 1000, 2000)];

  it('keeps a dragged zoom between its neighbours: the camera is one', () => {
    const room = zoomRoom(list, 'b', 9000);
    expect(room).toEqual({ lo: 2000, hi: 9000 });
    expect(zoomSpan({ at: 4000, out: 6000 }, ZOOM_DRAG.move, -3000, room)).toEqual({ at: 2000, out: 4000 });
    expect(zoomSpan({ at: 4000, out: 6000 }, ZOOM_DRAG.move, 5000, room)).toEqual({ at: 7000, out: 9000 });
    expect(zoomSpan({ at: 4000, out: 6000 }, ZOOM_DRAG.start, 1904, room)).toEqual({ at: 5700, out: 6000 });
    expect(zoomSpan({ at: 4000, out: 6000 }, ZOOM_DRAG.end, -5000, room)).toEqual({ at: 4000, out: 4300 });
    expect(zoomRoom(list, 'a', 9000)).toEqual({ lo: 0, hi: 4000 });
  });

  it('puts a new zoom at the playhead where there is room', () => {
    expect(newZoomSpan(list, 2500, 9000)).toEqual({ at: 2500, out: 4000 });
    expect(newZoomSpan(list, 6000, 9000)).toEqual({ at: 6000, out: 8500 });
    expect(newZoomSpan(list, 1500, 9000)).toBeNull();
    expect(newZoomSpan(list, 3900, 9000)).toBeNull();
  });

  it('takes the automatic zooms apart and within the scene', () => {
    const got = adoptSpans(
      [
        { at: 0, out: 1500, x: 0.1234, y: 0.5, zoom: 1.7 },
        { at: 1000, out: 2600, x: 0.9, y: 0.9, zoom: 9 },
        { at: 2500, out: 2700, x: 0.5, y: 0.5, zoom: 2 },
        { at: 2800, out: 9000, x: 0.5, y: 0.5, zoom: 2 },
      ],
      5000,
    );
    expect(got.map((z) => [z.at, z.out, z.zoom])).toEqual([
      [0, 1500, 1.7],
      [1500, 2600, 4],
      [2800, 5000, 2],
    ]);
    expect(got[0].x).toBe(0.123);
  });
});

describe('the zoom area on the frame', () => {
  const box: [number, number, number, number] = [0.1, 0.1, 0.8, 0.8];

  it('is the part of the page the camera shows, kept inside the page', () => {
    expect(zoomArea({ x: 0.5, y: 0.5, zoom: 2 }, box)).toEqual([0.3, 0.3, 0.4, 0.4]);
    const [x, y] = zoomArea({ x: 0, y: 1, zoom: 4 }, box);
    expect(x).toBeCloseTo(0.1);
    expect(y).toBeCloseTo(0.7);
  });

  it('moves its centre and sets how close from the corner', () => {
    expect(zoomMoved({ x: 0.5, y: 0.5, zoom: 2 }, box, 0.2, -0.1)).toEqual({ x: 0.75, y: 0.375 });
    expect(zoomMoved({ x: 0.5, y: 0.5, zoom: 2 }, box, 1, 1)).toEqual({ x: 0.75, y: 0.75 });
    expect(zoomResized({ x: 0.5, y: 0.5, zoom: 2 }, box, -0.1)).toBe(4);
    expect(zoomResized({ x: 0.5, y: 0.5, zoom: 2 }, box, 0.1)).toBe(1.33);
    expect(zoomResized({ x: 0.5, y: 0.5, zoom: 2 }, box, 1)).toBe(1.05);
  });
});
