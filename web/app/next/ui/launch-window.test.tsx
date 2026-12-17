// @vitest-environment jsdom
import { act, cleanup, render, renderHook } from '@testing-library/react';
import { StrictMode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { LaunchWindow, LaunchPending, LaunchFailed, LAUNCH_MIN_MS, useFrameLaunch } from './launch-window';
import LazyView, { preloadView } from './lazy-view';

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});
const advance = (ms: number) =>
  act(() => {
    vi.advanceTimersByTime(ms);
  });
const paint = () =>
  act(() => {
    vi.advanceTimersToNextFrame();
    vi.advanceTimersToNextFrame();
  });
const art = <div role="status">Opening</div>;
function Flow({ stage }: { stage: string }) {
  return (
    <StrictMode>
      <LaunchWindow>
        {stage === 'chunk' && <LaunchPending>{art}</LaunchPending>}
        {stage === 'data' && (
          <section>
            <LaunchPending>{art}</LaunchPending>
          </section>
        )}
        {stage === 'failed' && <LaunchFailed />}
        {stage === 'ready' && <button>Ready</button>}
      </LaunchWindow>
    </StrictMode>
  );
}
describe('first launch', () => {
  it('uses one deadline for the chunk and data and keeps a single animation mounted', () => {
    const ui = render(<Flow stage="chunk" />);
    const first = ui.getByRole('status');
    paint();
    advance(400);
    ui.rerender(<Flow stage="data" />);
    advance(170);
    ui.rerender(<Flow stage="ready" />);
    advance(LAUNCH_MIN_MS - 571);
    expect(ui.getByRole('status')).toBe(first);
    expect(ui.queryByRole('button')).toBeNull();
    advance(1);
    expect(ui.queryByRole('status')).toBeNull();
    expect(ui.getByRole('button')).toBeTruthy();
  });
  it('does not spend the display time before the first paint', () => {
    const ui = render(<Flow stage="chunk" />);
    ui.rerender(<Flow stage="ready" />);
    advance(LAUNCH_MIN_MS);
    expect(ui.getByRole('status')).toBeTruthy();
    advance(40);
    expect(ui.getByRole('button')).toBeTruthy();
  });
  it('does not add time to a slow launch', () => {
    const ui = render(<Flow stage="data" />);
    advance(1500);
    expect(ui.getByRole('status')).toBeTruthy();
    ui.rerender(<Flow stage="ready" />);
    expect(ui.queryByRole('status')).toBeNull();
  });
  it('does not hide errors or leave timers on navigation', () => {
    const ui = render(<Flow stage="chunk" />);
    ui.rerender(<Flow stage="failed" />);
    expect(ui.queryByRole('status')).toBeNull();
    ui.rerender(<Flow stage="data" />);
    ui.rerender(<Flow stage="ready" />);
    ui.unmount();
    expect(vi.getTimerCount()).toBe(0);
  });
  it('opens preloaded pages in the first render', async () => {
    const load = vi.fn(async () => ({ default: () => <button>Ready</button> }));
    await preloadView(load);
    const ui = render(
      <LazyView launch load={load} props={{}} title="Page" fallback={<LaunchPending>{art}</LaunchPending>} />,
    );
    expect(ui.queryByRole('status')).toBeNull();
    expect(ui.getByRole('button')).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });
  it('holds a new package frame only, never a ready frame or plain skeleton', () => {
    const run = (loading: boolean, custom: boolean) =>
      renderHook(() => useFrameLaunch('home', loading, custom));
    expect(run(false, true).result.current).toBe(false);
    expect(run(true, false).result.current).toBe(false);
    const frame = renderHook((loading: boolean) => useFrameLaunch('home', loading, true), {
      initialProps: true,
    });
    paint();
    frame.rerender(false);
    advance(LAUNCH_MIN_MS - 1);
    expect(frame.result.current).toBe(true);
    advance(1);
    expect(frame.result.current).toBe(false);
  });
});
