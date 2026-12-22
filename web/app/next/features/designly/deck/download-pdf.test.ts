import { afterEach, describe, expect, it, vi } from 'vitest';
import { downloadPdf } from './download-pdf';
import { exportProgress } from './export-progress';

const { start, save, toast } = vi.hoisted(() => ({ start: vi.fn(), save: vi.fn(), toast: vi.fn() }));
vi.mock('./api', () => ({
  startDeckExport: start,
  deckExportHref: (_machine: string, _artifact: string, job: string) => '/exports/' + job,
}));
vi.mock('../sdk/toast', () => ({ toast }));
vi.mock('../pack-api', () => ({ saveBlob: save }));
vi.mock('@/next/i18n', () => ({ t: (key: string) => key }));

const file = (body: string, name = "filename*=UTF-8''%D0%9B%D0%B8%D1%81%D1%82.pdf") =>
  new Response(body, {
    headers: { 'Content-Type': 'application/pdf', 'Content-Disposition': 'attachment; ' + name },
  });
const pdf = '%PDF-1.4\n...\n%%EOF\n';
const job = { id: 'one', state: 'done', progress: 1 };

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

describe('saving the generated PDF', () => {
  it('immediately acknowledges the click, runs one job and saves the downloaded bytes under their Unicode name', async () => {
    start.mockResolvedValue(job);
    const get = vi.fn().mockResolvedValue(file(pdf));
    vi.stubGlobal('fetch', get);
    const first = downloadPdf('m1', 'project', 'Page.html');
    expect(Object.values(exportProgress.get())).toMatchObject([
      { name: 'Page.html', format: 'pdf', progress: 0 },
    ]);
    await Promise.all([first, downloadPdf('m1', 'project', 'Page.html')]);
    expect(exportProgress.get()).toEqual({});
    expect(start).toHaveBeenCalledTimes(1);
    expect(start).toHaveBeenCalledWith('m1', 'project', 'pdf', undefined, undefined, 'Page.html');
    expect(get).toHaveBeenCalledTimes(1);
    expect(save).toHaveBeenCalledTimes(1);
    const [blob, name] = save.mock.calls[0];
    expect(await blob.text()).toBe(pdf);
    expect(name).toBe('Лист.pdf');
    expect(toast).toHaveBeenLastCalledWith('next.deck.menu.pdfDownload', {
      tone: 'success',
      description: 'Лист.pdf',
    });
  });

  it.each([
    ['missing file', () => new Response(null, { status: 404 }), 'HTTP 404'],
    ['login document', () => new Response('<html>login</html>'), 'next.deck.menu.pdfInvalid'],
    ['empty result', () => file(''), 'next.deck.menu.pdfInvalid'],
    ['truncated print', () => file('%PDF-1.4\n1 0 obj'), 'next.deck.menu.pdfInvalid'],
  ] as const)('reports a %s and allows a retry', async (_title, broken, reason) => {
    start.mockResolvedValue(job);
    const get = vi
      .fn()
      .mockResolvedValueOnce(broken())
      .mockResolvedValueOnce(file(pdf, 'filename="page.pdf"'));
    vi.stubGlobal('fetch', get);
    await downloadPdf('m1', 'project');
    expect(save).not.toHaveBeenCalled();
    expect(toast).toHaveBeenLastCalledWith('next.deck.menu.pdfFailed', {
      tone: 'error',
      description: reason,
    });
    await downloadPdf('m1', 'project');
    expect(save.mock.calls[0][1]).toBe('page.pdf');
    expect(start).toHaveBeenCalledTimes(2);
  });

  it('reports the runtime error and keeps independent page exports separate', async () => {
    start.mockRejectedValue(new Error('renderer unavailable'));
    await Promise.all([downloadPdf('m1', 'project'), downloadPdf('m1', 'project', 'Page.html')]);
    expect(start).toHaveBeenCalledTimes(2);
    expect(save).not.toHaveBeenCalled();
    expect(toast).toHaveBeenLastCalledWith('next.deck.menu.pdfFailed', {
      tone: 'error',
      description: 'renderer unavailable',
    });
  });

  it('says plainly that the export was stopped elsewhere', async () => {
    start.mockResolvedValue({ id: 'one', state: 'failed', progress: 0, error: 'stopped', canceled: true });
    await downloadPdf('m1', 'project');
    expect(toast.mock.calls).toEqual([['next.deck.menu.exportStopped']]);
    expect(exportProgress.get()).toEqual({});
  });
});
