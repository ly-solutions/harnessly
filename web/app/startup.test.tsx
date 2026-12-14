// @vitest-environment jsdom
import { act, lazy, Suspense } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import { Startup, StartupBoundary } from './startup';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
it('keeps recovery visible through a stalled and rejected workspace import', async () => {
  vi.useFakeTimers();
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const el = document.createElement('div');
  const root = createRoot(el, { onCaughtError: () => undefined });
  let reject!: (e: Error) => void;
  const Shell = lazy(
    () =>
      new Promise<{ default: () => null }>((_, fail) => {
        reject = fail;
      }),
  );
  await act(async () =>
    root.render(
      <StartupBoundary>
        <Suspense fallback={<Startup />}>
          <Shell />
        </Suspense>
      </StartupBoundary>,
    ),
  );
  expect(el.querySelector('[role=status]')).toBeTruthy();
  act(() => vi.advanceTimersByTime(15000));
  expect(el.querySelector('button')).toBeTruthy();
  await act(async () => reject(new Error('chunk unavailable')));
  expect(el.querySelector('[role=alert] button')).toBeTruthy();
  act(() => root.unmount());
});
