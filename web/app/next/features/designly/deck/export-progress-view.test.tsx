// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { downloadPdf } from './download-pdf';
import ExportProgressView from './export-progress-view';

const api = vi.hoisted(() => ({
  startDeckExport: vi.fn(),
  fetchDeckExport: vi.fn(),
  cancelDeckExport: vi.fn(() => Promise.resolve({})),
  deckExportHref: () => '/pdf',
}));
const toast = vi.hoisted(() => vi.fn());
vi.mock('./api', () => api);
vi.mock('../sdk/toast', () => ({ toast }));
vi.mock('@/next/i18n', () => ({
  t: (key: string, v?: { n: number; of: number }) => (v ? `${key} ${v.n}/${v.of}` : key),
}));

afterEach(() => {
  cleanup();
  setScheduler('frame');
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it('keeps the spinner on screen through the slow start, polling and file transfer, and removes it on failure', async () => {
  vi.useFakeTimers();
  setScheduler('sync');
  let start!: () => void;
  api.startDeckExport.mockImplementation(
    () =>
      new Promise((resolve) => {
        start = () => resolve({ id: 'one', state: 'running', progress: 0.4 });
      }),
  );
  api.fetchDeckExport.mockResolvedValue({ id: 'one', state: 'done', progress: 1 });
  let finish!: () => void;
  vi.stubGlobal(
    'fetch',
    vi.fn(
      () =>
        new Promise((resolve) => {
          finish = () => resolve(new Response(null, { status: 404 }));
        }),
    ),
  );

  render(<ExportProgressView />);
  let saving!: Promise<void>;
  await act(async () => {
    saving = downloadPdf('m1', 'project', 'Page.html');
    await downloadPdf('m1', 'project', 'Page.html');
    await vi.advanceTimersByTimeAsync(8000);
  });
  const status = () => screen.getByRole('status');
  expect(status().textContent).toContain('Page.html');
  expect(status().querySelector('[data-busy="true"] > .hx-spin')).toBeTruthy();
  expect(api.startDeckExport).toHaveBeenCalledTimes(1);
  expect(toast).not.toHaveBeenCalled();
  await act(async () => start());
  expect(status().textContent).toContain('40%');
  await act(async () => {
    await vi.advanceTimersByTimeAsync(800);
  });
  expect(status().textContent).toContain('next.deck.menu.pdfReceiving');
  await act(async () => {
    finish();
    await saving;
  });
  expect(screen.queryByRole('status')).toBeNull();
  expect(toast).toHaveBeenLastCalledWith('next.deck.menu.pdfFailed', {
    tone: 'error',
    description: 'HTTP 404',
  });
});

it('says which slide the export is at and stops it by its button', async () => {
  vi.useFakeTimers();
  setScheduler('sync');
  toast.mockClear();
  api.startDeckExport.mockResolvedValue({
    id: 'two',
    state: 'running',
    progress: 0.1,
    slide: { at: 4, of: 35 },
  });
  render(<ExportProgressView />);
  let saving!: Promise<void>;
  await act(async () => {
    saving = downloadPdf('m1', 'project');
    await vi.advanceTimersByTimeAsync(10);
  });
  expect(screen.getByRole('status').textContent).toContain('next.deck.menu.exportSlide 4/35');
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'next.deck.menu.exportCancel' }));
    await saving;
  });
  expect(api.cancelDeckExport).toHaveBeenCalledWith('m1', 'project', 'two');
  expect(screen.queryByRole('status')).toBeNull();
  expect(toast).not.toHaveBeenCalled();
});
