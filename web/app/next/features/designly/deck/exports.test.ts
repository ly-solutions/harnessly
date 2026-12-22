// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { IDeckExportJob } from '@/next/features/designly/deck/types';

const api = vi.hoisted(() => ({
  startDeckExport: vi.fn(),
  fetchDeckExport: vi.fn(),
  cancelDeckExport: vi.fn(),
  deckExportHref: vi.fn((_m: string, artifact: string, job: string) => `/dl?artifact=${artifact}&job=${job}`),
}));
const toast = vi.hoisted(() => vi.fn());
vi.mock('@/next/features/designly/deck/api', () => api);
vi.mock('@/next/ui/toast', () => ({ toast }));
vi.mock('@/next/features/designly/sdk/toast', () => ({ toast }));
vi.mock('@/next/i18n', () => ({ t: (key: string) => key }));

import { ExportStopped, exportProgress } from '@/next/features/designly/deck/export-progress';
import { DECK_EXPORT_POLL_MS, followDeckExport, runDeckExport } from '@/next/features/designly/deck/exports';

const job = (over: Partial<IDeckExportJob>): IDeckExportJob => ({
  id: 'j1',
  format: 'pdf',
  state: 'queued',
  progress: 0,
  file: null,
  error: null,
  at: '2026-10-27T10:00:00Z',
  ...over,
});

describe('runDeckExport', () => {
  let clicked: string[];
  beforeEach(() => {
    vi.useFakeTimers();
    clicked = [];
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      clicked.push(this.getAttribute('href') ?? '');
    });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.clearAllMocks();
  });

  it('follows the job with the slide it is at and downloads the file', async () => {
    api.startDeckExport.mockResolvedValue(job({ state: 'queued' }));
    api.fetchDeckExport
      .mockResolvedValueOnce(job({ state: 'running', progress: 0.4, slide: { at: 4, of: 35 } }))
      .mockResolvedValueOnce(job({ state: 'done', progress: 1, file: 'j1.pdf' }));
    const seen: number[] = [];
    const run = runDeckExport('m1', 'demo', 'pdf', { onJob: (j) => seen.push(j.progress) });
    expect(Object.values(exportProgress.get())).toMatchObject([{ name: 'demo', format: 'pdf', progress: 0 }]);
    await vi.advanceTimersByTimeAsync(DECK_EXPORT_POLL_MS);
    expect(Object.values(exportProgress.get())[0].slide).toEqual({ at: 4, of: 35 });
    await vi.advanceTimersByTimeAsync(DECK_EXPORT_POLL_MS * 3);
    const done = await run;
    expect(done.state).toBe('done');
    expect(exportProgress.get()).toEqual({});
    expect(seen).toEqual([0, 0.4, 1]);
    expect(clicked).toEqual(['/dl?artifact=demo&job=j1']);
  });

  it('says what a finished file goes without', async () => {
    api.startDeckExport.mockResolvedValue(job({ state: 'done', progress: 1, note: 'no a.png' }));
    await runDeckExport('m1', 'demo', 'pptx');
    expect(toast).toHaveBeenLastCalledWith('next.deck.menu.exportNote', { description: 'no a.png' });
    await runDeckExport('m1', 'demo', 'pptx', { quiet: true });
    expect(toast).toHaveBeenCalledTimes(1);
  });

  it('asks for the guests copy of a PDF and for a recording of a video', async () => {
    api.startDeckExport.mockResolvedValue(job({ state: 'done', progress: 1 }));
    await runDeckExport('m1', 'demo', 'pdf', { publish: true });
    expect(api.startDeckExport).toHaveBeenCalledWith('m1', 'demo', 'pdf', undefined, true, undefined);
    api.startDeckExport.mockResolvedValue(job({ format: 'mp4', state: 'done', progress: 1 }));
    await runDeckExport('m1', 'demo', 'mp4', { rec: 'r1' });
    expect(api.startDeckExport).toHaveBeenLastCalledWith('m1', 'demo', 'mp4', 'r1', undefined, undefined);
    // A video is picked up from the montage, not downloaded here, unless it is asked for.
    expect(clicked).toHaveLength(1);
    await runDeckExport('m1', 'demo', 'mp4', { rec: 'r1', download: true });
    expect(clicked).toHaveLength(2);
  });

  it('asks for the HTML of one board, by its path', async () => {
    api.startDeckExport.mockResolvedValue(job({ format: 'html', state: 'done', progress: 1 }));
    await runDeckExport('m1', 'demo', 'html', { board: 'Главная.dc.html' });
    expect(api.startDeckExport).toHaveBeenLastCalledWith(
      'm1',
      'demo',
      'html',
      undefined,
      undefined,
      'Главная.dc.html',
    );
  });

  it('says why a job failed, in the runtime words', async () => {
    api.startDeckExport.mockResolvedValue(job({ state: 'failed', error: 'Chrome is not installed' }));
    await expect(runDeckExport('m1', 'demo', 'pdf')).rejects.toThrow('Chrome is not installed');
    expect(toast).toHaveBeenLastCalledWith('next.deck.menu.failed', {
      tone: 'error',
      description: 'Chrome is not installed',
    });
    expect(clicked).toEqual([]);
  });

  it('calls the export lost after three polls fail in a row, not after one', async () => {
    api.fetchDeckExport
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValueOnce(job({ state: 'running' }))
      .mockRejectedValue(new Error('gone'));
    const run = followDeckExport('m1', 'demo', job({}));
    const caught = run.catch((e: Error) => e.message);
    await vi.advanceTimersByTimeAsync(DECK_EXPORT_POLL_MS * 6);
    expect(await caught).toBe('gone');
    expect(api.fetchDeckExport).toHaveBeenCalledTimes(5);
  });

  it('stops quietly when aborted', async () => {
    api.startDeckExport.mockResolvedValue(job({ state: 'running' }));
    const ctl = new AbortController();
    const run = runDeckExport('m1', 'demo', 'pdf', { signal: ctl.signal });
    const caught = run.catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(10);
    ctl.abort();
    await vi.advanceTimersByTimeAsync(10);
    expect(await caught).toBeDefined();
    expect(toast).not.toHaveBeenCalled();
  });

  it('stops the job itself on «Отмена», also when it is pressed before the job has an id', async () => {
    const press = () => Object.values(exportProgress.get())[0].cancel();
    api.cancelDeckExport.mockResolvedValue(job({ state: 'failed', canceled: true }));
    api.startDeckExport.mockResolvedValue(job({ state: 'running' }));
    const caught = runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(10);
    press();
    expect(api.cancelDeckExport).toHaveBeenCalledWith('m1', 'demo', 'j1');
    expect(exportProgress.get()).toEqual({});
    await caught;

    const early = runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e);
    press();
    expect(api.cancelDeckExport).toHaveBeenCalledTimes(1);
    await early;
    expect(api.cancelDeckExport).toHaveBeenCalledTimes(2);
    expect(toast).not.toHaveBeenCalled();
    expect(clicked).toEqual([]);

    // An older runtime does not know how: the person is told that the export goes on.
    api.cancelDeckExport.mockRejectedValue(new Error('Unknown format'));
    const old = runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(10);
    press();
    await old;
    expect(toast).toHaveBeenLastCalledWith('next.deck.menu.cancelFailed', {
      tone: 'error',
      description: 'Unknown format',
    });
  });

  it('is one export however many times it is pressed, and one «Отмена» ends it without an error', async () => {
    api.cancelDeckExport.mockResolvedValue(job({ state: 'failed', canceled: true }));
    api.startDeckExport.mockResolvedValue(job({ state: 'running' }));
    api.fetchDeckExport.mockResolvedValue(job({ state: 'failed', error: 'stopped', canceled: true }));
    const presses = [1, 2].map(() => runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e));
    // Another recording is another video.
    const video = runDeckExport('m1', 'demo', 'mp4', { rec: 'r1' }).catch((e: unknown) => e);
    const other = runDeckExport('m1', 'demo', 'mp4', { rec: 'r2' }).catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(10);
    expect(api.startDeckExport).toHaveBeenCalledTimes(3);
    expect(Object.values(exportProgress.get())).toHaveLength(3);
    for (const { cancel } of Object.values(exportProgress.get())) cancel();
    await vi.advanceTimersByTimeAsync(DECK_EXPORT_POLL_MS * 2);
    await Promise.all([...presses, video, other]);
    expect(api.cancelDeckExport).toHaveBeenCalledTimes(3);
    expect(toast).not.toHaveBeenCalled();
  });

  it('says plainly that an export was stopped elsewhere', async () => {
    api.startDeckExport.mockResolvedValue(job({ state: 'running' }));
    api.fetchDeckExport.mockResolvedValue(job({ state: 'failed', error: 'stopped', canceled: true }));
    const caught = runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e);
    await vi.advanceTimersByTimeAsync(DECK_EXPORT_POLL_MS);
    expect(await caught).toBeInstanceOf(ExportStopped);
    expect(toast.mock.calls).toEqual([['next.deck.menu.exportStopped']]);
  });

  it('starts anew after «Отмена» only when the stopped one is really over', async () => {
    const press = () => Object.values(exportProgress.get())[0].cancel();
    const answers: ((j: IDeckExportJob) => void)[] = [];
    api.startDeckExport.mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
    let stopped!: () => void;
    api.cancelDeckExport.mockImplementation(
      () => new Promise<void>((resolve) => (stopped = () => resolve(undefined))),
    );
    // «Отмена» before the runtime has answered the start, and the same export at once again.
    const first = runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e);
    press();
    const second = runDeckExport('m1', 'demo', 'pptx');
    await vi.advanceTimersByTimeAsync(10);
    expect(api.startDeckExport).toHaveBeenCalledTimes(1);
    answers[0](job({ id: 'old', state: 'running' }));
    await first;
    await vi.advanceTimersByTimeAsync(10);
    expect(api.cancelDeckExport.mock.calls).toEqual([['m1', 'demo', 'old']]);
    expect(api.startDeckExport).toHaveBeenCalledTimes(1);
    stopped();
    await vi.advanceTimersByTimeAsync(10);
    expect(api.startDeckExport).toHaveBeenCalledTimes(2);
    answers[1](job({ id: 'new', state: 'done', progress: 1 }));
    expect((await second).id).toBe('new');
    expect(clicked).toEqual(['/dl?artifact=demo&job=new']);

    // A start the runtime refused leaves nothing to wait for.
    api.startDeckExport.mockRejectedValueOnce(new Error('busy'));
    const refused = runDeckExport('m1', 'demo', 'pptx').catch((e: unknown) => e);
    press();
    await refused;
    api.startDeckExport.mockResolvedValue(job({ id: 'next', state: 'done', progress: 1 }));
    expect((await runDeckExport('m1', 'demo', 'pptx')).id).toBe('next');
    expect(toast).not.toHaveBeenCalled();
  });
});
