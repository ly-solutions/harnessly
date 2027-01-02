// @vitest-environment jsdom
// GitHub #35. A chat whose machine the cluster names offline while the link only stalls: the cluster's copy does not
// empty what the machine drew, and when the copy does replace the feed the machine's next snapshot is a whole one.
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const page = vi.hoisted(() => ({ getPage: vi.fn(), adopt: vi.fn() }));
vi.mock('@/next/core/net/http', () => ({ getPage: page.getPage }));
// The messages parked in the cluster have their own tests; here only that the feed asks for them.
vi.mock('@/next/commands/messages', () => ({ adoptParkedMessages: page.adopt }));
vi.mock('@/next/core/net/machine', () => ({ gatewayPath: (p: string) => `/agents/api/x${p}` }));

import { useCentralFeed } from '@/next/bindings/use-central';
import { noteCursor, resetResumes, resumeOf } from '@/next/core/realtime/cursors';
import { setScheduler } from '@/next/core/store';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { centralStore, resetCentral } from '@/next/stores/central';
import { connectionStore } from '@/next/stores/connection';
import { ensureFeed, feedStore } from '@/next/stores/conversation';

const M = 'm-1' as MachineId;
const C = 'tab-35' as ConvId;
const CH = `conv:${C}` as const;
const copy = (turns: unknown[], machineId = M) =>
  page.getPage.mockResolvedValue({
    ok: true,
    value: { machineId, conversation: { id: C }, turns, entries: [], beforeTurnId: null },
  });

describe('the cluster copy of an open chat', () => {
  beforeEach(() => {
    setScheduler('sync');
    page.getPage.mockReset();
    page.adopt.mockReset();
    resetCentral();
    resetResumes();
    for (const c of [...feedStore.keys()]) feedStore.delete(c);
    centralStore.set({
      enabled: true,
      off: new Set([M]),
      moved: new Set(),
      names: new Map(),
      on: new Set([M]),
    });
    connectionStore.set(M, { k: 'stale', since: 1 } as never);
  });
  afterEach(() => {
    cleanup();
    setScheduler('frame');
  });

  it('avoids twelve redundant newest-page GETs on a live feed but still reads the offline fallback', async () => {
    const f = ensureFeed(C, M);
    feedStore.set(C, { ...f, loaded: true, source: 'live' });
    connectionStore.set(M, { k: 'live', since: 2 });
    copy([]);
    for (let i = 0; i < 12; i++) {
      const screen = renderHook(() => useCentralFeed(M, C));
      await act(async () => {
        await Promise.resolve();
      });
      screen.unmount();
    }
    expect(page.getPage).not.toHaveBeenCalled();
    connectionStore.set(M, { k: 'offline', cause: 'network', retryAt: 3 });
    renderHook(() => useCentralFeed(M, C));
    await waitFor(() => expect(page.adopt).toHaveBeenCalledTimes(1));
    expect(page.getPage).toHaveBeenCalledTimes(1);
  });

  it('does not apply an offline answer for a namesake after the feed moved to another machine', async () => {
    ensureFeed(C, M);
    let finish!: (value: unknown) => void;
    page.getPage.mockReturnValueOnce(new Promise((resolve) => (finish = resolve)));
    renderHook(() => useCentralFeed(M, C));
    const moved = { ...ensureFeed(C, M), machineId: 'other', loaded: true, source: 'live' } as const;
    feedStore.set(C, moved);
    await act(async () =>
      finish({
        ok: true,
        value: {
          machineId: M,
          conversation: { id: C },
          turns: [{ id: 'old', startedAt: 1 }],
          entries: [],
          beforeTurnId: null,
        },
      }),
    );
    expect(feedStore.get(C)).toBe(moved);
    expect(page.adopt).not.toHaveBeenCalled();
  });

  it('keeps the feed the machine drew when the copy has nothing of the chat', async () => {
    const f = ensureFeed(C, M);
    feedStore.set(C, { ...f, loaded: true, rows: [{ k: 'turn', id: 'turn-1' }] as never });
    noteCursor(M, CH, { epoch: 'e', seq: 9 } as never);
    copy([]);
    renderHook(() => useCentralFeed(M, C));
    await waitFor(() => expect(page.getPage).toHaveBeenCalled());
    await Promise.resolve();
    expect(feedStore.get(C)?.rows).toHaveLength(1);
    expect(resumeOf(M, CH).cursor).not.toBeNull();
  });

  it('ignores a copy that belongs to a different machine', async () => {
    ensureFeed(C, M);
    noteCursor(M, CH, { epoch: 'e', seq: 9 });
    copy([{ id: 'turn-1', conversationId: C, entryIds: [], startedAt: 1 }], 'm-2');
    renderHook(() => useCentralFeed(M, C));
    await waitFor(() => expect(page.getPage).toHaveBeenCalled());
    await Promise.resolve();
    expect(feedStore.get(C)?.loaded).toBe(false);
    expect(resumeOf(M, CH).cursor?.seq).toBe(9);
  });

  it('forgets the machine cursor once the copy replaces the feed', async () => {
    noteCursor(M, CH, { epoch: 'e', seq: 9 } as never);
    copy([{ id: 'turn-1', conversationId: C, entryIds: [], startedAt: 1 }]);
    renderHook(() => useCentralFeed(M, C));
    await waitFor(() => expect(resumeOf(M, CH).cursor).toBeNull());
    expect(feedStore.get(C)?.loaded).toBe(true);
  });
});
