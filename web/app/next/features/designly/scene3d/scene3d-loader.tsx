import { useEffect, useState } from 'react';
import { t } from '@/next/i18n';
import { BUILD_PHASE, type IScene3dModel } from '@/next/features/designly/scene3d/types';

// The model's build as the person waits for it: a little cube that assembles itself and floats, the exporter's
// step, how long it has gone and a bar of the steps. The same words go into the pill over a previous model.

/** The exporter's steps in the order scene3d_export.py prints them. */
export const EXPORT_STAGES = [
  'scene',
  'visibility',
  'decimate',
  'textures',
  'faults',
  'cameras',
  'gltf',
] as const;

const clock = (ms: number) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
};

/** How long the build has gone, m:ss, ticking every second; '' before it is known. */
export const useElapsed = (started?: number): string => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!started) return;
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [started]);
  return started ? clock(now - started) : '';
};

/** The words for where the build is. */
export const stageText = (m: IScene3dModel | undefined): string => {
  if (m?.phase === BUILD_PHASE.queued || m?.phase === BUILD_PHASE.waiting)
    return t(`next.scene3d.stage.${m.phase}`);
  return t(`next.scene3d.stage.${m?.stage || 'scene'}`);
};

/** The index of the exporter's step on the bar: -1 while it waits for its turn. */
const stageIndex = (m: IScene3dModel | undefined) => {
  if (m?.phase !== BUILD_PHASE.exporting) return -1;
  if (m.stage === 'done') return EXPORT_STAGES.length;
  return Math.max(0, EXPORT_STAGES.indexOf((m.stage || 'scene') as (typeof EXPORT_STAGES)[number]));
};

const SPARKS = [0, 1, 2, 3, 4];

const Scene3dLoader = ({ model }: { model?: IScene3dModel }) => {
  const elapsed = useElapsed(model?.started);
  const at = stageIndex(model);
  return (
    <div className="hx-s3load" role="status" aria-live="polite" data-phase={model?.phase ?? 'queued'}>
      <div className="hx-s3load__art" aria-hidden="true">
        <div className="hx-s3load__glow" />
        <div className="hx-s3load__float">
          <div className="hx-s3load__cube">
            {['front', 'back', 'right', 'left', 'top', 'bottom'].map((f) => (
              <span key={f} className="hx-s3load__face" data-face={f} />
            ))}
          </div>
        </div>
        <div className="hx-s3load__orbit">
          {SPARKS.map((i) => (
            <span key={i} className="hx-s3load__spark" />
          ))}
        </div>
        <div className="hx-s3load__shadow" />
      </div>
      <p className="hx-s3load__title">{t('next.scene3d.building')}</p>
      <p className="hx-s3load__stage">
        <span key={`${model?.phase}-${model?.stage}`} className="hx-s3load__stage-text">
          {stageText(model)}
        </span>
        {elapsed && <span className="hx-s3load__time">{t('next.scene3d.elapsed', { time: elapsed })}</span>}
      </p>
      <ol className="hx-s3load__bar" aria-hidden="true">
        {EXPORT_STAGES.map((s, i) => (
          <li key={s} data-state={i < at ? 'done' : i === at ? 'now' : 'next'} />
        ))}
      </ol>
      <p className="hx-s3load__hint">{t('next.scene3d.buildingHint')}</p>
    </div>
  );
};

export default Scene3dLoader;
