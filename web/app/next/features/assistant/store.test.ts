// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';

const api = vi.hoisted(() => ({
  loadTalk: vi.fn(),
  appendLines: vi.fn(),
  watchTalk: vi.fn(),
}));
vi.mock('@/next/features/assistant/api', () => api);

import {
  appendToTalk,
  loadAssistantTalk,
  loadOlderLines,
  resetAssistantStore,
  sendAssistantText,
  setAssistantTextHandler,
  setAssistantMachine,
  setLiveLine,
  useAssistantTalk,
  useLiveLine,
  watchAssistantTalk,
} from '@/next/features/assistant/store';
import { act, cleanup, renderHook } from '@testing-library/react';

const M = 'm1' as MachineId;
const line = (id: string, at: number, text = id) => ({ id, at, role: 'user' as const, text });
const talk = (rev: number, ...lines: ReturnType<typeof line>[]) => ({ rev, focus: null, chats: [], lines });

beforeEach(() => {
  resetAssistantStore();
  vi.clearAllMocks();
  api.watchTalk.mockReturnValue(() => undefined);
});
afterEach(cleanup);

describe('the assistant talk store', () => {
  it('reads the talk again on a new rev from the stream, and not on the same one', async () => {
    api.loadTalk.mockResolvedValue(talk(1, line('a', 1)));
    const { result } = renderHook(() => useAssistantTalk(M));
    await act(async () => undefined);
    expect(result.current.lines.map((l) => l.id)).toEqual(['a']);
    const onChange = api.watchTalk.mock.calls[0]?.[1] as (rev: number) => void;
    api.loadTalk.mockResolvedValue(talk(2, line('a', 1), line('b', 2)));
    await act(async () => onChange(1));
    expect(api.loadTalk).toHaveBeenCalledTimes(1);
    await act(async () => onChange(2));
    expect(result.current.lines.map((l) => l.id)).toEqual(['a', 'b']);
    expect(result.current.rev).toBe(2);
  });

  it('puts a line in at once and replaces it with the runtime one', async () => {
    api.loadTalk.mockResolvedValue(talk(1));
    await loadAssistantTalk(M);
    let finish: (v: unknown) => void = () => undefined;
    api.appendLines.mockReturnValue(new Promise((r) => (finish = r)));
    const { result } = renderHook(() => useAssistantTalk(M));
    let done: Promise<unknown> = Promise.resolve();
    act(() => {
      done = appendToTalk(M, [{ role: 'user', text: 'привет' }]);
    });
    expect(result.current.lines.map((l) => l.text)).toEqual(['привет']);
    await act(async () => {
      finish({ rev: 2, lines: [line('srv', 5, 'привет')] });
      await done;
    });
    expect(result.current.lines.map((l) => l.id)).toEqual(['srv']);
  });

  it('takes the optimistic line back when the send fails', async () => {
    api.loadTalk.mockResolvedValue(talk(1));
    await loadAssistantTalk(M);
    api.appendLines.mockRejectedValue(new Error('down'));
    expect(await appendToTalk(M, [{ role: 'user', text: 'x' }])).toBe(false);
    const { result } = renderHook(() => useAssistantTalk(M));
    expect(result.current.lines).toEqual([]);
  });

  it('tells that a read failed, and forgets it on the next good one', async () => {
    api.loadTalk.mockRejectedValueOnce(new Error('down'));
    const { result } = renderHook(() => useAssistantTalk(M));
    await act(async () => undefined);
    expect(result.current).toMatchObject({ loaded: false, failed: true });
    api.loadTalk.mockResolvedValue(talk(1, line('a', 1)));
    await act(async () => loadAssistantTalk(M));
    expect(result.current).toMatchObject({ loaded: true, failed: false });
  });

  it('reads older lines before the oldest and stops when none come', async () => {
    api.loadTalk.mockResolvedValueOnce(talk(1, line('c', 3)));
    await loadAssistantTalk(M);
    api.loadTalk.mockResolvedValueOnce(talk(1, line('a', 1), line('b', 2)));
    await loadOlderLines(M);
    expect(api.loadTalk).toHaveBeenLastCalledWith(M, 'c');
    api.loadTalk.mockResolvedValueOnce(talk(1));
    await loadOlderLines(M);
    const { result } = renderHook(() => useAssistantTalk(M));
    expect(result.current.lines.map((l) => l.id)).toEqual(['a', 'b', 'c']);
    expect(result.current.complete).toBe(true);
  });

  it('stops watching on the stop', () => {
    const stop = vi.fn();
    api.watchTalk.mockReturnValue(stop);
    api.loadTalk.mockResolvedValue(talk(1));
    watchAssistantTalk(M)();
    expect(stop).toHaveBeenCalled();
  });

  it('sends typed text to the registered handler, the default adds a user line', async () => {
    api.loadTalk.mockResolvedValue(talk(1));
    api.appendLines.mockResolvedValue({ rev: 2, lines: [] });
    setAssistantMachine(M);
    await sendAssistantText('привет');
    expect(api.appendLines).toHaveBeenCalledWith(M, [{ role: 'user', text: 'привет' }]);
    const handler = vi.fn();
    const off = setAssistantTextHandler(handler);
    await sendAssistantText('дело');
    expect(handler).toHaveBeenCalledWith('дело');
    off();
    await sendAssistantText('снова');
    expect(api.appendLines).toHaveBeenCalledTimes(2);
  });

  it('keeps one live line and drops it on null', () => {
    const { result } = renderHook(() => useLiveLine());
    act(() => setLiveLine('user', 'при'));
    expect(result.current).toEqual({ role: 'user', text: 'при' });
    act(() => setLiveLine('user', null));
    expect(result.current).toBeNull();
  });
});
