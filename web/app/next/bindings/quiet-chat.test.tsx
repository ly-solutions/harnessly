// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import QuietChat from '@/next/bindings/quiet-chat';
import { LOAD_DEADLINE_MS } from '@/next/ui/use-deadline';

vi.mock('@/next/features/composer/composer', () => ({ default: () => null }));
vi.mock('@/next/features/chat/feed', () => ({
  default: ({ failed, onRetryLoad }: { failed: boolean; onRetryLoad: () => void }) =>
    failed ? <button onClick={onRetryLoad}>Retry</button> : <span>Loading</span>,
}));

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it('bounds the wait for the machine list and gives each retry and chat a fresh deadline', () => {
  vi.useFakeTimers();
  const retry = vi.fn();
  const view = render(<QuietChat key="a" onRetry={retry} />);
  const advance = (ms: number) =>
    act(() => {
      vi.advanceTimersByTime(ms);
    });
  advance(LOAD_DEADLINE_MS);
  fireEvent.click(screen.getByRole('button'));
  expect(retry).toHaveBeenCalledOnce();
  expect(screen.queryByRole('button')).toBeNull();
  advance(LOAD_DEADLINE_MS - 1);
  view.rerender(<QuietChat key="b" onRetry={retry} />);
  advance(1);
  expect(screen.queryByRole('button')).toBeNull();
  advance(LOAD_DEADLINE_MS);
  expect(screen.getByRole('button')).toBeTruthy();
});
