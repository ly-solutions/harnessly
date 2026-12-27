// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { TRoute } from '@/next/routes/routes';

const sendView = vi.fn();
const view = { current: undefined as Record<string, unknown> | undefined };
const background: { id: string; machineId: string; view: Record<string, unknown> }[] = [];
const storeListeners = new Set<(changed: ReadonlySet<string>) => void>();
const allConvs = () => [{ id: 'tab-1', machineId: 'm1', view: view.current }, ...background];
const notifyStore = (ids: string[]) => {
  const set = new Set(ids);
  for (const fn of storeListeners) fn(set);
};
vi.mock('@/next/commands', () => ({ setConversationView: (...a: unknown[]) => sendView(...a) }));
vi.mock('@/next/stores/machines', () => ({ hasFeature: () => true }));
vi.mock('@/next/stores/conversations', () => ({
  useConversation: () => ({ id: 'tab-1', machineId: 'm1', view: view.current }),
  conversationsStore: {
    values: () => allConvs().values(),
    get: (id: string) => allConvs().find((c) => c.id === id),
    subscribeAll: (fn: (changed: ReadonlySet<string>) => void) => {
      storeListeners.add(fn);
      return () => storeListeners.delete(fn);
    },
  },
}));

import { EXPORT_MS, useChatViewSync } from '@/next/bindings/use-chat-view-sync';
import { keepScreen, keptScreen } from '@/next/stores/chat-screen';
import {
  chatPaneOf,
  chatPanes,
  MAX_CHATS,
  PANE_STATE_KEY,
  resetChatPanes,
  useShownChatPane,
} from '@/next/stores/pane-state';
import { rememberPlace, forgetPlaces } from '@/next/features/chat/feed-place';

const CHAT: TRoute = { kind: 'chat', id: 'tab-1' } as TRoute;

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  sessionStorage.clear();
  resetChatPanes();
  forgetPlaces();
  sendView.mockReset();
  sendView.mockReturnValue({ done: new Promise(() => {}) });
  view.current = undefined;
  background.length = 0;
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe('the chat view on the machine', () => {
  it('sends nothing for a chat nobody arranged, and one write for a change, not one per tick', () => {
    renderHook(() => useChatViewSync(CHAT));
    act(() => void vi.advanceTimersByTime(EXPORT_MS * 2));
    expect(sendView).not.toHaveBeenCalled();
    keepScreen('tab-1', '/designly/d1?chat=tab-1');
    rememberPlace('tab-1', { k: 'at', key: 'row-1', offset: 3 });
    act(() => void vi.advanceTimersByTime(EXPORT_MS * 3));
    expect(sendView).toHaveBeenCalledTimes(1);
    const [machine, conv, body] = sendView.mock.calls[0] as [string, string, Record<string, unknown>];
    expect([machine, conv]).toEqual(['m1', 'tab-1']);
    expect(body.screen).toBe('/designly/d1?chat=tab-1');
    expect(typeof body.at).toBe('number');
  });

  it('exports a pane before a quick switch can let a late background view replace it', () => {
    const { rerender } = renderHook((route: TRoute) => useChatViewSync(route), { initialProps: CHAT });
    const file = { id: 'file-1', kind: 'files', path: '/work/readme.md', file: true } as const;
    const pane = { open: true, tabs: [file], active: file.id };
    chatPanes.update('tab-1', 'm1', (p) => ({ ...p, ...pane }));
    rerender({ kind: 'home' });
    expect(sendView).toHaveBeenCalledWith(
      'm1',
      'tab-1',
      expect.objectContaining({ pane: expect.objectContaining(pane) }),
    );
    view.current = { at: Date.now() - 1, pane: { open: false } };
    notifyStore(['tab-1']);
    rerender(CHAT);
    expect(chatPaneOf('tab-1')).toMatchObject(pane);
  });

  it('does not replace a file opened before the first machine view arrives, and sends the local pane', () => {
    const { rerender } = renderHook(() => useChatViewSync(CHAT));
    const file = { id: 'file-1', kind: 'files', path: '/work/readme.md', file: true } as const;
    chatPanes.update('tab-1', 'm1', (p) => ({ ...p, open: true, tabs: [file], active: file.id }));
    expect(sendView).not.toHaveBeenCalled();

    view.current = { at: Date.now(), pane: { open: false } };
    rerender();
    notifyStore(['tab-1']);
    const pane = { open: true, tabs: [file], active: file.id };
    expect(chatPaneOf('tab-1')).toMatchObject(pane);
    act(() => void vi.advanceTimersByTime(EXPORT_MS));
    expect(sendView).toHaveBeenCalledWith(
      'm1',
      'tab-1',
      expect.objectContaining({ pane: expect.objectContaining(pane) }),
    );
  });

  it.each(['tab-1', 'tab-1#app:notes'])(
    'does not evict the pane on screen (%s) when other chats sync',
    (key) => {
      const { rerender, result } = renderHook(
        (shown) => {
          useChatViewSync(CHAT);
          return useShownChatPane(shown);
        },
        { initialProps: key },
      );
      const file = { id: 'file-1', kind: 'files', path: '/work/readme.md', file: true } as const;
      act(() => {
        chatPanes.update('tab-1', 'm1', (p) => ({ ...p, width: 480 }));
        chatPanes.update(key, 'm1', (p) => ({ ...p, open: true, tabs: [file], active: file.id }));
        vi.advanceTimersByTime(EXPORT_MS);
      });
      expect(result.current.open).toBe(true);
      sendView.mockClear();

      for (let i = 0; i < MAX_CHATS; i++)
        background.push({ id: `tab-bg-${i}`, machineId: 'm2', view: { at: Date.now() } });
      notifyStore(background.map((c) => c.id));
      rerender(key);
      expect(result.current).toMatchObject({ open: true, tabs: [file], active: file.id });
      expect(chatPaneOf('tab-1').width).toBe(480);
      act(() => void vi.advanceTimersByTime(EXPORT_MS));
      expect(sendView).not.toHaveBeenCalled();
      expect(Object.keys(JSON.parse(localStorage.getItem(PANE_STATE_KEY) ?? '{}').chats)).toHaveLength(
        MAX_CHATS,
      );

      rerender('tab-2');
      expect(result.current.open).toBe(false);
      expect(result.current.tabs).toEqual([]);
      rerender(key);
      expect(result.current.active).toBe(file.id);
    },
  );

  it('does not reopen a pane closed by hand before the first machine view arrives', () => {
    const { rerender } = renderHook(() => useChatViewSync(CHAT));
    chatPanes.update('tab-1', 'm1', (p) => ({ ...p, open: true }));
    chatPanes.update('tab-1', 'm1', (p) => ({ ...p, open: false }));

    view.current = { at: Date.now(), pane: { open: true } };
    rerender();
    notifyStore(['tab-1']);
    expect(chatPaneOf('tab-1').open).toBe(false);
    act(() => void vi.advanceTimersByTime(EXPORT_MS));
    expect(sendView).toHaveBeenCalledWith(
      'm1',
      'tab-1',
      expect.objectContaining({ pane: expect.objectContaining({ open: false }) }),
    );
  });

  it('restores the first machine pane if only browser-local metadata changed', () => {
    const { rerender } = renderHook(() => useChatViewSync(CHAT));
    chatPanes.update('tab-1', 'm1', (p) => ({ ...p, view: { scroll: 30 } }));

    view.current = { at: Date.now(), pane: { open: true } };
    rerender();
    notifyStore(['tab-1']);
    expect(chatPaneOf('tab-1')).toMatchObject({ open: true, view: { scroll: 30 } });
    act(() => void vi.advanceTimersByTime(EXPORT_MS));
    expect(sendView).not.toHaveBeenCalled();
  });

  it('takes a newer view of the machine into the stores', () => {
    view.current = {
      at: 5000,
      screen: '/apps/acme.notes?chat=tab-1',
      layouts: {},
      pane: { open: false, maxed: false, width: null, tabs: [], active: '' },
      feed: { k: 'bottom' },
    };
    renderHook(() => useChatViewSync({ kind: 'home' } as TRoute));
    expect(keptScreen('tab-1')?.kind).toBe('app');
  });
});
