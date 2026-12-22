// A deck's export, start to finish: ask the runtime for the file, follow the job until it is done, hand the file to
// the browser's download. The panel of exports (export-progress) shows it meanwhile, with the slide it is at and «Отмена».
import { deckExportHref, fetchDeckExport, startDeckExport } from '@/next/features/designly/deck/api';
import {
  DECK_EXPORT,
  DECK_JOB,
  type IDeckExportJob,
  type TDeckExport,
} from '@/next/features/designly/deck/types';
import { RuntimeError } from '@/next/core/net/runtime-json';
import type { IPageView } from '@/next/features/designly/page-view';
import {
  ExportStopped,
  exportKey,
  trackExport,
  type IExportTrack,
} from '@/next/features/designly/deck/export-progress';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/features/designly/sdk/toast';

export const DECK_EXPORT_POLL_MS = 800;
/** A job that has not finished in this long is given up on here (the runtime stops it at 40 minutes). */
export const DECK_EXPORT_GIVE_UP_MS = 45 * 60 * 1000;
/** Polls that may fail in a row (a network blip) before the export is called lost. */
const POLL_FAILURES = 3;

export interface IDeckExportOptions {
  /** The recording to render (mp4). */
  rec?: string;
  /** A PDF also kept for the guests. */
  publish?: boolean;
  /** A PDF or an HTML of one board (its id or path). */
  board?: string;
  /** A PNG or a PDF of the board as it stands on the person's screen. */
  view?: IPageView;
  /** Called with the job as it moves. */
  onJob?: (job: IDeckExportJob) => void;
  /** A guest-facing or background export says nothing and downloads nothing. */
  quiet?: boolean;
  /** An mp4 is not downloaded when it finishes unless this is true: the person picks it up in the montage. */
  download?: boolean;
  signal?: AbortSignal;
}

const wait = (ms: number, signal?: AbortSignal) =>
  new Promise<void>((resolve, reject) => {
    if (signal?.aborted) {
      reject(signal.reason ?? new DOMException('Aborted', 'AbortError'));
      return;
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      reject(signal?.reason ?? new DOMException('Aborted', 'AbortError'));
    };
    signal?.addEventListener('abort', onAbort, { once: true });
  });

/** Hands a finished file to the browser: an anchor the page clicks, the server names the file. */
export const downloadDeckFile = (href: string) => {
  const a = document.createElement('a');
  a.href = href;
  a.download = '';
  a.rel = 'noopener';
  document.body.appendChild(a);
  a.click();
  a.remove();
};

/**
 * Follows a job to its end; resolves with the finished job, throws with the runtime's reason when it failed and
 * ExportStopped when it was stopped.
 */
export const followDeckExport = async (
  m: MachineId,
  artifact: string,
  first: IDeckExportJob,
  opts: Pick<IDeckExportOptions, 'onJob' | 'signal'> = {},
): Promise<IDeckExportJob> => {
  const started = Date.now();
  let job = first;
  let failures = 0;
  for (;;) {
    opts.onJob?.(job);
    if (opts.signal?.aborted) throw opts.signal.reason ?? new DOMException('Aborted', 'AbortError');
    if (job.state === DECK_JOB.done) return job;
    if (job.canceled) throw new ExportStopped(job.error ?? t('next.deck.menu.exportStopped'));
    if (job.state === DECK_JOB.failed) throw new RuntimeError(job.error ?? t('next.deck.menu.failed'));
    if (Date.now() - started > DECK_EXPORT_GIVE_UP_MS) throw new RuntimeError(t('next.deck.menu.failed'));
    await wait(DECK_EXPORT_POLL_MS, opts.signal);
    try {
      job = await fetchDeckExport(m, artifact, first.id, opts.signal);
      failures = 0;
    } catch (error) {
      if (opts.signal?.aborted) throw error;
      failures += 1;
      if (failures >= POLL_FAILURES) throw error;
    }
  }
};

/** The exports the panel shows, for the next press of the same one. */
const running = new Map<string, Promise<IDeckExportJob>>();

/**
 * Builds one export and downloads it. The panel shows it from the press to the end; a failure says why in the runtime's
 * words. Resolves with the finished job; rejects when it failed or was stopped (and has already said so). Pressed again
 * while it is on the panel, it is the same export: one file comes.
 */
export const runDeckExport = (
  m: MachineId,
  artifact: string,
  format: TDeckExport,
  opts: IDeckExportOptions = {},
): Promise<IDeckExportJob> => {
  if (opts.quiet) return build(m, artifact, format, opts, null);
  const key = exportKey(m, artifact, format, opts.board, opts.rec);
  const track = trackExport(m, artifact, format, opts.board, opts.rec);
  if (!track) return running.get(key) ?? Promise.reject(new ExportStopped());
  const run = build(m, artifact, format, opts, track).finally(() => {
    if (running.get(key) === run) running.delete(key);
  });
  running.set(key, run);
  return run;
};

const build = async (
  m: MachineId,
  artifact: string,
  format: TDeckExport,
  opts: IDeckExportOptions,
  track: IExportTrack | null,
): Promise<IDeckExportJob> => {
  const signal = opts.signal ?? track?.signal;
  try {
    if (track?.stopping) {
      await track.stopping;
      signal?.throwIfAborted();
    }
    const first = await startDeckExport(
      m,
      artifact,
      format,
      opts.rec,
      opts.publish,
      opts.board,
      ...(opts.view ? [opts.view] : []),
    );
    const done = await followDeckExport(m, artifact, first, {
      signal,
      onJob: (job) => {
        track?.job(job);
        opts.onJob?.(job);
      },
    });
    if ((opts.download ?? format !== DECK_EXPORT.mp4) && !opts.quiet) {
      downloadDeckFile(deckExportHref(m, artifact, done.id));
    }
    if (done.note && !opts.quiet) toast(t('next.deck.menu.exportNote'), { description: done.note });
    return done;
  } catch (error) {
    if (error instanceof ExportStopped) {
      if (!signal?.aborted && !opts.quiet) toast(t('next.deck.menu.exportStopped'));
    } else if (!signal?.aborted && !opts.quiet) {
      toast(t('next.deck.menu.failed'), {
        tone: 'error',
        description: error instanceof Error ? error.message : undefined,
      });
    }
    throw error;
  } finally {
    track?.end();
  }
};
