// @vitest-environment jsdom
// Two mounted fields, one tab store. Exercise the real record merge, list
// reconciliation, hint selection, draft ownership and event serialization.
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { fromLive, fromSnapshot, FROM_CENTRAL, mergeConversation } from '@/next/stores/conversation-merge';
import { conversationsStore, useConversation } from '@/next/stores/conversations';
import { forgetReads } from '@/next/stores/kept-reads';
import { clearDraft, draftText, NEW_CHAT, setDraftText } from '@/next/stores/drafts';
import { clearMentions, mentionsStore, setMentions } from '@/next/stores/mentions';
import { firstDraft } from './first-draft';
import { ASK_AFTER_MS, useNextPrompt, useTalkPrompt } from './next-prompt';
import { useTargetPrompt } from './target-prompt';
import { useGptDraft } from '@/next/features/chatgpt/drafts';
import { renameGptChat, useGptChats } from '@/next/features/chatgpt/store';
import type { Conversation, ConvId } from '@/next/protocol/v2';

const fake = vi.hoisted(() => ({
  ask: vi.fn(() => ({ done: Promise.resolve({ k: 'done' }) })),
  watch: vi.fn(() => ({ stop: vi.fn(), nudge: vi.fn() })),
  rename: vi.fn(async () => ({ ok: true, id: 'plain', title: 'Manual GPT', updatedAt: 4 })),
  list: vi.fn(async () => [{ id: 'plain', title: 'Old GPT', createdAt: 1, updatedAt: 2, running: false }]),
}));
vi.mock('@/next/commands', () => ({ suggestPrompt: fake.ask }));
vi.mock('@/next/core/fleet-watch', () => ({ watchFleet: fake.watch }));
vi.mock('@/next/features/chatgpt/api', () => ({
  renameChat: fake.rename,
  loadChats: fake.list,
  chatEventsUrl: () => '/synthetic',
}));
vi.mock('@/next/stores/settings-bundle', () => ({ usePromptMode: () => 'everywhere' }));
vi.mock('@/next/i18n', () => ({ t: (name: string) => name }));
vi.mock('@/platform/config', () => ({ platformApi: () => '' }));

const id = 'tab-a' as ConvId;
const machine = 'one';
const fixture = () =>
  ({
    id,
    machineId: machine,
    provider: 'codex',
    model: { id: 'a', profile: 'private-profile', effort: null },
    title: 'Old',
    titleSource: 'first-message',
    rev: 1,
    lastActivityAt: 1,
    seenAt: 1,
    lastTurn: {
      id: 't',
      status: 'done',
      startedAt: Date.now() - 3000,
      endedAt: Date.now() - 1000,
      snippet: 'Tests failed',
      durationMs: 2000,
      toolCount: 0,
    },
    lastPromptAt: Date.now() - 4000,
    state: { k: 'ready' },
    queue: { count: 0, paused: null },
    gate: null,
  }) as Conversation;
const target = {
  id: 'target-1',
  text: 'Review the task',
  source: 'metis_case',
  sourceRef: 'case:1',
  surface: 'new_chat',
  confidence: 0.9,
  safetyClass: 'read_only',
  updatedAt: 10,
};
const requests = vi.fn(async (_url: string, _init: RequestInit) => Response.json({ items: [target] }));
const tick = (ms = 0) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  vi.stubGlobal('fetch', requests);
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible');
  setScheduler('sync');
});
afterEach(() => {
  cleanup();
  forgetReads();
  conversationsStore.delete(id);
  clearDraft(NEW_CHAT);
  clearMentions(NEW_CHAT);
  setScheduler('frame');
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

it('keeps both manual titles through stale history reads, with one ChatGPT subscription and separate fields', async () => {
  const c = fixture();
  mergeConversation(c, fromSnapshot('session'));
  const useTab = () => {
    const record = useConversation(id);
    const chats = useGptChats(machine);
    const draft = useGptDraft(machine, 'plain');
    const agent = useNextPrompt(record, true, true);
    const talk = useTalkPrompt(
      {
        machine,
        conv: 'gpt:plain' as ConvId,
        turnId: 't',
        endedAt: c.lastTurn!.endedAt!,
        provider: 'chatgpt',
        reply: 'Private words. I can show an example.',
      },
      !draft.text,
    );
    return { record, chats, draft, agent, talk };
  };
  const a = renderHook(useTab);
  const b = renderHook(useTab);
  await tick();
  expect(fake.watch).toHaveBeenCalledTimes(1);
  expect(b.result.current.talk?.text).toContain('worked example');
  act(() => {
    a.result.current.draft.setText('Unsent words');
    mergeConversation({ ...c, rev: 5, title: 'Manual Codex', titleSource: 'user' }, fromLive('session'));
    mergeConversation({ ...c, rev: 0, lastActivityAt: 8 }, FROM_CENTRAL);
    mergeConversation({ ...c, rev: 4, title: 'Older snapshot' }, fromSnapshot('session'));
  });
  await act(async () => renameGptChat(machine, 'plain', 'Manual  GPT'));
  expect(fake.rename).toHaveBeenCalledTimes(1);
  expect(fake.list).toHaveBeenCalledTimes(2);
  for (const tab of [a, b]) {
    expect(tab.result.current.record).toMatchObject({
      title: 'Manual Codex',
      titleSource: 'user',
      lastActivityAt: 8,
    });
    expect(tab.result.current.chats?.[0].title).toBe('Manual GPT');
    expect(tab.result.current.draft.text).toBe('Unsent words');
    expect(tab.result.current.talk).toBeNull();
    expect(tab.result.current.agent?.text).toContain('failing check');
  }
  act(() => {
    b.result.current.agent!.onDone();
    mergeConversation(
      { ...c, rev: 6, title: 'Requested retitle', titleSource: 'agent' },
      fromLive('session'),
    );
  });
  expect(a.result.current.agent).toBeNull();
  expect(a.result.current.record?.title).toBe('Requested retitle');
  await tick(ASK_AFTER_MS * 2);
  expect(fake.ask).not.toHaveBeenCalled();
  act(() => forgetReads());
  expect(a.result.current.draft.text).toBe('');
  expect(b.result.current.chats).toBeNull();
});

it('deduplicates agent requests across tabs, waits for a model and separates provider and rewound history', async () => {
  const c = fixture();
  c.lastTurn!.snippet = 'Done';
  const useHint = (record: Conversation) => useNextPrompt(record, true, true);
  const a = renderHook(useHint, { initialProps: c });
  const b = renderHook(useHint, { initialProps: c });
  await tick(ASK_AFTER_MS + 1);
  expect(fake.ask).toHaveBeenCalledTimes(1);
  const show = (record: Conversation) => {
    a.rerender(record);
    b.rerender(record);
  };
  show({ ...c, pendingModel: { id: 'b' } as Conversation['pendingModel'] });
  await tick(ASK_AFTER_MS + 1);
  expect(fake.ask).toHaveBeenCalledTimes(1);
  const next = { ...c, model: { id: 'b', effort: null } };
  show(next);
  await tick(ASK_AFTER_MS + 1);
  expect(fake.ask).toHaveBeenCalledTimes(2);
  show({ ...next, provider: 'antigravity' });
  await tick(ASK_AFTER_MS + 1);
  expect(fake.ask).toHaveBeenCalledTimes(3);
  show({ ...next, lastTurn: { ...c.lastTurn!, startedAt: c.lastTurn!.startedAt + 1 } });
  await tick(ASK_AFTER_MS + 1);
  expect(fake.ask).toHaveBeenCalledTimes(4);
  show({ ...c, nextPrompt: { turnId: 't', by: 'harness', text: 'Previous provider' } });
  expect(a.result.current).toBeNull();
});

it('shares a new-chat lookup and never sends the directory, draft or hint in telemetry', async () => {
  const useTarget = (cwd: string) =>
    useTargetPrompt({ machineId: machine, cwd, enabled: true, projectId: null });
  const a = renderHook(useTarget, { initialProps: '/private/one' });
  const b = renderHook(useTarget, { initialProps: '/private/one' });
  await tick();
  expect(requests).toHaveBeenCalledTimes(1);
  const first = a.result.current!;
  expect(first.text).toBe(target.text);
  expect(first.key).toBe(b.result.current?.key);
  a.rerender('/private/two');
  expect(a.result.current).toBeNull();
  await tick();
  expect(a.result.current?.key).not.toBe(first.key);
  expect(a.result.current?.key).not.toContain('private');
  const hide = first.onShow!();
  const second = b.result.current!.onShow!();
  const payloads = requests.mock.calls.filter(([, init]) => init.method === 'POST');
  expect(payloads).toHaveLength(1);
  expect(JSON.stringify(requests.mock.calls)).not.toMatch(/private|Review the task|Unsent words/);
  act(() => {
    first.onDismiss?.();
    first.onDone();
  });
  expect(b.result.current).toBeNull();
  hide();
  second();
  act(() => forgetReads());
  const count = requests.mock.calls.length;
  first.onShow!()();
  first.onDone();
  expect(requests).toHaveBeenCalledTimes(count);
});

it('consumes only the original draft and never claims retyped text, new chips or another session', () => {
  const reset = vi.fn();
  setDraftText(NEW_CHAT, 'Same words');
  const old = firstDraft('Same words');
  setDraftText(NEW_CHAT, 'Changed');
  setDraftText(NEW_CHAT, 'Same words');
  old.clear(reset);
  expect(draftText(NEW_CHAT)).toBe('Same words');
  const before = firstDraft('Same words');
  setMentions(NEW_CHAT, [{ id: 'm', kind: 'task', label: 'New task', url: '/task' }]);
  before.clear(reset);
  expect(mentionsStore.get(NEW_CHAT)).toHaveLength(1);
  const account = firstDraft('Same words');
  forgetReads();
  account.clear(reset);
  expect(reset).not.toHaveBeenCalled();
  firstDraft('Same words').clear(reset);
  expect(reset).toHaveBeenCalledTimes(1);
  expect(draftText(NEW_CHAT)).toBe('');
});
