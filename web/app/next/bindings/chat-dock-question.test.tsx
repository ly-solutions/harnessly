// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));
vi.mock('@/next/ui/toast', async (original) => ({
  ...(await original<typeof import('@/next/ui/toast')>()),
  toast: vi.fn(),
}));

import ChatDock from '@/next/bindings/chat-dock';
import { deviceId } from '@/next/core/device';
import { hub } from '@/next/core/realtime/hub';
import type { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { t } from '@/next/i18n';
import type { ConvId, MachineId, Question } from '@/next/protocol/v2';
import { applyGateState, gatesStore } from '@/next/stores/conversation';
import { draftText } from '@/next/stores/drafts';
import { toast } from '@/next/ui/toast';

const CONV = 'tab-k3Jx9QmZ' as ConvId;
const CH = `conv:${CONV}` as const;
const asked: Question = {
  id: 'q:toolu_01Name',
  conversationId: CONV,
  turnId: 'c:dc4de923-f69f-4b40-b34b-b98cc7e00140#0',
  askedAt: 1792894833946,
  items: [{ header: 'Name', question: 'What to call it?', multi: false, options: [] }],
  state: { k: 'open' },
};

let rt: FakeRuntime;
let machine: MachineId;

beforeEach(async () => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  useFakeTime();
  vi.mocked(toast).mockClear();
  ({ rt, m: machine } = await bootFake());
  hub.openConversation(machine, CONV);
  await settle();
  // The fake's chat asks a question of its own.
  act(() => {
    for (const q of gatesStore.get(CONV)?.questions ?? [])
      rt.emit(CH, { type: 'gate_updated', id: q.id, state: { k: 'closed', reason: 'turn-ended' } });
    rt.emit(CH, { type: 'question_asked', question: asked });
  });
  await settle();
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.useRealTimers();
});

const field = () => screen.getByRole('textbox', { name: t('next.composer.label') }) as HTMLTextAreaElement;

describe('the question card over the field', () => {
  it('says that another device answered, and leaves', () => {
    render(<ChatDock conv={CONV} machine={machine} />);
    expect(screen.getByRole('dialog', { name: t('next.ask.label') })).toBeTruthy();
    act(() => applyGateState(CONV, asked.id, { k: 'answered', at: 1792894834946, byDevice: 'dev-other' }));
    expect(vi.mocked(toast).mock.calls).toEqual([[t('next.ask.answeredElsewhere')]]);
  });

  it('keeps the words in the field until the agent has them', async () => {
    const ids: string[] = [];
    rt.handlers.set('answer', (cmd, r) => {
      ids.push(cmd.body.opId);
      return {
        r: 'accepted',
        ch: CH,
        seq: r.emit(CH, {
          type: 'gate_updated',
          id: asked.id,
          state: { k: 'answering', opId: ids[0], wait: { slowAt: 1792894837946, deadlineAt: 1792894844946 } },
        }),
      };
    });
    render(<ChatDock conv={CONV} machine={machine} />);
    fireEvent.change(field(), { target: { value: 'Harbour' } });
    fireEvent.click(screen.getByText(t('next.ask.send')));
    await settle();
    expect(ids).toHaveLength(1);
    act(() => applyGateState(CONV, asked.id, { k: 'open' }));
    expect(draftText(CONV)).toBe('Harbour');
    expect(screen.getByText(t('next.ask.failed'))).toBeTruthy();
    act(() => applyGateState(CONV, asked.id, { k: 'answered', at: 1792894834946, byDevice: deviceId() }));
    expect(draftText(CONV)).toBe('');
    expect(toast).not.toHaveBeenCalled();
  });
});
