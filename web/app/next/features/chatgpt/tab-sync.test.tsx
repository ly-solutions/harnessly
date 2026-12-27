// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { useGptExtra } from '@/next/bindings/use-gpt-extra';
import * as api from '@/next/features/chatgpt/api';
import ChatScreen from '@/next/features/chatgpt/chat-screen';
import { carryDraft, forgetGptDraft, useGptDraft } from '@/next/features/chatgpt/drafts';
import { gptChatsChanged, renameGptChat, useGptChats } from '@/next/features/chatgpt/store';
import { forgetReads } from '@/next/stores/kept-reads';
import {
  createTab,
  parseSaved,
  planOpen,
  resetTabs,
  serialize,
  startTabs,
  tabs,
  tabsSnapshot,
} from '@/next/stores/tabs';

vi.mock('@/next/features/composer/composer', () => ({
  default: (p: { value: string; onChange: (s: string) => void; onSubmit: () => void }) => (
    <>
      <textarea aria-label="Draft" value={p.value} onChange={(e) => p.onChange(e.target.value)} />
      <button onClick={p.onSubmit}>Send</button>
    </>
  ),
}));
vi.mock('@/next/features/chatgpt/chat-menu', () => ({
  default: ({ title }: { title: string }) => <span data-testid="menu">{title}</span>,
}));
vi.mock('@/next/features/voice-live/voice-layer', () => ({ VoiceSlot: () => null }));
vi.mock('@/next/features/voice-live/field', () => ({ useVoiceNow: () => null, askVoiceStart: vi.fn() }));
vi.mock('@/next/features/chatgpt/model-chip', () => ({ default: () => null }));
vi.mock('@/next/stores/me', () => ({ useMe: () => ({ k: 'loading' }) }));
vi.mock('@/next/stores/drafts', () => ({ NEW_CHAT: 'new', setDraftText: vi.fn() }));
vi.mock('@/next/bindings/next-prompt', () => ({ useTalkPrompt: () => null, reportChatPromptSent: vi.fn() }));

const id = '0123456789abcdef01';
const other = 'fedcba9876543210ab';
const row = (title: string, updatedAt = 1, chat = id) => ({
  id: chat,
  title,
  createdAt: 1,
  updatedAt,
  running: false,
});
const detail = (title: string, updatedAt = 1, chat = id) => ({
  chat: { ...row(title, updatedAt, chat), messages: [] },
  running: false,
});
const screen = (machine: string, chat = id) => (
  <ChatScreen
    key={machine + chat}
    machine={machine}
    id={chat}
    onOpenDrawer={vi.fn()}
    onOpenSettings={vi.fn()}
  />
);
const input = (node: HTMLElement) => within(node).getByLabelText('Draft') as HTMLTextAreaElement;
const enter = (node: HTMLElement, value: string) => fireEvent.change(input(node), { target: { value } });
const title = (node: HTMLElement) => within(node).getByTestId('menu').textContent;

beforeEach(() => {
  setScheduler('sync');
  vi.stubGlobal('EventSource', undefined);
  vi.spyOn(api, 'loadChats').mockImplementation(async (m) => [row(m), row('Other', 1, other)]);
  vi.spyOn(api, 'loadChat').mockImplementation(async (m, chat) => detail(chat === id ? m : 'Other', 1, chat));
  vi.spyOn(api, 'loadState').mockResolvedValue({
    accounts: [{ key: 'default', label: '', signedIn: true, planUse: true, active: true }],
    pending: false,
  });
  vi.spyOn(api, 'loadModels').mockResolvedValue([]);
  vi.spyOn(api, 'sendMessage').mockRejectedValue(new Error('refused'));
});

afterEach(() => {
  cleanup();
  forgetReads();
  setScheduler('frame');
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('ChatGPT tab identity and drafts', () => {
  it('keeps restored manual names and storage notifications inside their own login', () => {
    const path = '/chatgpt/' + id + '?m=one';
    try {
      startTabs(path, false, 'account-one');
      tabs.patch(tabsSnapshot().active, { title: 'Private manual name' });
      tabs.flush();
      const key = Object.keys(localStorage).find((key) =>
        localStorage.getItem(key)?.includes('Private manual name'),
      )!;
      expect(key).toBeTruthy();
      expect(key).not.toContain('account-one');
      const value = localStorage.getItem(key);
      startTabs('/', true, null);
      expect(JSON.stringify(tabsSnapshot())).not.toContain('Private manual name');
      startTabs('/', true, 'account-two');
      window.dispatchEvent(new StorageEvent('storage', { key, newValue: value }));
      expect(JSON.stringify(tabsSnapshot())).not.toContain('Private manual name');
      startTabs('/', true, 'account-one');
      expect(tabsSnapshot().tabs.find((tab) => tab.path === path)?.title).toBe('Private manual name');
    } finally {
      resetTabs();
      localStorage.clear();
      sessionStorage.clear();
    }
  });

  it('withdraws a delayed ChatGPT handoff when the destination changes under unchanged words', async () => {
    let finish!: (v: ReturnType<typeof detail>['chat']) => void;
    vi.spyOn(api, 'createChat').mockReturnValue(new Promise((resolve) => (finish = resolve)));
    const clear = vi.fn();
    const picker = renderHook((dest: string) => useGptExtra('one', 'Keep', clear, dest), {
      initialProps: 'talk',
    });
    await waitFor(() => expect(picker.result.current?.signIn).toBeNull());
    act(() => picker.result.current!.onPick('plan-model'));
    picker.rerender('task:codex');
    await act(async () => finish(detail('Old').chat));
    const old = renderHook(() => useGptDraft('one', id));
    expect(old.result.current.auto).toBe(false);
    expect(old.result.current.text).toBe('');
    expect(clear).not.toHaveBeenCalled();
  });

  it('restores two tabs for equal chat ids on different machines and reuses the correct one', () => {
    const a = createTab('/chatgpt/' + id + '?m=one', 'a');
    const b = planOpen({ tabs: [a], active: a.id }, '/chatgpt/' + id + '?m=two', { id: 'b' });
    const saved = parseSaved(serialize(b.state))!;
    expect(saved.tabs.map((t) => t.id)).toEqual(['a', 'b']);
    expect(planOpen(saved, a.path).state.active).toBe('a');
  });

  it('keeps unsent text on each screen across A → B → another machine → A', async () => {
    const view = render(screen('one'));
    await waitFor(() => expect(title(view.container)).toBe('one'));
    enter(view.container, 'First');
    view.rerender(screen('one', other));
    expect(input(view.container).value).toBe('');
    enter(view.container, 'Other draft');
    view.rerender(screen('two'));
    expect(input(view.container).value).toBe('');
    enter(view.container, 'On two');
    view.rerender(screen('one'));
    expect(input(view.container).value).toBe('First');
    view.rerender(screen('one', other));
    expect(input(view.container).value).toBe('Other draft');
    view.rerender(screen('two'));
    await waitFor(() => expect(title(view.container)).toBe('two'));
    expect(input(view.container).value).toBe('On two');
    expect(api.sendMessage).not.toHaveBeenCalled();
  });

  it('retains a pending send across remount and returns the refused draft to its own chat', async () => {
    let fail!: (e: Error) => void;
    vi.mocked(api.sendMessage).mockReturnValueOnce(new Promise((_, reject) => (fail = reject)));
    const view = render(screen('one'));
    await waitFor(() => expect(title(view.container)).toBe('one'));
    enter(view.container, 'Pending');
    fireEvent.click(within(view.container).getByText('Send'));
    view.rerender(screen('two'));
    enter(view.container, 'New');
    await act(async () => fail(new Error('refused')));
    expect(input(view.container).value).toBe('New');
    view.rerender(screen('one'));
    await waitFor(() => expect(title(view.container)).toBe('one'));
    expect(input(view.container).value).toBe('Pending');
    expect(api.sendMessage).toHaveBeenCalledTimes(1);
  });

  it('locks a pending submit across remount without overwriting a newer draft on refusal', async () => {
    let fail!: (e: Error) => void;
    vi.mocked(api.sendMessage).mockReturnValueOnce(new Promise((_, reject) => (fail = reject)));
    const view = render(screen('one'));
    await waitFor(() => expect(title(view.container)).toBe('one'));
    enter(view.container, 'First');
    fireEvent.click(within(view.container).getByText('Send'));
    view.rerender(screen('two'));
    view.rerender(screen('one'));
    await waitFor(() => expect(title(view.container)).toBe('one'));
    enter(view.container, 'New draft');
    fireEvent.click(within(view.container).getByText('Send'));
    expect(api.sendMessage).toHaveBeenCalledTimes(1);
    await act(async () => fail(new Error('refused')));
    expect(input(view.container).value).toBe('New draft');
  });

  it('does not send a local attachment with a question handed to a reused empty chat', () => {
    const field = renderHook(() => useGptDraft('one', id));
    act(() =>
      field.result.current.setPicked(() => [
        {
          id: 'f',
          name: 'file.txt',
          kind: 'file',
          status: 'ready',
          error: null,
          upload: { name: 'file.txt', mime: 'text/plain', data: 'eA==' },
        },
      ]),
    );
    field.unmount();
    carryDraft('one', id, 'Start page', true);
    const back = renderHook(() => useGptDraft('one', id));
    expect(back.result.current.auto).toBe(false);
    expect(back.result.current.picked[0]?.name).toBe('file.txt');
    expect(back.result.current.text).toBe('Start page');
    act(() => forgetGptDraft('one', id));
    expect(back.result.current.picked).toHaveLength(0);
    expect(back.result.current.text).toBe('');
  });

  it('prevents a delayed account callback from writing into a new account’s draft', () => {
    const before = renderHook(() => useGptDraft('one', id));
    act(() => before.result.current.setText('Before'));
    const old = before.result.current;
    act(() => forgetReads());
    const after = renderHook(() => useGptDraft('one', id));
    expect(after.result.current.text).toBe('');
    act(() => after.result.current.setText('After'));
    act(() => old.setText('Late'));
    expect(after.result.current.text).toBe('After');
  });

  it('withdraws a delayed start-page handoff after typing or changing machines', async () => {
    let finish!: (v: ReturnType<typeof detail>['chat']) => void;
    const create = vi.spyOn(api, 'createChat').mockReturnValue(new Promise((resolve) => (finish = resolve)));
    const clear = vi.fn();
    const picker = renderHook(({ m, text }) => useGptExtra(m, text, clear), {
      initialProps: { m: 'one', text: 'Old' },
    });
    act(() => {
      picker.result.current!.onPick('model');
      picker.result.current!.onPick('model');
    });
    picker.rerender({ m: 'two', text: 'New' });
    await act(async () => finish(detail('Old').chat));
    expect(create).toHaveBeenCalledTimes(1);
    expect(clear).not.toHaveBeenCalled();
    const field = renderHook(() => useGptDraft('one', id));
    expect(field.result.current.text).toBe('');
  });
});

describe('ChatGPT manual title ordering', () => {
  it('keeps a confirmed title in two screens through a stale list and a delayed detail', async () => {
    let finish!: (answer: ReturnType<typeof detail>) => void;
    vi.mocked(api.loadChat).mockReturnValueOnce(new Promise((resolve) => (finish = resolve)));
    vi.spyOn(api, 'renameChat').mockResolvedValue({ ok: true, id, title: 'Manual', updatedAt: 5 });
    const a = render(screen('one'));
    const b = render(screen('one'));
    const list = renderHook(() => useGptChats('one'));
    await waitFor(() => expect(title(b.container)).toBe('one'));
    enter(b.container, 'Draft');
    await act(async () => renameGptChat('one', id, 'Manual'));
    await act(async () => finish(detail('Late detail', 3)));
    await waitFor(() => expect(title(a.container)).toBe('Manual'));
    expect(title(b.container)).toBe('Manual');
    expect(list.result.current?.[0].title).toBe('Manual');
    expect(input(b.container).value).toBe('Draft');
    vi.mocked(api.loadChats).mockResolvedValue([row('Later manual title', 6)]);
    await act(async () => gptChatsChanged('one'));
    expect(title(a.container)).toBe('Later manual title');
    expect(title(b.container)).toBe('Later manual title');
  });

  it('updates the shared list when the first detail is newer than the delayed list', async () => {
    let finish!: (rows: ReturnType<typeof row>[]) => void;
    vi.mocked(api.loadChats).mockReturnValueOnce(new Promise((resolve) => (finish = resolve)));
    vi.mocked(api.loadChat).mockResolvedValue(detail('Manual name', 8));
    const a = render(screen('one'));
    const list = renderHook(() => useGptChats('one'));
    await waitFor(() => expect(title(a.container)).toBe('Manual name'));
    await act(async () => finish([row('Old', 3)]));
    await waitFor(() => expect(list.result.current?.[0].title).toBe('Manual name'));
  });
});
