// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { loadContext } from '@/next/commands/pages';
import { useContextWindow } from '@/next/bindings/use-context-window';

vi.mock('@/next/commands/pages', () => ({ loadContext: vi.fn() }));
vi.mock('@/next/stores/connection', () => ({ useLinkRestored: () => 0 }));

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

it('distinguishes an unknown Antigravity window from a reported zero and rereads it when a turn ends', async () => {
  const load = vi.mocked(loadContext);
  load.mockResolvedValueOnce({ r: 'failed', code: 'http', status: 404 });
  const { result, rerender } = renderHook(
    ({ working }) => useContextWindow('local', 'tab-test', working, true),
    {
      initialProps: { working: false },
    },
  );
  await act(async () => undefined);
  expect(result.current).toBeNull();
  rerender({ working: true });
  expect(load).toHaveBeenCalledTimes(1);

  const report = { usedTokens: 0, limitTokens: 1048576 };
  load.mockResolvedValueOnce({ ok: true, value: report });
  rerender({ working: false });
  await waitFor(() => expect(result.current).toEqual(report));
});

it('keeps hiding an empty estimate for other providers', async () => {
  vi.mocked(loadContext).mockResolvedValueOnce({ ok: true, value: { usedTokens: 0, limitTokens: 200000 } });
  const { result } = renderHook(() => useContextWindow('local', 'tab-test', false));
  await act(async () => undefined);
  expect(result.current).toBeNull();
});
