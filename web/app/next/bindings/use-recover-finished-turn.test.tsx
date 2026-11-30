// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useRecoverFinishedTurn } from '@/next/bindings/use-recover-finished-turn';
import { hub } from '@/next/core/realtime/hub';
import { fixture } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { entryStore, key, turnStore } from '@/next/stores/conversation';
import type { ConvEvent, ConvId } from '@/next/protocol/v2';

const conv = 'tab-k3Jx9QmZ' as ConvId;
const finished = fixture<{ e: Extract<ConvEvent, { type: 'turn_finished' }> }>('ev.turn_finished').e;
beforeEach(useFakeTime);
afterEach(() => {
  cleanup();
  hub.stop();
  vi.useRealTimers();
});

it.each(['missing finish', 'missing answer', 'in order'])(
  'recovers a missing terminal event, unless it arrives in time (delivered=%s)',
  async (delivery) => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, conv);
    await settle();
    const state = rt.convs.get(conv)!;
    const turn = finished.turn;
    state.turns = state.turns.map((t) => (t.id === turn.id ? turn : t));
    const answer = state.entries.find((e) => e.t === 'say')!;
    const final = { ...answer, id: turn.answerEntryId!, turnId: turn.id };
    if (delivery !== 'in order') state.entries.push(final);
    state.now = null;
    const socket = rt.opened.at(-1)!;
    const before = socket.sent.length;
    expect(turnStore.get(key(conv, turn.id))?.turn?.status).toBe('live');
    renderHook(() => useRecoverFinishedTurn(m, conv, true, { ...turn, failure: undefined, snippet: '' }));
    if (delivery !== 'missing finish')
      await act(async () => {
        if (delivery === 'in order') rt.emit(`conv:${conv}`, { type: 'step', entry: final, counts: null });
        rt.emit(`conv:${conv}`, finished);
        await settle();
      });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
      await settle();
    });
    expect(turnStore.get(key(conv, turn.id))?.turn?.status).toBe('done');
    const requests = socket.sent.slice(before).filter((f) => f.f === 'sub');
    expect(requests).toHaveLength(delivery === 'in order' ? 0 : 1);
    if (delivery !== 'in order') {
      expect(requests[0]).not.toHaveProperty('afterEntryId');
      expect(requests[0]).not.toHaveProperty('afterSeq');
      expect(entryStore.get(key(conv, turn.answerEntryId!))?.t).toBe('say');
    }
  },
);
