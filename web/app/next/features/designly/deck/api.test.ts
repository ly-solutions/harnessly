// The requests themselves: the screens' tests fake these functions, so nothing else runs them.
import { afterEach, expect, it, vi } from 'vitest';
import { cancelDeckExport } from '@/next/features/designly/deck/api';
import type { MachineId } from '@/next/protocol/v2';

afterEach(() => {
  vi.unstubAllGlobals();
});

it('stops an export by a request that names its job in the address and in the body', async () => {
  const fetched = vi.fn(async (_url: string, _init?: RequestInit) =>
    Response.json({
      id: 'j1',
      format: 'pdf',
      state: 'failed',
      progress: 0.4,
      file: null,
      error: 'Stopped',
      canceled: true,
      at: '2026-10-27T10:00:00Z',
    }),
  );
  vi.stubGlobal('fetch', fetched);

  const job = await cancelDeckExport('m1' as MachineId, 'demo', 'j1');

  expect(job).toMatchObject({ id: 'j1', state: 'failed', canceled: true });
  expect(fetched).toHaveBeenCalledTimes(1);
  const [url, init] = fetched.mock.calls[0];
  const at = new URL(url, 'https://hub.example.org');
  expect(at.pathname.endsWith('/design/deck/export')).toBe(true);
  expect(Object.fromEntries(at.searchParams)).toMatchObject({ artifact: 'demo', job: 'j1' });
  expect(init?.method).toBe('POST');
  expect(JSON.parse(String(init?.body))).toEqual({ artifact: 'demo', job: 'j1', cancel: true });
});
