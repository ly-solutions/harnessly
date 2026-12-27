// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));

import ChatDock from '@/next/bindings/chat-dock';
import {
  ASK_AFTER_MS,
  forgetHints,
  hintTurnOf,
  MUTE_MS,
  localPrompt,
  useNextPrompt,
  useTalkPrompt,
} from '@/next/bindings/next-prompt';
import { hub } from '@/next/core/realtime/hub';
import type { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { t } from '@/next/i18n';
import { machineNow } from '@/next/core/clock';
import { patchBundle } from '@/next/stores/settings-bundle';
import { forgetReads } from '@/next/stores/kept-reads';
import { useTargetPrompt } from '@/next/bindings/target-prompt';
import {
  fetchTargetSuggestions,
  markSuggestionTaken,
  observePrompt,
  reportPromptSubmitted,
} from '@/next/bindings/prompt-telemetry';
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
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Response.json({ items: [] })),
  );
  forgetHints();
  ({ rt, m: machine } = await bootFake());
  await settle();
  setDraftText(CONV, '');
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe('the hint of a chat', () => {
  it('is asked for once a finished turn, and shown when it comes', async () => {
    const initial = chat();
    put(initial);
    render(<ChatDock conv={CONV} machine={machine} />);
    expect(asks()).toHaveLength(0);
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toMatchObject([{ body: { id: CONV, turnId: TURN } }]);
    put(chat({ title: 'renamed', lastTurn: initial.lastTurn }));
    await pass(60_000);
    expect(asks()).toHaveLength(1);

    put(chat({ lastTurn: initial.lastTurn, nextPrompt: { text: TEXT, turnId: TURN, by: 'model' } }));
    expect(shown()).toBe(TEXT);
    expect(document.querySelector('.hx-composer__nextsource')).toBeNull();
    expect(document.querySelector('.hx-composer__next kbd')?.textContent).toBe('Tab');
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
    // Only the second turn lived long enough for a bounded conflict retry.
    const retries = answer.r === 'refused' && answer.code === 'conflict' ? 1 : 0;
    expect(asks()).toHaveLength(times + retries);
    next('c:561a51c8-47ce-4ce5-9197-c79fa5b0fb83#0');
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(times + retries + 1);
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

  it('does not ask or show a hint while the agent is working, and asks once the turn finishes', async () => {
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
    await pass(ASK_AFTER_MS * 4);
    expect(asks()).toHaveLength(0);
    expect(shown()).toBeNull();

    put(chat());
    await pass(ASK_AFTER_MS + 100);
    expect(asks()).toHaveLength(1);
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

describe('prompt sources and ownership', () => {
  const localAnswer = 'Tests failed. See the report';
  const mode = (nextPrompt: 'off' | 'native' | 'everywhere') =>
    patchBundle(machine, { runtimeSettings: { idleStop: '2h', nextPrompt } });

  it.each(['claude', 'codex', 'antigravity'] as const)(
    'uses the same local source for %s without asking a model',
    async (provider) => {
      mode('everywhere');
      const record = chat({ provider, model: { id: 'custom', profile: 'private', effort: null } });
      record.lastTurn!.snippet = localAnswer;
      const { result, rerender } = renderHook(({ free, mine }) => useNextPrompt(record, free, mine), {
        initialProps: { free: true, mine: true },
      });
      expect(result.current?.text).toBe('Identify the failing check and explain the cause');
      expect(result.current?.source).toBe(t('next.composer.hintSource.local'));
      rerender({ free: false, mine: true });
      expect(result.current).toBeNull();
      rerender({ free: true, mine: false });
      expect(result.current).toBeNull();
      rerender({ free: true, mine: true });
      await pass(ASK_AFTER_MS * 3);
      expect(asks()).toHaveLength(0);
      act(() => result.current?.onDone());
      expect(result.current).toBeNull();
    },
  );

  it('waits for the final verdict when the snippet reaches the wire limit', () => {
    mode('everywhere');
    const record = chat({ provider: 'codex' });
    record.lastTurn!.snippet = 'Tests failed. '.padEnd(160, 'x');
    const { result, rerender } = renderHook(() => useNextPrompt(record, true, true));
    expect(result.current).toBeNull();
    record.nextPrompt = { turnId: TURN, text: TEXT, by: 'model' };
    rerender();
    expect(result.current?.text).toBe(TEXT);
  });

  it('respects native and off, shows no stale hint on an administered machine, and reacts to a settings change', () => {
    mode('native');
    const record = chat({ nextPrompt: { turnId: TURN, text: TEXT, by: 'model' } });
    record.lastTurn!.snippet = localAnswer;
    const { result, rerender } = renderHook((mine) => useNextPrompt(record, true, mine), {
      initialProps: true,
    });
    expect(result.current).toBeNull();
    act(() => mode('everywhere'));
    expect(result.current?.text).toBe(TEXT);
    rerender(false);
    expect(result.current).toBeNull();
    rerender(true);
    act(() => mode('off'));
    expect(result.current).toBeNull();
  });

  it('retries one transient refusal while still empty and stops at the second', async () => {
    rt.handlers.set('conversation.suggest', () => ({ r: 'refused', code: 'conflict' }));
    const record = chat();
    renderHook(() => useNextPrompt(record, true, true));
    await pass(ASK_AFTER_MS * 4);
    expect(asks()).toHaveLength(2);
  });

  it('supports a plain talk without the agent command or copying input into a hint', async () => {
    mode('everywhere');
    const turn = {
      machine,
      conv: 'tab-talk' as ConvId,
      turnId: 'message-1',
      endedAt: machineNow(machine),
      reply: 'A private value. I can show an example.',
      provider: 'chatgpt',
    };
    const { result, rerender } = renderHook((free) => useTalkPrompt(turn, free), { initialProps: true });
    expect(result.current?.text).toBe('Show a worked example and explain each step');
    rerender(false);
    expect(result.current).toBeNull();
    rerender(true);
    act(() => mode('native'));
    expect(result.current).toBeNull();
    await pass(ASK_AFTER_MS * 3);
    expect(asks()).toHaveLength(0);
  });

  it('does not propose a resolved error, a choice only the person can make, or a stale turn', () => {
    expect(localPrompt('Tests failed initially. Now all tests passed.')).toBeNull();
    expect(localPrompt('Tests failed. Which branch should I use?')).toBeNull();
    expect(localPrompt('Tests not run.')).toBeTruthy();
    expect(localPrompt('Тесты не запускал.')).toBeTruthy();
    const record = chat({ nextPrompt: { text: TEXT, by: 'harness', turnId: TURN } });
    record.lastTurn!.endedAt = machineNow(machine) - 8 * 86400000;
    record.lastPromptAt = record.lastTurn!.endedAt - 1000;
    expect(renderHook(() => useNextPrompt(record, true, true)).result.current).toBeNull();
  });

  const candidate = {
    id: 'tgt:42:1',
    source: 'metis_case',
    sourceRef: 'case:42',
    surface: 'new_chat',
    text: 'Check the task',
    safetyClass: 'read_only',
    confidence: 0.83,
    updatedAt: 123456,
  };

  it('requires a valid scoped source, confidence, a single line and a matching chat on return', async () => {
    const reply = { ...candidate, surface: 'chat_return', conversationId: CONV };
    const items = [
      candidate,
      null,
      { ...reply, conversationId: 'tab-other' },
      { ...reply, text: 'bad\nline' },
      { ...reply, confidence: 0.1 },
      { ...reply, safetyClass: 'external_action' },
      { ...reply, text: 'open https://example.com' },
      { ...reply, source: 'other' },
      reply,
    ];
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => Response.json({ items })),
    );
    expect(await fetchTargetSuggestions({ conversationId: CONV })).toEqual([reply]);
  });

  it('falls back to the ready model hint after the previously shown Metis case disappears', async () => {
    mode('everywhere');
    const record = chat();
    record.lastTurn!.endedAt = machineNow(machine) - 2 * 3600000;
    record.lastPromptAt = record.lastTurn!.endedAt - 1000;
    let active = true;
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        Response.json({
          items: active ? [{ ...candidate, surface: 'chat_return', conversationId: CONV }] : [],
        }),
      ),
    );
    const first = renderHook(() => useNextPrompt(record, true, true));
    await act(async () => {
      await settle();
    });
    expect(first.result.current?.text).toBe(candidate.text);
    act(() => {
      first.result.current?.onShow?.();
    });
    first.unmount();
    active = false;
    const next = renderHook(() =>
      useNextPrompt(
        {
          ...record,
          nextPrompt: { text: TEXT, by: 'model', turnId: TURN },
        },
        true,
        true,
      ),
    );
    await act(async () => {
      await settle();
    });
    expect(next.result.current?.text).toBe(TEXT);
  });

  it('uses the linked Metis case on return without a second source or a global lookup', async () => {
    mode('everywhere');
    const record = chat();
    record.lastTurn!.endedAt = machineNow(machine) - 2 * 3600000;
    record.lastPromptAt = record.lastTurn!.endedAt - 1000;
    const fetcher = vi.fn(async (_url: string) =>
      Response.json({ items: [{ ...candidate, surface: 'chat_return', conversationId: CONV }] }),
    );
    vi.stubGlobal('fetch', fetcher);
    const { result } = renderHook(() => useNextPrompt(record, true, true));
    await act(async () => {
      await settle();
    });
    expect(result.current?.text).toBe(candidate.text);
    expect(fetcher.mock.calls[0][0]).toContain('conversationId=' + CONV);
    await pass(ASK_AFTER_MS * 3);
    expect(asks()).toHaveLength(0);
  });

  it('drops the previous project immediately, ignores its late answer and never sends cwd', async () => {
    mode('everywhere');
    let complete: ((value: Response) => void) | undefined;
    const fetcher = vi.fn(async (url: string) => {
      if (url.includes('projectId=b'))
        return new Promise<Response>((resolve) => {
          complete = resolve;
        });
      return Response.json({
        items: [{ ...candidate, text: url.includes('projectId=c') ? 'Check C' : 'Check A' }],
      });
    });
    vi.stubGlobal('fetch', fetcher);
    const { result, rerender } = renderHook(
      (projectId: string) =>
        useTargetPrompt({
          machineId: machine,
          projectId,
          cwd: '/private/location',
          enabled: true,
        }),
      { initialProps: 'a' },
    );
    await act(async () => {
      await settle();
    });
    expect(result.current?.text).toBe('Check A');
    rerender('b');
    expect(result.current).toBeNull();
    await act(async () => {
      await settle();
    });
    rerender('c');
    await act(async () => {
      await settle();
    });
    await act(async () => {
      complete?.(Response.json({ items: [candidate] }));
      await settle();
    });
    expect(result.current?.text).toBe('Check C');
    expect(fetcher.mock.calls.map(([url]) => url).join(' ')).not.toContain('cwd=');
    act(() => forgetReads());
    expect(result.current).toBeNull();
  });

  it('counts only visible dwell once, stops at Tab, and sends neither text to telemetry', () => {
    const fetcher = vi.fn(async (_url: string, _init: RequestInit) => Response.json({}));
    vi.stubGlobal('fetch', fetcher);
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
    const meta = {
      id: 'hint-1',
      surface: 'chat_reply' as const,
      source: 'local' as const,
      generatedAt: Date.now(),
    };
    const observe = () => observePrompt('scope', meta, 'private suggested words');
    const stop = observe();
    expect(fetcher).not.toHaveBeenCalled();
    visibility.mockReturnValue('visible');
    document.dispatchEvent(new Event('visibilitychange'));
    vi.advanceTimersByTime(75);
    stop();
    vi.advanceTimersByTime(100);
    const stopAgain = observe();
    vi.advanceTimersByTime(125);
    markSuggestionTaken('scope');
    stopAgain();
    vi.advanceTimersByTime(100);
    reportPromptSubmitted('scope', 'private edited words');
    reportPromptSubmitted('scope', 'another message');
    const bodies = fetcher.mock.calls.map(([, init]) => String(init.body));
    expect(bodies).toHaveLength(2);
    expect(bodies.join('')).not.toMatch(/private|suggestedText|actualText/);
    expect(JSON.parse(bodies[1])).toMatchObject({ outcome: 'accepted_edited', dwellMs: 200 });
  });
});
