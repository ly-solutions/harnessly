// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { loadMachineMove, readMove, retryMachineMove } from '@/next/features/settings/machine-move';
import { forgetReads } from '@/next/stores/kept-reads';
import { machineMoveStore, retryMove, useMachineMove } from '@/next/stores/machine-move';

vi.mock('@/next/features/settings/machine-move', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/next/features/settings/machine-move')>()),
  loadMachineMove: vi.fn(),
  retryMachineMove: vi.fn(),
}));

const moving = readMove({ migration: 'm', total: 3, pending: 1 });
const stopped = readMove({ migration: 'm', total: 3, failed: 1 });
const read = vi.mocked(loadMachineMove);
const retry = vi.mocked(retryMachineMove);
const watch = () => renderHook(() => useMachineMove('host', true));
const tick = (ms: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });

beforeEach(() => {
  vi.useFakeTimers();
  setScheduler('sync');
  read.mockReset().mockResolvedValue(moving);
  retry.mockReset().mockResolvedValue(moving);
});

afterEach(() => {
  cleanup();
  forgetReads();
  setScheduler('frame');
  vi.useRealTimers();
});

describe('machine move polling', () => {
  it('shares one timer and rejects a poll of an earlier mount with the same machine id', async () => {
    const previous = readMove({ migration: 'm', total: 3, pending: 2 });
    let finish!: () => void;
    read.mockReturnValueOnce(new Promise((resolve) => (finish = () => resolve(previous))));
    watch().unmount();
    const first = watch();
    const second = watch();
    await tick(0);
    await act(async () => finish());
    expect(second.result.current).toEqual(moving);
    expect(read).toHaveBeenCalledTimes(2);
    first.unmount();
    await tick(15_000);
    expect(read).toHaveBeenCalledTimes(3);
    second.unmount();
    await tick(300_000);
    expect(read).toHaveBeenCalledTimes(3);
  });

  it('keeps the successful retry and its fast poll when an older read arrives', async () => {
    let finish!: () => void;
    read.mockReturnValueOnce(new Promise((resolve) => (finish = () => resolve(stopped))));
    const current = watch();
    await act(async () => {
      expect(await retryMove('host')).toBe(true);
      finish();
    });
    expect(current.result.current).toEqual(moving);
    await tick(15_000);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it('keeps the quiet poll when a retry fails', async () => {
    read.mockResolvedValueOnce(stopped);
    retry.mockResolvedValueOnce(null);
    const current = watch();
    await tick(0);
    expect(await retryMove('host')).toBe(false);
    await tick(299_999);
    expect(current.result.current).toEqual(stopped);
    expect(read).toHaveBeenCalledTimes(1);
    await tick(1);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it('does not undo a later successful retry from a second reader', async () => {
    let finish!: () => void;
    retry.mockReturnValueOnce(new Promise((resolve) => (finish = () => resolve(stopped))));
    const current = watch();
    await tick(0);
    const previous = retryMove('host');
    await act(async () => {
      expect(await retryMove('host')).toBe(true);
      finish();
      expect(await previous).toBe(true);
    });
    expect(current.result.current).toEqual(moving);
    await tick(15_000);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it('clears a prior session, including its retry and timer, and resumes mounted readers', async () => {
    let finish!: () => void;
    retry.mockReturnValueOnce(new Promise((resolve) => (finish = () => resolve(moving))));
    const current = watch();
    await tick(0);
    const previous = retryMove('host');
    read.mockResolvedValue(stopped);
    act(() => forgetReads());
    expect(machineMoveStore.has('host')).toBe(false);
    await tick(0);
    finish();
    expect(await previous).toBe(false);
    expect(current.result.current).toEqual(stopped);
    await tick(15_000);
    expect(read).toHaveBeenCalledTimes(2);
  });
});
