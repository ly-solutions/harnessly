// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { useAnswer } from './store';

afterEach(cleanup);

it('completes an unavailable breakdown and keeps a zero-activity breakdown distinct', async () => {
  const unavailable = Promise.withResolvers<string[] | null>();
  const empty = Promise.withResolvers<string[] | null>();
  const ask = vi.fn().mockReturnValueOnce(unavailable.promise).mockReturnValueOnce(empty.promise);
  const { result, rerender } = renderHook(({ key }: { key: string | null }) => useAnswer(key, ask, vi.fn()), {
    initialProps: { key: null as string | null },
  });
  expect(result.current.fresh).toBe(false);
  expect(ask).not.toHaveBeenCalled();
  rerender({ key: 'personal' });
  expect(result.current.fresh).toBe(false);
  await act(async () => unavailable.resolve(null));
  expect(result.current).toMatchObject({ fresh: true, data: null, error: null });
  rerender({ key: 'team' });
  expect(result.current.fresh).toBe(false);
  await act(async () => empty.resolve([]));
  expect(result.current).toMatchObject({ fresh: true, data: [], error: null });
  rerender({ key: null });
  expect(result.current.fresh).toBe(false);
  expect(ask).toHaveBeenCalledTimes(2);
});
