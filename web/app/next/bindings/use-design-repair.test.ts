// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { expect, vi, it, afterEach } from 'vitest';
import { useDesignRepair } from './use-design-repair';
const f = vi.hoisted(() => ({ send: vi.fn(() => 'message'), working: true, status: 'submitting' }));
vi.mock('@/next/commands', () => ({ sendMessage: f.send }));
vi.mock('@/next/stores/conversations', () => ({
  useConversation: () => ({
    state: { k: f.working ? 'working' : 'ready', turnId: 'one' },
    lastTurn: { id: 'one', endedAt: Date.now(), status: 'done' },
    queue: { count: 0 },
  }),
}));
vi.mock('@/next/stores/messages', () => ({
  useMessage: (id: string | null) => (id ? { state: { k: f.status } } : null),
}));
vi.mock('@/next/core/clock', () => ({ machineNow: () => Date.now() }));
vi.mock('@/next/stores/conversation', () => ({ key: () => 'row', turnStore: 'turn', entryStore: 'entry' }));
vi.mock('@/next/core/store', () => ({
  useKey: (store: string) =>
    store === 'turn'
      ? { turn: { status: 'done', outputs: [{ kind: 'design', ref: 'shop', pages: ['catalog'] }] } }
      : { t: 'user', text: 'edit' },
}));
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  localStorage.clear();
  f.send.mockClear();
});
it('only follows up for the page written by a live, now completed turn and waits for delivery', () => {
  vi.useFakeTimers();
  const { result, rerender } = renderHook(
    (page: string) =>
      useDesignRepair('machine' as Parameters<typeof useDesignRepair>[0], 'tab-a', 'shop', page),
    { initialProps: 'other' },
  );
  act(() => result.current.onBlockingIssue('other'));
  f.working = false;
  rerender('other');
  act(() => vi.advanceTimersByTime(2000));
  expect(f.send).not.toHaveBeenCalled();
  rerender('catalog');
  act(() => result.current.onBlockingIssue('catalog'));
  act(() => vi.advanceTimersByTime(1400));
  expect(f.send).toHaveBeenCalledTimes(1);
  expect(result.current.repair).toBe('sending');
  f.status = 'in-turn';
  rerender('catalog');
  expect(result.current.repair).toBe('working');
  f.status = 'failed';
  rerender('catalog');
  expect(result.current.repair).toBe('undelivered');
  act(() => vi.advanceTimersByTime(2000));
  expect(f.send).toHaveBeenCalledTimes(1);
});
