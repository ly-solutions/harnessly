import { useState } from 'react';
import { DEVICES } from '@/next/features/designly/devices';
import type { IViewMemory } from '@/next/features/designly/view-memory';

type Viewport = Pick<IViewMemory, 'device' | 'size' | 'rot'>;

/** A page default starts each visit. Changing device, size or orientation during a visit stays local to it. */
export const usePageViewport = (visit: string, defaultDevice: string | undefined, initial: Viewport) => {
  const preset = DEVICES.find((d) => d.id === defaultDevice)?.id;
  const key = preset ? JSON.stringify([visit, preset]) : null;
  const [personal, setPersonal] = useState<Viewport>(() => ({
    device: initial.device,
    size: initial.size,
    rot: initial.rot,
  }));
  const [opened, setOpened] = useState<{ key: string | null; override: Viewport | null }>({
    key,
    override: null,
  });
  const changedPage = opened.key !== key;
  if (changedPage) setOpened({ key, override: null });
  const viewport = preset
    ? (opened.key === key && opened.override) || { device: preset, size: null, rot: false }
    : personal;
  const change = (next: Viewport) => {
    if (key === null) setPersonal(next);
    else setOpened({ key, override: next });
  };
  return { viewport, personal, change, key, changedPage };
};
