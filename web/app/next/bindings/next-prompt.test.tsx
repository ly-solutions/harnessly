// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));

import ChatDock from '@/next/bindings/chat-dock';
import { ASK_AFTER_MS, forgetHints, FRESH_MS, hintTurnOf, MUTE_MS } from '@/next/bindings/next-prompt';
import { machineNow } from '@/next/core/clock';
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

  it('is asked for again once the page is back, when the ask was lost with the connection', async () => {
    put(chat());
    rt.gatewayErrors = 1000;
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(5 * 60_000);
    expect(asks()).toHaveLength(0);
    rt.gatewayErrors = 0;
    act(() => void document.dispatchEvent(new Event('visibilitychange')));
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(1);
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

  it.each<[string, () => Partial<Conversation>]>([
    ['works', () => ({ state: { k: 'working', since: 1 } as Conversation['state'] })],
    ['asks', () => ({ gate: { kind: 'permission', id: 'p1' } })],
    ['has a queue', () => ({ queue: { count: 1, paused: null } })],
    ['was delegated', () => ({ parentId: 'tab-s2Qwai' as ConvId })],
  ])('has no place in a chat that %s', (_, over) => {
    expect(hintTurnOf(chat())).toBe(`${CONV}:${TURN}`);
    expect(hintTurnOf(chat(over()))).toBeNull();
  });

  it('has a place while the agent’s background work goes on: it has answered', async () => {
    put(chat({ bgAgents: 3 }));
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(1);
    put(chat({ bgAgents: 3, nextPrompt: { text: TEXT, turnId: TURN, by: 'model' } }));
    expect(shown()).toBe(TEXT);
  });

  it('is asked for again once the background work ends, of a runtime that refuses while it goes on', async () => {
    let working = 2;
    rt.handlers.set('conversation.suggest', () =>
      working > 0 ? { r: 'refused', code: 'conflict' } : { r: 'accepted', ch: 'convs', seq: 1 },
    );
    put(chat({ bgAgents: 2 }));
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(60_000);
    expect(asks()).toHaveLength(1);
    put(chat({ bgAgents: 1 }));
    await pass(60_000);
    expect(asks()).toHaveLength(1);
    working = 0;
    put(chat({ bgAgents: 0 }));
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(2);
    put(chat({ bgAgents: 1 }));
    put(chat({ bgAgents: 0 }));
    await pass(60_000);
    expect(asks()).toHaveLength(2);
  });

  it.each<[string, number, number]>([
    ['is asked for by a person who comes back the next morning', 11 * 60 * 60_000, 1],
    ['is not asked for a turn that ended long ago', FRESH_MS + 60_000, 0],
  ])('%s', async (_, ago, times) => {
    const c = chat();
    put({
      ...c,
      lastTurn: { ...(c.lastTurn as object), endedAt: machineNow(machine) - ago } as Conversation['lastTurn'],
    });
    render(<ChatDock conv={CONV} machine={machine} />);
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(times);
  });
});
