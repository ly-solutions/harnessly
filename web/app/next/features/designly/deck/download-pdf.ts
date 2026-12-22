import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import type { IPageView } from '../page-view';
import { saveBlob } from '../pack-api';
import { toast } from '../sdk/toast';
import { deckExportHref } from './api';
import { DECK_EXPORT_GIVE_UP_MS, runDeckExport } from './exports';
import { ExportStopped, trackExport } from './export-progress';

/** Runtime and hub both send an ASCII fallback and, for Unicode titles, a UTF-8 filename. */
const pdfName = (disposition: string): string => {
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(disposition)?.[1];
  if (encoded) {
    try {
      return decodeURIComponent(encoded);
    } catch {
      // A malformed extended name still has the ASCII fallback.
    }
  }
  return /filename="([^"]+)"/i.exec(disposition)?.[1] || 'design.pdf';
};

/** One interactive download, including errors received after the render job has finished. */
export const downloadPdf = async (
  machine: MachineId,
  artifact: string,
  board?: string,
  view?: () => Promise<IPageView | null>,
): Promise<void> => {
  const track = trackExport(machine, artifact, 'pdf', board);
  if (!track) return;
  try {
    await track.stopping;
    const now = await view?.();
    track.signal.throwIfAborted();
    const job = await runDeckExport(machine, artifact, 'pdf', {
      board,
      ...(now ? { view: now } : {}),
      quiet: true,
      onJob: track.job,
      signal: track.signal,
    });
    track.receiving();
    const res = await fetch(deckExportHref(machine, artifact, job.id), {
      credentials: 'same-origin',
      cache: 'no-store',
      signal: AbortSignal.any([track.signal, AbortSignal.timeout(DECK_EXPORT_GIVE_UP_MS)]),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const disposition = res.headers.get('Content-Disposition') ?? '';
    if (
      !/^attachment(?:;|$)/i.test(disposition) ||
      res.headers.get('Content-Type')?.split(';')[0] !== 'application/pdf'
    ) {
      throw new Error(t('next.deck.menu.pdfInvalid'));
    }
    const file = await res.blob();
    if (
      (await file.slice(0, 5).text()) !== '%PDF-' ||
      !(await file.slice(-1024).text()).trimEnd().endsWith('%%EOF')
    ) {
      throw new Error(t('next.deck.menu.pdfInvalid'));
    }
    const name = pdfName(disposition);
    saveBlob(file, name);
    toast(t('next.deck.menu.pdfDownload'), { tone: 'success', description: name });
    if (job.note) toast(t('next.deck.menu.exportNote'), { description: job.note });
  } catch (error) {
    if (track.signal.aborted) return;
    if (error instanceof ExportStopped) {
      toast(t('next.deck.menu.exportStopped'));
      return;
    }
    toast(t('next.deck.menu.pdfFailed'), {
      tone: 'error',
      description: error instanceof Error ? error.message : undefined,
    });
  } finally {
    track.end();
  }
};
