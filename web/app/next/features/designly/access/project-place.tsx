// «Где лежит проект» in the share dialog: the owner keeps a project on their machine or puts it in the hub
// (asked first: what goes and what cannot be recalled); with copies on demand an editor takes a project in the hub to
// work on this machine or drops the copy. A hub without the route (older) shows nothing.
import { useCallback, useEffect, useState } from 'react';
import { hubJson, postJson } from '@/next/core/net/runtime-json';
import { useAction } from '@/next/features/designly/access/use-action';
import ActionError from '@/next/features/designly/access/action-error';
import { t } from '@/next/i18n';

export interface IPlacement {
  placement: 'machine' | 'hub';
  copies: 'demand' | 'auto';
  copy: boolean;
  taken: boolean;
  canMove: boolean;
  role: string;
}

const PATH = '/design/store-placement';
const COPY = '/design/store-copy';

export const fetchPlacement = (project: string, signal?: AbortSignal): Promise<IPlacement> =>
  hubJson<IPlacement>(`${PATH}?project=${encodeURIComponent(project)}`, { signal });

export const movePlacement = (project: string, placement: IPlacement['placement']): Promise<IPlacement> =>
  hubJson<IPlacement>(PATH, postJson({ project, placement }));

export const takeCopy = (project: string): Promise<IPlacement> =>
  hubJson<IPlacement>(COPY, postJson({ project }));

export const dropCopy = (project: string): Promise<unknown> =>
  hubJson<unknown>(`${COPY}?project=${encodeURIComponent(project)}`, { method: 'DELETE' });

type TAsk = 'toHub' | 'toMachine' | null;

const ProjectPlace = ({ project, open }: { project: string; open: boolean }) => {
  const [place, setPlace] = useState<IPlacement | null>(null);
  const [ask, setAsk] = useState<TAsk>(null);
  const action = useAction();
  useEffect(() => {
    if (!open) return;
    const ctl = new AbortController();
    fetchPlacement(project, ctl.signal).then(setPlace, () => setPlace(null));
    return () => ctl.abort();
  }, [project, open]);
  const reload = useCallback(() => fetchPlacement(project).then(setPlace), [project]);
  if (!place) return null;
  const idle = action.busy === null;
  const editor = place.role === 'edit' || place.role === 'manage';
  let note: string | null = null;
  if (place.canMove) {
    note = place.placement === 'machine' ? t('next.access.place.onMachine') : t('next.access.place.inHub');
  } else if (editor && place.copies === 'demand') {
    note = place.taken ? t('next.access.place.taken') : t('next.access.place.fromHub');
  }
  if (!note) return null;
  const btn = (key: string, label: string, call: () => Promise<unknown>) => (
    <button
      type="button"
      className="hx-btn"
      data-busy={action.busy === key}
      disabled={!idle}
      onClick={() =>
        void action.run(key, async () => {
          await call();
          setAsk(null);
          await reload();
        })
      }
    >
      <span>{label}</span>
      <span className="hx-gate__spin" aria-hidden="true" />
    </button>
  );
  return (
    <section className="hx-acc-sec" data-section="place">
      <h3 className="hx-acc-sec__title">{t('next.access.place.title')}</h3>
      <p className="hx-acc-note">{note}</p>
      {ask === 'toHub' && <p className="hx-acc-note">{t('next.access.place.askHub')}</p>}
      {ask === 'toMachine' && <p className="hx-acc-note">{t('next.access.place.askMachine')}</p>}
      <div className="hx-acc-line">
        {place.canMove && ask === null && place.placement === 'machine' && (
          <button type="button" className="hx-btn" disabled={!idle} onClick={() => setAsk('toHub')}>
            {t('next.access.place.toHub')}
          </button>
        )}
        {place.canMove && ask === null && place.placement === 'hub' && (
          <button type="button" className="hx-btn" disabled={!idle} onClick={() => setAsk('toMachine')}>
            {t('next.access.place.toMachine')}
          </button>
        )}
        {ask === 'toHub' &&
          btn('toHub', t('next.access.place.confirmHub'), () => movePlacement(project, 'hub'))}
        {ask === 'toMachine' &&
          btn('toMachine', t('next.access.place.confirmMachine'), () => movePlacement(project, 'machine'))}
        {ask !== null && (
          <button type="button" className="hx-btn" disabled={!idle} onClick={() => setAsk(null)}>
            {t('next.access.place.cancel')}
          </button>
        )}
        {!place.canMove &&
          editor &&
          place.copies === 'demand' &&
          !place.taken &&
          btn('take', t('next.access.place.take'), () => takeCopy(project))}
        {!place.canMove &&
          editor &&
          place.copies === 'demand' &&
          place.taken &&
          btn('drop', t('next.access.place.drop'), () => dropCopy(project))}
      </div>
      <ActionError message={action.error} />
    </section>
  );
};

export default ProjectPlace;
