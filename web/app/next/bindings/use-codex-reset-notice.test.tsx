// @vitest-environment jsdom
import { cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useCodexResetNotice } from '@/next/bindings/use-codex-reset-notice';
import { dropResetNews } from '@/next/stores/codex-resets';
import { putMachines, type FleetMachine } from '@/next/stores/machines';
import { toast } from '@/next/ui/toast';

vi.mock('@/next/ui/toast', () => ({ toast: vi.fn() }));

const machine = (status: string) =>
  ({
    id: 'm1',
    name: 'laptop',
    host: 'laptop',
    reach: 'online',
    lastSeenAt: null,
    runtime: null,
    agents: [{ provider: 'codex', version: '1', status, models: [], canSwitchModel: true }],
  }) as unknown as FleetMachine;

beforeEach(() => {
  localStorage.clear();
  dropResetNews();
  vi.mocked(toast).mockClear();
  vi.stubGlobal(
    'fetch',
    vi.fn(() =>
      Promise.resolve(
        Response.json({
          on: true,
          checkedAt: Date.now(),
          source: { name: 'news.example.org', url: 'https://news.example.org/' },
          announced: { id: 'b', kind: 'full', at: Date.now(), for: Date.now() + 3_600_000 },
        }),
      ),
    ),
  );
});
afterEach(() => {
  cleanup();
  putMachines([]);
  vi.unstubAllGlobals();
});

it('tells an announced reset once, whatever pages open after it', async () => {
  putMachines([machine('ready')]);
  const first = renderHook(() => useCodexResetNotice());
  await waitFor(() => expect(toast).toHaveBeenCalledOnce());
  expect(vi.mocked(toast).mock.calls[0][0]).toBe('A Codex limits reset is announced');
  expect(vi.mocked(toast).mock.calls[0][1]).toMatchObject({ tone: 'info' });
  first.unmount();
  dropResetNews();
  renderHook(() => useCodexResetNotice());
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
  await Promise.resolve();
  expect(toast).toHaveBeenCalledOnce();
});

it('asks nothing for a person without Codex', async () => {
  putMachines([machine('missing')]);
  renderHook(() => useCodexResetNotice());
  await Promise.resolve();
  expect(fetch).not.toHaveBeenCalled();
});
