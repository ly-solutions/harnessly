// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));

import ChatDock from '@/next/bindings/chat-dock';
import {
  ASK_AFTER_MS,
  ASK_AFTER_WORKING_MS,
  forgetHints,
  hintTurnOf,
  MUTE_MS,
} from '@/next/bindings/next-prompt';
import { hub } from '@/next/core/realtime/hub';
import type { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { t } from '@/next/i18n';
import type { CmdResult, Conversation, ConvId, MachineId, TurnId } from '@/next/protocol/v2';
import { machinesStore } from '@/next/stores/machines';
import { draftText, setDraftText } from '@/next/stores/drafts';

const CONV = 'tab-s4Qrea' as ConvId;
const TURN = 'c:561a51c8-47ce-4ce5-9197-c79fa5b0fb80#0' as TurnId;
const TEXT = 'покажи, что изменилось';

let rt: FakeRuntime;
let machine: MachineId;
let rev = 1000;

const chat = (over: Partial<Conversation> = {}): Conversation => {
  const base = rt.conversations.find((c) => c.id === CONV) as Conversation;
  rev += 1;
  return {
    ...base,
    state: { k: 'ready', since: Date.now() } as Conversation['state'],
    lastTurn: {
      id: TURN,
      status: 'done',
      startedAt: Date.now() - 5000,
      endedAt: Date.now() - 1000,
      durationMs: 4000,
      toolCount: 0,
      snippet: 'Готово',
    },
    queue: { count: 0, paused: null },
    gate: null,
    rev,
    ...over,
  };
};
const put = (c: Conversation) => act(() => void rt.emit('convs', { type: 'conversation_upsert', conv: c }));
const asks = () => rt.commands.filter((c) => c.op === 'conversation.suggest');
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const field = () => screen.getByRole('textbox', { name: t('next.composer.label') }) as HTMLTextAreaElement;
const shown = () => document.querySelector('.hx-composer__nexttext')?.textContent ?? null;

beforeEach(async () => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  useFakeTime();
  forgetHints();
  ({ rt, m: machine } = await bootFake());
  await settle();
  setDraftText(CONV, '');
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.useRealTimers();
});

describe('the hint of a chat', () => {
  it('is asked for once a finished turn, and shown when it comes', async () => {
    put(chat());
    render(<ChatDock conv={CONV} machine={machine} />);
    expect(asks()).toHaveLength(0);
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toMatchObject([{ body: { id: CONV, turnId: TURN } }]);
    put(chat({ title: 'renamed' }));
    await pass(60_000);
    expect(asks()).toHaveLength(1);

    put(chat({ nextPrompt: { text: TEXT, turnId: TURN, by: 'model' } }));
    expect(shown()).toBe(TEXT);
    fireEvent.keyDown(field(), { key: 'Tab' });
    expect(draftText(CONV)).toBe(TEXT);
    expect(rt.commands.some((c) => c.op === 'send')).toBe(false);
    act(() => setDraftText(CONV, ''));
    expect(shown()).toBeNull();
  });

  it.each<[string, CmdResult, number]>([
    ['makes no hints', { r: 'refused', code: 'unsupported' }, 1],
    ['was at work just then', { r: 'refused', code: 'conflict' }, 2],
  ])('is asked for after the next turn or not of a machine that %s', async (_, answer, times) => {
    rt.handlers.set('conversation.suggest', () => answer);
    const next = (id: string) =>
      put(
        chat({
          lastTurn: { ...(chat().lastTurn as NonNullable<Conversation['lastTurn']>), id: id as TurnId },
        }),
      );
    put(chat());
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(ASK_AFTER_MS + 100);
    next('c:561a51c8-47ce-4ce5-9197-c79fa5b0fb82#0');
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(times);
    await pass(MUTE_MS);
    next('c:561a51c8-47ce-4ce5-9197-c79fa5b0fb83#0');
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(times + 1);
  });

  it('is not asked for on a machine that is not the person’s own', async () => {
    put(chat());
    const view = machinesStore.get(machine)!;
    act(() => machinesStore.set(machine, { ...view, machine: { ...view.machine, mine: false } }));
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(ASK_AFTER_MS * 2);
    expect(asks()).toHaveLength(0);
  });

  it('is not asked for over a draft, and is once the field is empty', async () => {
    setDraftText(CONV, 'пишу сам');
    put(chat());
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(ASK_AFTER_MS * 2);
    expect(asks()).toHaveLength(0);
    act(() => setDraftText(CONV, ''));
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(1);
  });

  it('is not shown for another turn than the last one', () => {
    put(
      chat({
        nextPrompt: {
          text: TEXT,
          turnId: 'c:561a51c8-47ce-4ce5-9197-c79fa5b0fb81#0' as TurnId,
          by: 'harness',
        },
      }),
    );
    render(<ChatDock conv={CONV} machine={machine} />);
    expect(shown()).toBeNull();
  });

  it('asks and shows a hint while the agent is working, and refreshes once the turn finishes', async () => {
    const running = chat({
      state: { k: 'working', since: Date.now(), turnId: TURN, compacting: false },
      lastTurn: {
        id: TURN,
        status: 'live',
        startedAt: Date.now() - 1000,
        endedAt: null,
        durationMs: null,
        toolCount: 0,
        snippet: '',
      },
    });
    put(running);
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(0);
    await pass(ASK_AFTER_WORKING_MS);
    expect(asks()).toHaveLength(1);
    put({
      ...running,
      rev: ++rev,
      nextPrompt: { text: 'добавь тесты после правок', turnId: TURN, by: 'model' },
    });
    expect(shown()).toBe('добавь тесты после правок');

    put(chat({ nextPrompt: { text: 'добавь тесты после правок', turnId: TURN, by: 'model' } }));
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(2);
    put(chat({ nextPrompt: { text: TEXT, turnId: TURN, by: 'model' } }));
    expect(shown()).toBe(TEXT);
  });

  it.each<[string, () => Partial<Conversation>]>([
    ['asks', () => ({ gate: { kind: 'permission', id: 'p1' } })],
    ['has a queue', () => ({ queue: { count: 1, paused: null } })],
    ['waits for its background work', () => ({ bgAgents: 1 })],
    ['was delegated', () => ({ parentId: 'tab-s2Qwai' as ConvId })],
  ])('has no place in a chat that %s', (_, over) => {
    expect(hintTurnOf(chat())).toBe(`${CONV}:${TURN}`);
    expect(hintTurnOf(chat(over()))).toBeNull();
  });
});
