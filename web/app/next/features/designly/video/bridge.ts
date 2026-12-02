// The player's words with a scene's own script (internal/design/texts/video-runtime.js, which carries the same table
// in its header comment). The host seeks, plays, pauses and hit-tests; the scene says it is ready with its moments, its
// time while it plays (at most 4 per second), what is at a point, and its errors. The scene is foreign code: every field
// is checked and clipped here. The scene takes a message only from window.parent; where a message may come from (the
// frame's window and origin) is the caller's check on this side. No React here.
//
// The headless side (the render, the check) talks to the same script through
// `window.tkVideo = {v: 1, ready(): Promise, seek(ms): Promise<{same: boolean}>, audit(): Promise<issue[]>, moments()}`.

import { frameOrigin } from '@/next/features/designly/bridge-origin';
import type { IVideoTransition } from '@/next/features/designly/video/types';

/** The scene's pixels: x, y, width, height. */
export type TVideoRect = [number, number, number, number];

/** Host → scene. */
export type TVideoHostMessage =
  | { type: 'tk:video-seek'; t: number }
  | { type: 'tk:video-play'; t: number; rate: number }
  | { type: 'tk:video-pause' }
  /** Which block is at a point (scene px); answered by `tk:video-hit` with the same `id`. */
  | { type: 'tk:video-hit'; id: number; x: number; y: number }
  /** The scene's transition as the runtime has it (it wins over the board's own); null: the board's own. */
  | {
      type: 'tk:video-scene';
      transition: IVideoTransition | null;
      /** The scene's overlay layer as the runtime draws it (omitted: left as it is). */
      overlays?: readonly Record<string, unknown>[];
      /** The zooms of the scene's recording; null: the board's own camera; omitted: left as it is. */
      screen?: { zooms: readonly Record<string, unknown>[] } | null;
    };

/** A zoom as the scene's recording offers it (the board's automatic camera), ms from the scene's start. */
export interface IVideoZoomSpan {
  at: number;
  out: number;
  x: number;
  y: number;
  zoom: number;
}

/** What a scene with a recording tells: the recorded page's size, where it stands in the frame (fractions of the frame)
 * and the automatic camera's zooms. */
export interface IVideoScreenInfo {
  viewport: [number, number];
  box: TVideoRect;
  auto: IVideoZoomSpan[];
}

/** A moment as the scene's script tells it (ms from the scene's start). */
export interface IVideoBoardMoment {
  block: string;
  at: number;
  out: number | null;
}

/** Scene → host, as read. */
export type TVideoBoardMessage =
  | { k: 'ready'; moments: IVideoBoardMoment[] }
  | { k: 'time'; t: number }
  | { k: 'hit'; id: number; block: string | null; rect: TVideoRect | null }
  | { k: 'error'; msg: string }
  | ({ k: 'screen' } & IVideoScreenInfo);

export const VIDEO_MSG = {
  seek: 'tk:video-seek',
  play: 'tk:video-play',
  pause: 'tk:video-pause',
  hit: 'tk:video-hit',
  scene: 'tk:video-scene',
  ready: 'tk:video-ready',
  time: 'tk:video-time',
  error: 'tk:video-error',
  screen: 'tk:video-screen',
} as const;

/** Times past an hour are not a scene's. */
const T_MAX = 3_600_000;
const MOMENTS_MAX = 200;

const finite = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const time = (v: unknown): number | null => {
  const n = finite(v);
  return n !== null && n >= 0 && n <= T_MAX ? Math.round(n) : null;
};
const clip = (v: unknown, max: number): string | null => (typeof v === 'string' ? v.slice(0, max) : null);

const readRect = (v: unknown): TVideoRect | null => {
  if (!Array.isArray(v) || v.length !== 4) return null;
  const [x, y, w, h] = v.map(finite);
  if (x === null || y === null || w === null || h === null) return null;
  if (x === undefined || y === undefined || w === undefined || h === undefined) return null;
  return w >= 0 && h >= 0 ? [x, y, w, h] : null;
};

const readMoment = (v: unknown): IVideoBoardMoment | null => {
  if (!v || typeof v !== 'object') return null;
  const r = v as Record<string, unknown>;
  const at = time(r.at);
  if (at === null) return null;
  const out = r.out === null || r.out === undefined ? null : time(r.out);
  return { block: clip(r.block, 120) ?? '', at, out };
};

const ZOOMS_MAX = 40;

const readSpan = (v: unknown): IVideoZoomSpan | null => {
  if (!v || typeof v !== 'object') return null;
  const r = v as Record<string, unknown>;
  const at = time(r.at);
  const out = time(r.out);
  const x = finite(r.x);
  const y = finite(r.y);
  const zoom = finite(r.zoom);
  if (at === null || out === null || out <= at || x === null || y === null || zoom === null) return null;
  return {
    at,
    out,
    x: Math.min(1, Math.max(0, x)),
    y: Math.min(1, Math.max(0, y)),
    zoom: Math.min(4, Math.max(1, zoom)),
  };
};

/** A scene's message as data; null for anything that is not one of the scene's words. */
export const readVideoMessage = (data: unknown): TVideoBoardMessage | null => {
  if (!data || typeof data !== 'object') return null;
  const r = data as Record<string, unknown>;
  switch (r.type) {
    case VIDEO_MSG.ready: {
      if (!Array.isArray(r.moments)) return null;
      return { k: 'ready', moments: r.moments.slice(0, MOMENTS_MAX).flatMap((m) => readMoment(m) ?? []) };
    }
    case VIDEO_MSG.time: {
      const t = time(r.t);
      return t === null ? null : { k: 'time', t };
    }
    case VIDEO_MSG.hit: {
      const id = finite(r.id);
      if (id === null || !Number.isInteger(id)) return null;
      return { k: 'hit', id, block: clip(r.block, 120), rect: readRect(r.rect) };
    }
    case VIDEO_MSG.error:
      return { k: 'error', msg: clip(r.msg, 400) ?? '' };
    case VIDEO_MSG.screen: {
      const box = readRect(r.box);
      const vp = Array.isArray(r.viewport) ? r.viewport.map(finite) : [];
      const [pw, ph] = vp;
      if (box === null || vp.length !== 2 || !pw || !ph || pw <= 0 || ph <= 0) return null;
      const auto = (Array.isArray(r.auto) ? r.auto : [])
        .slice(0, ZOOMS_MAX)
        .flatMap((z) => readSpan(z) ?? []);
      return { k: 'screen', viewport: [pw, ph], box, auto };
    }
  }
  return null;
};

/** Sends a message to the scene in a frame, to the frame's own origin only (its window, when that is opaque). */
export const postVideo = (
  frame: HTMLIFrameElement | null,
  src: string | null,
  message: TVideoHostMessage,
) => {
  if (!frame?.contentWindow || !src) return;
  const origin = frameOrigin(src);
  if (origin !== null) frame.contentWindow.postMessage(message, origin);
};
