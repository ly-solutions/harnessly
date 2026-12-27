// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { canSuggestForReply } from '@/next/features/chatgpt/model';
import ChatScreen from '@/next/features/chatgpt/chat-screen';
import { renameGptChat, useGptChats, useGptTabMachines } from '@/next/features/chatgpt/store';
import { forgetReads } from '@/next/stores/kept-reads';
import { connectionStore } from '@/next/stores/connection';

// Keep the real HTTP adapter, list, answer stream and screen. The field can submit twice in one browser turn.
vi.mock('@/next/features/composer/composer', () => ({
  default: (p: { value: string; onChange: (s: string) => void; onSubmit: () => void }) => (
    <>
      <textarea aria-label="Draft" value={p.value} onChange={(e) => p.onChange(e.target.value)} />
      <button
        onClick={() => {
          p.onSubmit();
          p.onSubmit();
        }}
      >
        Send
      </button>
    </>
  ),
}));
vi.mock('@/next/features/chatgpt/chat-menu', () => ({
  default: ({ title }: { title: string }) => <span data-testid="menu">{title}</span>,
}));
vi.mock('@/next/features/chat/markdown', () => ({ default: ({ md }: { md: string }) => <p>{md}</p> }));
vi.mock('@/next/features/voice-live/voice-layer', () => ({ VoiceSlot: () => null }));
vi.mock('@/next/features/voice-live/field', () => ({ useVoiceNow: () => null }));
vi.mock('@/next/features/chatgpt/model-chip', () => ({ default: () => null }));
vi.mock('@/next/stores/me', () => ({ useMe: () => ({ k: 'loading' }) }));
vi.mock('@/next/stores/drafts', () => ({ NEW_CHAT: 'new', setDraftText: vi.fn() }));

const id = '0123456789abcdef01';
const machine = 'vm-a';
const root = '/api/platform/chatgpt';
const url = (tail: string, m = machine) => `${root}${tail}?machine=${encodeURIComponent(m)}`;
const row = (title: string, updatedAt = 1, running = false) => ({
  id,
  title,
  createdAt: 1,
  updatedAt,
  running,
});
const streams: Source[] = [];

class Source extends EventTarget {
  readyState = 1;
  onerror: (() => void) | null = null;
  constructor(readonly url: string) {
    super();
    streams.push(this);
  }
  close() {
    this.readyState = 2;
  }
  emit(type: string, data = {}) {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
  }
}

function delayed() {
  let finish!: (response: Response) => void;
  const response = new Promise<Response>((resolve) => (finish = resolve));
  return { response, finish };
}

let chat = row('Original');
const request = vi.fn<(url: string, init: RequestInit) => Promise<Response>>();
const posts = () => request.mock.calls.filter(([, init]) => init.method === 'POST');
const field = () => screen.getByLabelText('Draft') as HTMLTextAreaElement;
const type = (text: string) => fireEvent.change(field(), { target: { value: text } });
const open = () =>
  render(<ChatScreen machine={machine} id={id} onOpenDrawer={vi.fn()} onOpenSettings={vi.fn()} />);

beforeEach(() => {
  setScheduler('sync');
  streams.length = 0;
  chat = row('Original');
  request.mockReset().mockImplementation(async (path) => {
    if (path === url('/chats')) return Response.json({ chats: [chat] });
    if (path === url('/chats/' + id))
      return Response.json({ chat: { ...chat, messages: [] }, running: chat.running });
    if (path === url('/models')) return Response.json({ models: [] });
    if (path === url('')) return Response.json({ accounts: [{ signedIn: true, planUse: true }] });
    return Response.json({}, { status: 404 });
  });
  vi.stubGlobal('fetch', request);
  vi.stubGlobal('EventSource', Source);
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible');
});

afterEach(() => {
  cleanup();
  forgetReads();
  connectionStore.delete(machine);
  setScheduler('frame');
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('ChatGPT list and titles', () => {
  it('hides detail, menu and stream on page refusal and restores only the same session draft', async () => {
    chat = row('Private name', 1, true);
    open();
    await screen.findByTestId('menu');
    await waitFor(() => expect(streams).toHaveLength(2));
    type('Unsent words');
    const changes = streams.find((s) => s.url === url('/chats/events'))!;
    const answer = streams.find((s) => s !== changes)!;
    request.mockResolvedValueOnce(Response.json({ error: 'Forbidden' }, { status: 403 }));
    await act(async () => changes.emit('changed'));
    expect(answer.readyState).toBe(2);
    expect(screen.queryByTestId('menu')).toBeNull();
    expect(screen.queryByLabelText('Draft')).toBeNull();
    expect(document.body.textContent).not.toContain('Private name');
    chat = row('Current name', 3);
    await act(async () => changes.emit('changed'));
    await waitFor(() => expect(screen.getByTestId('menu').textContent).toBe('Current name'));
    expect(field().value).toBe('Unsent words');
    act(() => forgetReads());
    expect(document.body.textContent).not.toContain('Current name');
    expect(screen.queryByLabelText('Draft')).toBeNull();
    expect(posts()).toHaveLength(0);
  });

  it('does not keep a stale transcript when a quiet detail update is explicitly refused', async () => {
    open();
    await screen.findByTestId('menu');
    request
      .mockResolvedValueOnce(Response.json({ chats: [row('Changed', 4)] }))
      .mockResolvedValueOnce(Response.json({ error: 'Unauthorized' }, { status: 401 }));
    await act(async () => streams[0].emit('changed'));
    await waitFor(() => expect(screen.queryByTestId('menu')).toBeNull());
    expect(screen.queryByLabelText('Draft')).toBeNull();
  });
  it('drops the previous account before a new tab subscribes on the same machine', async () => {
    const a = renderHook(() => useGptChats(machine));
    await waitFor(() => expect(a.result.current?.[0]?.title).toBe('Original'));
    const stale = delayed();
    request.mockReturnValueOnce(stale.response);
    act(() => streams[0].emit('changed'));
    act(() => forgetReads());
    expect(streams[0].readyState).toBe(2);
    expect(a.result.current).toBeNull();
    chat = row('Next account', 2);
    const b = renderHook(() => useGptChats(machine));
    await waitFor(() => expect(b.result.current?.[0]?.title).toBe('Next account'));
    a.unmount();
    await act(async () => stale.finish(Response.json({ chats: [row('Stale')] })));
    expect(b.result.current?.[0]?.title).toBe('Next account');
    expect(streams[1].readyState).toBe(1);
    request.mockResolvedValueOnce(Response.json({ error: 'Forbidden' }, { status: 403 }));
    await act(async () => streams[1].emit('changed'));
    await waitFor(() => expect(b.result.current).toBeNull());
  });

  it('shares one stream and ignores a GET overtaken by a change and a response from a closed stream', async () => {
    const old = delayed();
    request.mockReturnValueOnce(old.response);
    const a = renderHook(() => useGptChats(machine));
    const b = renderHook(() => useGptChats(machine));
    expect(request).toHaveBeenCalledTimes(1);
    expect(streams.map((s) => s.url)).toEqual([url('/chats/events')]);
    chat = row('Named elsewhere', 2);
    await act(async () => streams[0].emit('changed'));
    await waitFor(() => expect(a.result.current?.[0]?.title).toBe(chat.title));
    await act(async () => old.finish(Response.json({ chats: [row('Stale')] })));
    expect(a.result.current).toBe(b.result.current);
    expect(a.result.current?.[0]?.title).toBe(chat.title);
    a.unmount();
    expect(streams[0].readyState).toBe(1);
    b.unmount();
    expect(streams[0].readyState).toBe(2);
    streams[0].emit('changed');
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('keeps one reader for background tabs until the last tab and screen both leave', async () => {
    const current = renderHook(() => useGptChats(machine));
    const tabs = renderHook((names: string[]) => useGptTabMachines(new Set(names)), {
      initialProps: [machine, machine, 'vm-b'],
    });
    await waitFor(() => expect(current.result.current?.[0]?.title).toBe('Original'));
    expect(streams).toHaveLength(2);
    current.unmount();
    expect(streams[0].readyState).toBe(1);
    tabs.rerender(['vm-b']);
    expect(streams[0].readyState).toBe(2);
    expect(streams[1].readyState).toBe(1);
    expect(streams).toHaveLength(2);
    tabs.unmount();
    expect(streams[1].readyState).toBe(2);
  });

  it('uses the normalized PATCH result, then reconciles older runtimes that only return ok', async () => {
    const list = renderHook(() => useGptChats(machine));
    await waitFor(() => expect(list.result.current?.[0]?.title).toBe('Original'));
    const delayedList = delayed();
    request
      .mockResolvedValueOnce(Response.json({ ok: true, id, title: 'One line', updatedAt: 2 }))
      .mockReturnValueOnce(delayedList.response);
    await act(async () => renameGptChat(machine, id, 'One\nline'));
    expect(request).toHaveBeenCalledWith(
      url('/chats/' + id),
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({ title: 'One\nline' }),
      }),
    );
    expect(list.result.current?.[0]?.title).toBe('One line');
    chat = row('Legacy', 2);
    request.mockResolvedValueOnce(Response.json({ ok: true }));
    await act(async () => renameGptChat(machine, id, 'Legacy'));
    await waitFor(() => expect(list.result.current?.[0]?.title).toBe('Legacy'));
    await act(async () => delayedList.finish(Response.json({ chats: [row('One line', 2)] })));
    expect(list.result.current?.[0]?.title).toBe('Legacy');
  });

  it('ignores a late PATCH when a newer rename has already arrived', async () => {
    const list = renderHook(() => useGptChats(machine));
    await waitFor(() => expect(list.result.current?.[0]?.title).toBe('Original'));
    const slow = delayed();
    request.mockReturnValueOnce(slow.response);
    const saved = renameGptChat(machine, id, 'Old');
    chat = row('New', 3);
    await act(async () => streams[0].emit('changed'));
    await waitFor(() => expect(list.result.current?.[0]?.title).toBe('New'));
    request.mockRejectedValueOnce(new Error('offline'));
    await act(async () => {
      slow.finish(Response.json({ ok: true, id, title: 'Old', updatedAt: 2 }));
      await saved;
    });
    expect(list.result.current?.[0]?.title).toBe('New');
  });

  it('reopens a refused stream when the machine returns and keeps machines separate', async () => {
    const a = renderHook(() => useGptChats(machine));
    const b = renderHook(() => useGptChats('vm + b'));
    await waitFor(() => expect(a.result.current?.[0]?.title).toBe('Original'));
    expect(streams[1].url).toBe(url('/chats/events', 'vm + b'));
    streams[0].readyState = 2;
    streams[0].onerror?.();
    chat = row('Back', 2);
    await act(async () => connectionStore.set(machine, { k: 'live', since: 2 }));
    await waitFor(() => expect(a.result.current?.[0]?.title).toBe('Back'));
    expect(b.result.current).toBeNull();
    expect(streams[2].url).toBe(url('/chats/events'));
  });
});

describe('an open ChatGPT chat', () => {
  it('hides the old suggestion while a remote answer or a detail refresh is pending', () => {
    expect(canSuggestForReply(row('Here', 3, true), 3)).toBe(false);
    expect(canSuggestForReply(row('New reply', 4), 3)).toBe(false);
    expect(canSuggestForReply(row('New reply', 4), 4)).toBe(true);
    expect(canSuggestForReply(undefined, undefined)).toBe(false);
    expect(canSuggestForReply(undefined, 4, false)).toBe(true);
    expect(canSuggestForReply(undefined, 4, true)).toBe(false);
  });

  it('rechecks the detail once when another device deletes the open chat', async () => {
    open();
    await waitFor(() => expect(screen.getAllByText('Original')).toHaveLength(2));
    const detailUrl = url('/chats/' + id);
    const before = request.mock.calls.filter(([path]) => path === detailUrl).length;
    request.mockImplementation(async (path) =>
      path === url('/chats')
        ? Response.json({ chats: [] })
        : Response.json({ error: 'not-found' }, { status: 404 }),
    );
    await act(async () => streams[0].emit('changed'));
    await waitFor(() => expect(screen.queryAllByText('Original')).toHaveLength(0));
    expect(request.mock.calls.filter(([path]) => path === detailUrl)).toHaveLength(before + 1);
    expect(posts()).toHaveLength(0);
  });

  it('updates both titles without replacing the draft, live text or answer subscription', async () => {
    chat = row('Original', 1, true);
    open();
    await waitFor(() => expect(streams).toHaveLength(2));
    const answer = streams.find((s) => s.url === url('/chats/' + id + '/stream'))!;
    type('Unsent words');
    await act(async () => answer.emit('delta', { text: 'Partial' }));
    chat = row('Named on another screen', 2, true);
    await act(async () => streams[0].emit('changed'));
    await waitFor(() => expect(screen.getAllByText(chat.title)).toHaveLength(2));
    expect(field().value).toBe('Unsent words');
    expect(answer.readyState).toBe(1);
    expect(streams).toHaveLength(2);
    await act(async () => answer.emit('delta', { text: ' answer' }));
    expect(await screen.findByText('Partial answer')).toBeTruthy();
    expect(posts()).toHaveLength(0);
  });

  it('rejoins a broken answer stream without another send and ignores its late deltas', async () => {
    chat = row('Working', 2, true);
    open();
    await waitFor(() => expect(streams).toHaveLength(2));
    const first = streams[1];
    type('Keep this');
    vi.useFakeTimers();
    await act(async () => {
      first.onerror?.();
      await vi.advanceTimersByTimeAsync(2500);
    });
    expect(first.readyState).toBe(2);
    expect(streams).toHaveLength(3);
    expect(streams[2].url).toBe(first.url);
    vi.useRealTimers();
    await act(async () => {
      first.emit('delta', { text: 'Expired' });
      streams[2].emit('delta', { text: 'Recovered' });
    });
    expect(await screen.findByText('Recovered')).toBeTruthy();
    expect(field().value).toBe('Keep this');
    expect(posts()).toHaveLength(0);
  });

  it('sends once on double submit and preserves later input after a refusal', async () => {
    open();
    await screen.findByTestId('menu');
    const pending = delayed();
    request.mockReturnValueOnce(pending.response);
    type('First');
    fireEvent.click(screen.getByText('Send'));
    type('Later');
    expect(posts()).toHaveLength(1);
    await act(async () => pending.finish(Response.json({ error: 'busy' }, { status: 409 })));
    await waitFor(() => expect(field().value).toBe('First\nLater'));
    expect(posts()).toHaveLength(1);
  });

  it.each([200, 409])('ignores an old screen’s late send response (%s)', async (status) => {
    const old = open();
    await screen.findByTestId('menu');
    const pending = delayed();
    request.mockReturnValueOnce(pending.response);
    type('First');
    fireEvent.click(screen.getByText('Send'));
    old.unmount();
    open();
    await screen.findByTestId('menu');
    type('Next draft');
    await act(async () => pending.finish(Response.json({ message: { id: 'm' } }, { status })));
    expect(field().value).toBe('Next draft');
    expect(streams.filter((s) => s.url.includes('/stream?'))).toHaveLength(0);
    expect(posts()).toHaveLength(1);
  });
});
