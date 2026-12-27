// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { machineSwitchLeavesChat, useShellModel, useTabChats } from '@/next/bindings/shell-model';
import { applyConvsEvent } from '@/next/core/realtime/apply';
import { setScheduler } from '@/next/core/store';
import * as gptApi from '@/next/features/chatgpt/api';
import { gptChatsChanged, useGptChats } from '@/next/features/chatgpt/store';
import { stripTabOf } from '@/next/bindings/tabs';
import { resetCore } from '@/next/core/testing/reset';
import { isIdle, TAB_IDLE_MS } from '@/next/features/shell/tab-tidy';
import { PACE } from '@/next/features/shell/tab-strip';
import { CHAT_STATUS } from '@/next/features/sidebar/types';
import type { Conversation, ConvId, MachineId } from '@/next/protocol/v2';
import { connectionStore } from '@/next/stores/connection';
import { conversationsStore, convsLoadedStore } from '@/next/stores/conversations';
import { FROM_CENTRAL, mergeConversation } from '@/next/stores/conversation-merge';
import { activeMachineStore } from '@/next/stores/machines';
import { createTab } from '@/next/stores/tabs';

const A = 'vm-a' as MachineId;
const B = 'vm-b' as MachineId;

const conv = (id: string, machineId: MachineId, state: Conversation['state']): Conversation =>
  ({
    id,
    machineId,
    title: `chat ${id}`,
    state,
    gate: null,
    lastTurn: null,
    seenAt: 0,
    pinned: false,
    projectId: null,
    createdAt: 1,
    lastPromptAt: 1,
    lastActivityAt: 1,
    queue: { count: 0, paused: null },
    rev: 1,
  }) as unknown as Conversation;

const put = (...list: Conversation[]) =>
  act(() => {
    for (const c of list) conversationsStore.set(c.id as ConvId, c);
    convsLoadedStore.set(A, true);
    convsLoadedStore.set(B, true);
  });

afterEach(() => {
  cleanup();
  resetCore();
  setScheduler('frame');
  vi.restoreAllMocks();
});

describe('the tabs over the window know the chats of every machine', () => {
  it('keeps the status of a chat of machine A on its tab while machine B is the open one', () => {
    put(
      conv('on-a', A, { k: 'working', since: 1, turnId: 't' } as Conversation['state']),
      conv('on-b', B, { k: 'idle' } as Conversation['state']),
    );
    act(() => activeMachineStore.set(B));
    const { result } = renderHook(() => useTabChats());
    const tab = stripTabOf(createTab('/c/on-a'), result.current);
    expect(tab.title).toBe('chat on-a');
    expect(tab.busy).toBe(PACE.working);
  });

  it('applies a manual title to the tab and a grouped sidebar row, then honours explicit retitle', () => {
    setScheduler('sync');
    const original: Conversation = {
      ...conv('tab-a', A, { k: 'idle' } as Conversation['state']),
      launch: { id: 'multi', prompt: 'Compare' },
      titleSource: 'first-message',
      provider: 'codex',
    };
    put(original);
    act(() => activeMachineStore.set(A));
    const { result } = renderHook(() => ({ tabs: useTabChats(), shell: useShellModel() }));
    const apply = (rev: number, title: string, titleSource: Conversation['titleSource']) =>
      act(() =>
        applyConvsEvent(A, { type: 'conversation_upsert', conv: { ...original, rev, title, titleSource } }),
      );
    apply(3, 'Manual', 'user');
    act(() => {
      mergeConversation(
        { ...original, title: 'Name before rename', rev: 0, lastActivityAt: 5 },
        FROM_CENTRAL,
      );
    });
    expect(conversationsStore.get(original.id)?.lastActivityAt).toBe(5);
    apply(2, 'Late automatic name', 'agent');
    const tab = createTab('/c/tab-a');
    expect(stripTabOf(tab, result.current.tabs).title).toBe('Manual');
    expect(isIdle({ path: tab.path, leftAt: 0 }, TAB_IDLE_MS + 1)).toBe(false);
    expect(result.current.shell.chats?.[0]).toMatchObject({ title: 'Manual', launch: { named: true } });
    apply(4, 'Requested new name', 'agent');
    expect(stripTabOf(tab, result.current.tabs).title).toBe('Requested new name');
    expect(result.current.shell.chats?.[0]?.launch?.named).toBe(false);
  });

  it('keeps ChatGPT tab titles on their machine and updates them with the list', async () => {
    setScheduler('sync');
    const id = '0123456789abcdef01';
    let title = 'First';
    vi.spyOn(gptApi, 'loadChats').mockImplementation(async (m) => [
      { id, title: m === A ? title : 'Other', updatedAt: 2, createdAt: 1, running: m === A },
    ]);
    act(() => activeMachineStore.set(B));
    const { result } = renderHook(() => {
      useGptChats(A);
      useGptChats(B);
      return useTabChats();
    });
    const tab = { ...createTab(`/chatgpt/${id}?m=${A}`), title: 'Cached' };
    expect(stripTabOf(tab, new Map()).title).toBe('Cached');
    await waitFor(() => expect(stripTabOf(tab, result.current).title).toBe('First'));
    expect(stripTabOf(tab, result.current).busy).toBe(PACE.working);
    expect(stripTabOf(createTab(`/chatgpt/${id}`), result.current).title).toBe('Other');
    title = 'Renamed';
    await act(async () => gptChatsChanged());
    expect(stripTabOf(tab, result.current).title).toBe('Renamed');
  });

  it('says the same status for a chat as its row in the sidebar', () => {
    put(conv('q', A, { k: 'waiting-question' } as Conversation['state']));
    act(() => activeMachineStore.set(A));
    const { result } = renderHook(() => ({ tabs: useTabChats(), shell: useShellModel() }));
    const row = result.current.shell.chats?.find((c) => c.id === 'q');
    expect(row?.status).toBe(CHAT_STATUS.question);
    expect(result.current.tabs.get('q')?.status).toBe(row?.status);
  });

  it("reads each machine's own link: a chat on a machine that is away waits for it", () => {
    put(conv('w', A, { k: 'working', since: 1, turnId: 't' } as Conversation['state']));
    act(() => {
      activeMachineStore.set(B);
      connectionStore.set(A, { k: 'offline', cause: 'network', retryAt: Infinity } as never);
      connectionStore.set(B, { k: 'live' } as never);
    });
    const { result } = renderHook(() => useTabChats());
    expect(result.current.get('w')?.status).toBe(CHAT_STATUS.waitingMachine);
  });
});

describe('picking another machine', () => {
  it('leaves a chat of the machine that was open for that machine’s start page', () => {
    expect(machineSwitchLeavesChat(A, B)).toBe(true);
  });

  it('keeps the screen when the chat on it is of the machine picked, or no chat is on it', () => {
    expect(machineSwitchLeavesChat(B, B)).toBe(false);
    expect(machineSwitchLeavesChat(null, B)).toBe(false);
  });
});
