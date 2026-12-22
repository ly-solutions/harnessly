// The exports the person waits for, whatever menu they came from: what the panel (export-progress-view) shows of each,
// and its «Отмена», which stops the job where it runs, not only the waiting for it. A job that others wait for too goes
// on for them.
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

/** Thrown out of an export that was stopped, by this page or elsewhere: not a failure. */
export class ExportStopped extends Error {}

export interface IExportTrack {
  /** Aborted by «Отмена». */
  signal: AbortSignal;
  /** The same export, stopped a moment ago: until the runtime knows, a new one would join it and be stopped with it. */
  stopping?: Promise<void>;
  job: (job: IDeckExportJob) => void;
  receiving: () => void;
  end: () => void;
}

/** The exports «Отмена» was pressed on, until the runtime has answered. */
const stopping = new Map<string, Promise<void>>();

/** What makes two presses the same export. */
export const exportKey = (
  m: MachineId,
  artifact: string,
  format: TDeckExport,
  board?: string,
  rec?: string,
) => JSON.stringify([m, artifact, format, board, rec]);

/** Puts an export on the panel; null when the same one is there already. */
export const trackExport = (
  m: MachineId,
  artifact: string,
  format: TDeckExport,
  board?: string,
  rec?: string,
): IExportTrack | null => {
  const key = exportKey(m, artifact, format, board, rec);
  if (exportProgress.get()[key]) return null;
  const ctl = new AbortController();
  let id: string | null = null;
  let stopped = () => {};
  const drop = () => {
    const rest = { ...exportProgress.get() };
    delete rest[key];
    exportProgress.set(rest);
  };
  const stop = () => {
    if (id === null) return;
    void cancelDeckExport(m, artifact, id)
      .catch((error: unknown) =>
        toast(t('next.deck.menu.cancelFailed'), {
          tone: 'error',
          description: error instanceof Error ? error.message : undefined,
        }),
      )
      .then(stopped);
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
        const gone = new Promise<void>((resolve) => {
          stopped = resolve;
        }).then(() => {
          if (stopping.get(key) === gone) stopping.delete(key);
        });
        stopping.set(key, gone);
        stop();
      },
    },
  });
  return {
    signal: ctl.signal,
    stopping: stopping.get(key),
    job: (job) => {
      const first = id === null;
      id = job.id;
      // Stopped before the runtime had answered with the job's id.
      if (first && ctl.signal.aborted) {
        if (job.state === DECK_JOB.done || job.state === DECK_JOB.failed) stopped();
        else stop();
      }
      put({ progress: job.progress, slide: job.slide });
    },
    receiving: () => put({ receiving: true }),
    end: () => {
      if (!ctl.signal.aborted) drop();
      // It never came to a job there is to stop.
      else if (id === null) stopped();
    },
  };
};
