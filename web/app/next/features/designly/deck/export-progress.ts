// The exports the person waits for, whatever menu they came from: what the panel (export-progress-view) shows of each,
// and its «Отмена», which stops the job where it runs, not only the waiting for it.
import { createStore } from '@/next/core/store';
import { cancelDeckExport } from '@/next/features/designly/deck/api';
import { DECK_JOB, type IDeckExportJob, type TDeckExport } from '@/next/features/designly/deck/types';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/features/designly/sdk/toast';

export interface IExportProgress {
  name: string;
  format: TDeckExport;
  /** 0..1 while the file is built. */
  progress: number;
  /** The slide it is at, of how many; absent where the format has none or the runtime does not say. */
  slide?: { at: number; of: number };
  /** Built: the file is on its way here. */
  receiving?: boolean;
  cancel: () => void;
}

export const exportProgress = createStore<Record<string, IExportProgress>>({});

/** Thrown out of an export the person stopped: there is nothing more to say about it. */
export class ExportStopped extends Error {}

export interface IExportTrack {
  /** Aborted by «Отмена». */
  signal: AbortSignal;
  job: (job: IDeckExportJob) => void;
  receiving: () => void;
  end: () => void;
}

/** Puts an export on the panel; null when the same one is there already. */
export const trackExport = (
  m: MachineId,
  artifact: string,
  format: TDeckExport,
  board?: string,
): IExportTrack | null => {
  const key = JSON.stringify([m, artifact, format, board]);
  if (exportProgress.get()[key]) return null;
  const ctl = new AbortController();
  let id: string | null = null;
  const drop = () => {
    const rest = { ...exportProgress.get() };
    delete rest[key];
    exportProgress.set(rest);
  };
  const stop = () => {
    if (id === null) return;
    void cancelDeckExport(m, artifact, id).catch((error: unknown) =>
      toast(t('next.deck.menu.cancelFailed'), {
        tone: 'error',
        description: error instanceof Error ? error.message : undefined,
      }),
    );
  };
  const put = (change: Partial<IExportProgress>) => {
    const now = exportProgress.get()[key];
    if (now && !ctl.signal.aborted)
      exportProgress.set({ ...exportProgress.get(), [key]: { ...now, ...change } });
  };
  exportProgress.set({
    ...exportProgress.get(),
    [key]: {
      name: board ?? artifact,
      format,
      progress: 0,
      cancel: () => {
        if (ctl.signal.aborted) return;
        ctl.abort(new ExportStopped());
        drop();
        stop();
      },
    },
  });
  return {
    signal: ctl.signal,
    job: (job) => {
      const first = id === null;
      id = job.id;
      // Stopped before the runtime had answered with the job's id.
      if (first && ctl.signal.aborted && job.state !== DECK_JOB.done && job.state !== DECK_JOB.failed) stop();
      put({ progress: job.progress, slide: job.slide });
    },
    receiving: () => put({ receiving: true }),
    end: () => {
      if (!ctl.signal.aborted) drop();
    },
  };
};
