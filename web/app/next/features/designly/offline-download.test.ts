// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { setDataSaver } from '@/next/core/net/data-saver';
import { offlineDownload, preloadDesign } from './offline-download';

const save = vi.hoisted(() => vi.fn());
const build = vi.hoisted(() => vi.fn(async () => ({ id: 'job' })));
vi.mock('@/next/offline/client', () => ({ copyWriter: () => save }));
vi.mock('./deck/exports', () => ({ runDeckExport: build }));
vi.mock('./deck/api', () => ({ deckExportHref: () => '/export' }));
vi.mock('./sdk/toast', () => ({ toast: vi.fn() }));

afterEach(() => {
  setDataSaver(false);
  vi.unstubAllGlobals();
});

it('skips the background design export but still makes an explicit offline copy', async () => {
  const request = vi.fn();
  vi.stubGlobal('navigator', { onLine: true, locks: { request } });
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async () =>
        new Response('board', {
          headers: { 'Content-Disposition': 'attachment', 'Content-Type': 'text/html' },
        }),
    ),
  );
  setDataSaver(true);
  preloadDesign('m', 'board', 'Sketch', 4);
  expect(request).not.toHaveBeenCalled();
  await offlineDownload('m', 'board', 'Sketch')[0].pick();
  expect(build).toHaveBeenCalledWith('m', 'board', 'html', { quiet: true });
  expect(save).toHaveBeenCalledWith(['design', 'm', 'board'], 'Sketch', 'html', expect.any(Blob), undefined);
});
