// A scene for the timeline's and the comments' tests.
import type { IVideoOverlayEditor } from '@/next/features/designly/video/use-video-overlays';
import type { IVideoZoomEditor } from '@/next/features/designly/video/use-video-zooms';
import type { IVideoScene } from '@/next/features/designly/video/types';

export const scene = (
  id: string,
  start: number,
  dur: number,
  moments: IVideoScene['moments'] = [],
): IVideoScene => ({
  id,
  path: `${id}.dc.html`,
  title: id,
  start,
  dur,
  auto: false,
  transition: { kind: 'none', ms: 0 },
  moments,
  overlays: [],
  screen: null,
  words: 0,
  notes: '',
  version: 'v1',
  blank: false,
  keys: {},
});

/** An overlay editor that edits nothing: for the player's tests. */
export const noOverlays: IVideoOverlayEditor = {
  on: false,
  setOn: () => undefined,
  selected: null,
  select: () => undefined,
  editing: null,
  setEditing: () => undefined,
  overlaysOf: (s) => s.overlays,
  preview: () => undefined,
  discard: () => undefined,
  save: () => Promise.resolve(true),
  add: () => Promise.resolve(null),
  remove: () => Promise.resolve(true),
  error: null,
};

/** A zoom editor that edits nothing: for the player's and the timeline's tests. */
export const noZooms: IVideoZoomEditor = {
  selected: null,
  select: () => undefined,
  zoomsOf: (s) => s.screen?.zooms ?? [],
  infoOf: () => undefined,
  setInfo: () => undefined,
  preview: () => undefined,
  discard: () => undefined,
  save: () => Promise.resolve(true),
  add: () => Promise.resolve(null),
  remove: () => Promise.resolve(true),
  adopt: () => Promise.resolve(true),
  reset: () => Promise.resolve(true),
  error: null,
};
