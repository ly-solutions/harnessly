// The person's edit of the zoom track of a scene's recording. As the overlays: a drag shows at once as a draft,
// the save is pessimistic, a refusal puts it back and a short sentence says so. The agent's zooms come in with the 3 s
// read of the video. The runtime tells where the recorded page stands in the frame and its automatic zooms (setInfo).
import { useCallback, useEffect, useRef, useState } from 'react';
import { postVideoScreen } from '@/next/features/designly/video/api';
import type { IVideoScreenInfo } from '@/next/features/designly/video/bridge';
import type { IVideoScene, IVideoZoom } from '@/next/features/designly/video/types';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { putVideoScreen } from '@/next/stores/video';

const ERROR_MS = 4000;

export interface IVideoZoomEditor {
  selected: string | null;
  select: (id: string | null) => void;
  /** A scene's zooms with the drafts laid over; [] for a scene on the board's own camera. */
  zoomsOf: (scene: IVideoScene) => readonly IVideoZoom[];
  /** What the runtime was told of a scene's recording; undefined: no recording seen. */
  infoOf: (page: string) => IVideoScreenInfo | undefined;
  setInfo: (page: string, info: IVideoScreenInfo) => void;
  preview: (zoom: IVideoZoom) => void;
  discard: (id: string) => void;
  save: (page: string, id: string, patch: Record<string, unknown>) => Promise<boolean>;
  add: (page: string, patch: Record<string, unknown>) => Promise<string | null>;
  remove: (page: string, id: string) => Promise<boolean>;
  /** Takes a whole track (the board's automatic zooms as a start). */
  adopt: (page: string, zooms: Record<string, unknown>[]) => Promise<boolean>;
  /** Gives the camera back to the board. */
  reset: (page: string) => Promise<boolean>;
  error: string | null;
}

export const useVideoZooms = (machine: MachineId, artifact: string): IVideoZoomEditor => {
  const [selected, setSelected] = useState<string | null>(null);
  const [drafts, setDrafts] = useState<Readonly<Record<string, IVideoZoom>>>({});
  const [infos, setInfos] = useState<Readonly<Record<string, IVideoScreenInfo>>>({});
  const [error, setError] = useState<string | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
    },
    [],
  );

  const fail = useCallback(() => {
    setError(t('next.video.zoom.saveFailed'));
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setError(null), ERROR_MS);
  }, []);

  const drop = useCallback((id: string) => {
    setDrafts((cur) => {
      if (!(id in cur)) return cur;
      const { [id]: _gone, ...rest } = cur;
      return rest;
    });
  }, []);

  const zoomsOf = useCallback(
    (scene: IVideoScene): readonly IVideoZoom[] => {
      const list = scene.screen?.zooms ?? [];
      if (Object.keys(drafts).length === 0) return list;
      return list.map((z) => drafts[z.id] ?? z);
    },
    [drafts],
  );

  const infoOf = useCallback((page: string) => infos[page], [infos]);
  const setInfo = useCallback((page: string, info: IVideoScreenInfo) => {
    setInfos((cur) => (JSON.stringify(cur[page]) === JSON.stringify(info) ? cur : { ...cur, [page]: info }));
  }, []);

  const preview = useCallback((zoom: IVideoZoom) => setDrafts((cur) => ({ ...cur, [zoom.id]: zoom })), []);

  const call = useCallback(
    async (
      page: string,
      action: 'add' | 'set' | 'rm' | 'replace' | 'reset',
      id: string | null,
      patch: Record<string, unknown>,
    ): Promise<string | null | false> => {
      try {
        const answer = await postVideoScreen(machine, artifact, page, action, id, patch);
        putVideoScreen(artifact, page, answer.screen);
        if (id !== null) drop(id);
        return answer.id;
      } catch {
        if (id !== null) drop(id);
        fail();
        return false;
      }
    },
    [machine, artifact, drop, fail],
  );

  const save = useCallback(
    async (page: string, id: string, patch: Record<string, unknown>) =>
      (await call(page, 'set', id, patch)) !== false,
    [call],
  );
  const add = useCallback(
    async (page: string, patch: Record<string, unknown>) => {
      const made = await call(page, 'add', null, patch);
      return made === false ? null : made;
    },
    [call],
  );
  const remove = useCallback(
    async (page: string, id: string) => {
      const ok = (await call(page, 'rm', id, {})) !== false;
      if (ok) setSelected((cur) => (cur === id ? null : cur));
      return ok;
    },
    [call],
  );
  const adopt = useCallback(
    async (page: string, zooms: Record<string, unknown>[]) =>
      (await call(page, 'replace', null, { zooms })) !== false,
    [call],
  );
  const reset = useCallback(
    async (page: string) => {
      const ok = (await call(page, 'reset', null, {})) !== false;
      if (ok) setSelected(null);
      return ok;
    },
    [call],
  );

  return {
    selected,
    select: setSelected,
    zoomsOf,
    infoOf,
    setInfo,
    preview,
    discard: drop,
    save,
    add,
    remove,
    adopt,
    reset,
    error,
  };
};
