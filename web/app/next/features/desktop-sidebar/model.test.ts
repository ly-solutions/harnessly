import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ISidebarChat } from '@/next/features/sidebar/types';
import { parseDesktopState, publishOf, throttle } from './model';

describe('parseDesktopState', () => {
  it('reads the desktop state and drops what is malformed', () => {
    const state = parseDesktopState({
      mode: 'shared',
      browser: 'local',
      theme: 'dark',
      active: { server: 's1', chat: 'c1' },
      servers: [
        {
          id: 's1',
          name: 'Home',
          type: 'local',
          state: 'online',
          proxy: null,
          props: { brand: 'H', chats: [] },
        },
        { name: 'no id' },
        { id: 's2', state: 'weird', props: ['not', 'an', 'object'] },
      ],
    });
    expect(state.theme).toBe('dark');
    expect(state.active).toEqual({ server: 's1', chat: 'c1' });
    expect(state.servers.map((s) => s.id)).toEqual(['s1', 's2']);
    expect(state.servers[0].props).toEqual({ brand: 'H', chats: [] });
    expect(state.servers[1]).toMatchObject({ name: 's2', state: 'offline', props: null });
  });

  it('gives the empty state for nothing', () => {
    expect(parseDesktopState(null)).toEqual({
      mode: 'shared',
      handsFree: null,
      theme: null,
      active: { server: null, chat: null },
      servers: [],
      sidebarWidth: null,
    });
  });

  it('distinguishes an idle microphone from an unsupported shell', () => {
    expect(parseDesktopState({ handsFree: false }).handsFree).toBe(false);
    expect(parseDesktopState({ handsFree: true }).handsFree).toBe(true);
    expect(parseDesktopState({ handsFree: 'false' }).handsFree).toBeNull();
  });

  it('reads the width of the sidebar the desktop lays out', () => {
    expect(parseDesktopState({ sidebarWidth: 300.4 }).sidebarWidth).toBe(300);
    expect(parseDesktopState({ sidebarWidth: -1 }).sidebarWidth).toBeNull();
    expect(parseDesktopState({ sidebarWidth: '300' }).sidebarWidth).toBeNull();
  });
});

describe('publishOf', () => {
  const base: ISidebarChat = {
    id: 'a',
    title: 'A',
    status: 'done',
    pinned: true,
    projectId: 'p',
    createdAt: 1,
    lastPromptAt: 2,
    lastActivityAt: 3,
    terminal: true,
    canStopTerminal: false,
  };

  it('maps a sidebar chat to the published fields', () => {
    const out = publishOf(
      [base, { ...base, id: 'b', status: 'thinking', parentId: 'a', machine: 'box', pinned: false }],
      [{ id: 'p', name: 'Proj', elsewhere: true }],
      'b',
    );
    expect(out).toEqual({
      chats: [
        {
          id: 'a',
          title: 'A',
          status: 'done',
          pinned: true,
          unread: true,
          projectId: 'p',
          parentId: null,
          lastActivityAt: 3,
          machine: null,
        },
        {
          id: 'b',
          title: 'A',
          status: 'thinking',
          pinned: false,
          unread: false,
          projectId: 'p',
          parentId: 'a',
          lastActivityAt: 3,
          machine: 'box',
        },
      ],
      projects: [{ id: 'p', name: 'Proj' }],
      current: 'b',
    });
  });

  it('publishes no projects while they load', () => {
    expect(publishOf([], null, null)).toEqual({ chats: [], projects: [], current: null });
  });
});

describe('throttle', () => {
  afterEach(() => vi.useRealTimers());

  it('calls at once, then once more at the end of the window with the latest arguments', () => {
    vi.useFakeTimers();
    const fn = vi.fn();
    const call = throttle(fn, 300);
    call(1);
    expect(fn).toHaveBeenCalledTimes(1);
    call(2);
    call(3);
    expect(fn).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(300);
    expect(fn).toHaveBeenCalledTimes(2);
    expect(fn).toHaveBeenLastCalledWith(3);
    vi.advanceTimersByTime(300);
    expect(fn).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(300);
    call(4);
    expect(fn).toHaveBeenCalledTimes(3);
  });

  it('drops a pending call on cancel', () => {
    vi.useFakeTimers();
    const fn = vi.fn();
    const call = throttle(fn, 300);
    call(1);
    call(2);
    call.cancel();
    vi.advanceTimersByTime(1000);
    expect(fn).toHaveBeenCalledTimes(1);
  });
});
