// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { suggestPrompt } from '@/next/commands';
import { setScheduler } from '@/next/core/store';
import { entryStore, feedStore, key, turnStore } from '@/next/stores/conversation';
import type { Conversation, ConvId, Provider, Turn, TurnSummary } from '@/next/protocol/v2';
import { forgetReads } from '@/next/stores/kept-reads';
import { ASK_AFTER_MS, hintView, useNextPrompt, useTalkPrompt } from './next-prompt';
import { localPrompt, promptReply } from './prompt-reply';
import { observePrompt, reportPromptSubmitted } from './prompt-telemetry';
import { useTargetPrompt } from './target-prompt';

vi.mock('@/next/commands', () => ({
  suggestPrompt: vi.fn(() => ({ done: Promise.resolve({ k: 'done' }) })),
}));
vi.mock('@/next/stores/settings-bundle', () => ({ usePromptMode: () => 'everywhere' }));
vi.mock('@/next/i18n', () => ({ t: (name: string) => name }));
vi.mock('@/platform/config', () => ({ platformApi: () => '' }));

const conv = 'tab-fixture' as ConvId;
const turn = 'same';
const failure = 'Tests failed';
const verdict = 'Tests failed at first. All tests passed after the patch.';
const summary = (snippet: string, delta = 0): TurnSummary => ({
  id: turn,
  startedAt: Date.now() - 4000 + delta,
  endedAt: Date.now() - 1000 + delta,
  durationMs: 3000,
  status: 'done',
  snippet,
  toolCount: 0,
});
const record = (machineId: string, snippet: string, provider: Provider = 'codex') =>
  ({
    id: conv,
    machineId,
    provider,
    model: { id: 'custom', profile: 'vendor', effort: null },
    lastTurn: summary(snippet),
    lastPromptAt: Date.now() - 5000,
    state: { k: 'ready' },
    queue: { count: 0, paused: null },
    gate: null,
  }) as Conversation;

const fullTurn = (s: TurnSummary, answerEntryId: string): Turn => ({
  id: s.id,
  author: { provider: 'codex', role: null },
  status: s.status,
  startedAt: s.startedAt,
  endedAt: s.endedAt,
  durationMs: s.durationMs,
  toolCount: s.toolCount,
  stepCount: 0,
  failure: null,
  answerEntryId,
  files: [],
});

const publish = (machineId: string, text: string) => {
  const full = fullTurn(summary(''), 'answer');
  feedStore.set(conv, {
    convId: conv,
    machineId,
    loaded: true,
    source: 'live',
    beforeTurnId: null,
    older: false,
    rows: [{ k: 'turn', id: turn, at: full.startedAt }],
    subscribedAt: Date.now(),
    error: null,
  });
  turnStore.set(key(conv, turn), { turn: full, entryIds: ['answer'] });
  entryStore.set(key(conv, 'answer'), {
    id: 'answer',
    turnId: turn,
    t: 'say',
    md: text,
    at: Date.now() - 1500,
    rev: 1,
  });
};

beforeEach(() => {
  vi.useFakeTimers();
  setScheduler('sync');
  vi.clearAllMocks();
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Response.json({ items: [] })),
  );
});
afterEach(() => {
  cleanup();
  forgetReads();
  entryStore.delete(key(conv, 'answer'));
  turnStore.delete(key(conv, turn));
  feedStore.delete(conv);
  setScheduler('frame');
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('complete evidence before offering a follow-up', () => {
  it.each([40, 80, 160])('ignores a preview shortened to %i code points', (width) => {
    const prefix = '😀 ' + failure;
    const suffix = width === 160 ? '' : '…';
    const snippet = prefix + 'x'.repeat(width - [...prefix].length - suffix.length) + suffix;
    expect(promptReply(summary(snippet))).toBe('');
    expect(promptReply(summary(failure))).toBe(failure);
  });

  it.each(['claude', 'codex', 'antigravity'] as const)(
    'uses the committed %s answer, not the earlier failure',
    (provider) => {
      const chat = record('m1', failure, provider);
      const { result, rerender } = renderHook((c: Conversation) => useNextPrompt(c, true, true), {
        initialProps: chat,
      });
      expect(result.current?.text).toContain('failing check');
      let stop: (() => void) | undefined;
      act(() => {
        stop = result.current?.onShow?.();
      });
      act(() => publish('m1', verdict));
      expect(result.current).toBeNull();
      rerender({ ...chat, nextPrompt: { turnId: turn, text: 'Review test coverage', by: 'model' } });
      expect(result.current?.text).toBe('Review test coverage');
      stop?.();
    },
  );

  it('ignores live text, missing final ids and entries of another turn', () => {
    const s = summary(failure);
    const full = fullTurn(s, 'live:7');
    expect(promptReply(s, full)).toBe('');
    expect(promptReply(s, { ...full, answerEntryId: null })).toBe('');
    expect(
      promptReply(
        s,
        { ...full, answerEntryId: 'msg' },
        {
          t: 'say',
          id: 'msg',
          turnId: 'other',
          md: failure,
          at: Date.now(),
          rev: 2,
        },
      ),
    ).toBe('');
  });

  it('distinguishes unresolved work from a quote, a fenced example, incomplete text or a subsequent fix', () => {
    for (const text of [
      '> Tests failed',
      'Tests failed…',
      'Tests failed...',
      'Tests failed [truncated]',
      '~~~\nTests failed\n~~~',
      'Я получил `Tests failed` в примере.',
      'Тесты упали. Теперь все тесты прошли.',
      'Tests failed. Tests now pass.',
      'Tests failed. Which option?',
      'Tests failed\ud800',
    ]) {
      expect(localPrompt(text)).toBeNull();
    }
    expect(localPrompt('All tests passed. Build failed.')).toContain('failing check');
  });

  it('separates machines and the same turn id reused after a rewind', () => {
    const first = record('m1', failure);
    const second = record('m2', failure);
    expect(hintView(first)).not.toEqual(hintView(second));
    const { result, rerender } = renderHook((c: Conversation) => useNextPrompt(c, true, true), {
      initialProps: first,
    });
    act(() => {
      result.current?.onDone();
    });
    expect(result.current).toBeNull();
    rerender(second);
    expect(result.current?.text).toContain('failing check');
    rerender(first);
    expect(result.current).toBeNull();
    rerender({ ...first, lastTurn: summary(failure, 500) });
    expect(result.current?.text).toContain('failing check');
  });

  it('never borrows a completed answer from the previous machine', () => {
    publish('old', failure);
    const { result } = renderHook(() => useNextPrompt(record('new', 'Complete'), true, true));
    expect(result.current).toBeNull();
  });

  it('cancels the old timer and sends one request to the active machine', async () => {
    const { rerender } = renderHook((id: string) => useNextPrompt(record(id, 'No local match'), true, true), {
      initialProps: 'old',
    });
    rerender('new');
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ASK_AFTER_MS * 2);
    });
    expect(suggestPrompt).toHaveBeenCalledTimes(1);
    expect(suggestPrompt).toHaveBeenCalledWith('new', conv, turn);
  });

  it('ignores an older sidebar while the feed has a new turn', () => {
    publish('m1', failure);
    const feed = feedStore.get(conv)!;
    feedStore.set(conv, { ...feed, rows: [...feed.rows, { k: 'turn', id: 'newer', at: Date.now() }] });
    expect(renderHook(() => useNextPrompt(record('m1', failure), true, true)).result.current).toBeNull();
  });

  it('does not send an agent request for a partial plain ChatGPT reply', async () => {
    const { result } = renderHook(() =>
      useTalkPrompt(
        {
          machine: 'm1',
          conv,
          turnId: turn,
          endedAt: Date.now(),
          reply: 'Tests failed…',
          provider: 'chatgpt',
        },
        true,
      ),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ASK_AFTER_MS * 2);
    });
    expect(result.current).toBeNull();
    expect(suggestPrompt).not.toHaveBeenCalled();
  });

  it('does not reuse another machine’s event id or send the local scope or draft', () => {
    const fetcher = vi.fn(async (_url: string, _init: RequestInit) => Response.json({}));
    vi.stubGlobal('fetch', fetcher);
    for (const machineId of ['first', 'second']) {
      const scope = '/private/path/' + machineId;
      const meta = {
        id: 'tgt:42:1',
        surface: 'new_chat' as const,
        source: 'metis_case' as const,
        machineId,
        generatedAt: Date.now(),
      };
      const off = observePrompt(scope, meta, 'personal hint');
      off();
      reportPromptSubmitted(scope, 'personal draft', conv);
    }
    const bodies = fetcher.mock.calls.map(([, req]) => JSON.parse(String(req.body)));
    expect(bodies).toHaveLength(4);
    expect(bodies[0].id).toBe(bodies[1].id);
    expect(bodies[2].id).toBe(bodies[3].id);
    expect(bodies[0].id).not.toBe(bodies[2].id);
    expect(bodies[0].id.length).toBeLessThanOrEqual(128);
    expect(JSON.stringify(bodies)).not.toMatch(/personal|private/);
  });

  it('uses a fresh composer key for the same Metis task seen from two machines', async () => {
    const item = {
      id: 'tgt:42:1',
      source: 'metis_case',
      sourceRef: 'case:42',
      surface: 'new_chat',
      text: 'Check the task',
      safetyClass: 'read_only',
      confidence: 0.83,
      updatedAt: 123456,
    };
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => Response.json({ items: [item] })),
    );
    const { result, rerender } = renderHook(
      (machineId: string) =>
        useTargetPrompt({
          machineId,
          enabled: true,
          projectId: null,
          cwd: '/private/location',
        }),
      { initialProps: 'first' },
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    const old = result.current?.key;
    expect(old).toBeTruthy();
    rerender('second');
    expect(result.current).toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(result.current?.key).toBeTruthy();
    expect(result.current?.key).not.toBe(old);
    expect(result.current?.key).not.toContain('private');
  });
});
