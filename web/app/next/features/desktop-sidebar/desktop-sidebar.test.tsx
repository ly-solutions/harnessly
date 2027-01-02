// @vitest-environment jsdom
// The shared sidebar of Harnessly Desktop is the real Sidebar: the chats of every server in it, a click goes to the
// page it came from, and it wears the look of the page in front.
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

const native = vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  Element.prototype.animate = (() => ({ finished: Promise.resolve(), cancel: () => undefined })) as never;
  const listeners = new Map<string, (payload: unknown) => void>();
  return {
    listeners,
    state: null as unknown,
    call: vi.fn(),
  };
});

vi.mock('@/next/lib/native/native', () => {
  const shell = {
    has: () => true,
    on: (event: string, cb: (payload: unknown) => void) => {
      native.listeners.set(event, cb);
      return () => native.listeners.delete(event);
    },
    call: (method: string, params: { op: string; args: unknown }) => {
      native.call(method, params);
      return Promise.resolve(params.op === 'state' ? native.state : undefined);
    },
  };
  return { nativeShell: () => Promise.resolve(shell), nativeShellNow: () => shell };
});

import { ThemeProvider } from '@/platform/theme';
import { t } from '@/next/i18n';
import DesktopSidebar from './desktop-sidebar';
import { serializeProps } from './wire';

afterEach(cleanup);

const chat = (id: string, title: string) => ({
  id,
  title,
  status: 'none',
  pinned: false,
  projectId: null,
  createdAt: Date.now() - 1000,
  lastPromptAt: Date.now() - 1000,
  lastActivityAt: Date.now() - 1000,
  terminal: true,
  canStopTerminal: true,
});

const page = (brand: string, chats: unknown[], mode: 'light' | 'dark') =>
  serializeProps({
    brand,
    chats,
    projects: [],
    favorites: { groups: [], loose: [] },
    loadError: null,
    currentId: null,
    view: 'chat',
    person: { name: 'Ann' },
    machine: null,
    otherMachines: [],
    unread: false,
    notificationsOpen: false,
    searchOpen: false,
    more: [],
    profile: [],
    actions: { onPin: () => undefined },
    onOpen: () => undefined,
    onNewChat: () => undefined,
    onSearch: () => undefined,
    onNotifications: () => undefined,
    $skin: { mode, palette: 'graphite', looks: {}, vars: {} },
  }).data;

describe('DesktopSidebar', () => {
  it('opens the island on click and its options on a context request', async () => {
    native.state = {
      mode: 'shared',
      active: { server: 'a', chat: null },
      servers: [{ id: 'a', name: 'Alpha', state: 'online', props: page('Alpha', [], 'light') }],
    };
    render(
      <ThemeProvider>
        <DesktopSidebar />
      </ThemeProvider>,
    );
    const button = await screen.findByRole('button', { name: t('next.sidebar.control') });
    native.call.mockClear();
    fireEvent.click(button);
    expect(fireEvent.contextMenu(button, { button: 2 })).toBe(false);
    expect(fireEvent.keyDown(button, { key: 'ContextMenu' })).toBe(false);
    expect(fireEvent.keyDown(button, { key: 'F10', shiftKey: true })).toBe(false);
    expect(native.call.mock.calls).toEqual([
      ['desktop.call', { op: 'control.show', args: {} }],
      ['desktop.call', { op: 'control.options', args: {} }],
      ['desktop.call', { op: 'control.options', args: {} }],
      ['desktop.call', { op: 'control.options', args: {} }],
    ]);
  });

  it('draws the chats of all servers and sends a click to the server of the chat', async () => {
    native.state = {
      mode: 'shared',
      active: { server: 'b', chat: null },
      servers: [
        {
          id: 'a',
          name: 'Alpha',
          state: 'online',
          props: page('Alpha', [chat('a1', 'From alpha')], 'light'),
        },
        { id: 'b', name: 'Beta', state: 'online', props: page('Beta', [chat('b1', 'From beta')], 'dark') },
      ],
    };
    render(
      <ThemeProvider>
        <DesktopSidebar />
      </ThemeProvider>,
    );
    expect(await screen.findByText('From alpha')).toBeTruthy();
    expect(screen.getByText('From beta')).toBeTruthy();
    // The server in front is named at the top, each chat says its server, and the look is the front's: dark.
    expect(document.querySelector('.hx-hubmenu__name')?.textContent).toBe('Beta');
    expect([...document.querySelectorAll('.hx-item__hub')].map((el) => el.textContent).sort()).toEqual([
      'Alpha',
      'Beta',
    ]);
    await waitFor(() => expect(document.documentElement.classList.contains('dark')).toBe(true));

    native.call.mockClear();
    fireEvent.click(screen.getByText('From alpha'));
    await waitFor(() =>
      expect(native.call).toHaveBeenCalledWith('desktop.call', {
        op: 'sidebar.call',
        args: { server: 'a', path: 'onOpen', args: ['a1'], focus: true },
      }),
    );

    // Another server comes to the front: its look, light.
    const servers = (native.state as { servers: unknown[] }).servers;
    act(() =>
      native.listeners.get('desktop.state')?.({
        ...(native.state as object),
        active: { server: 'a', chat: 'a1' },
        servers,
      }),
    );
    expect(document.querySelector('.hx-hubmenu__name')?.textContent).toBe('Alpha');
    await waitFor(() => expect(document.documentElement.classList.contains('dark')).toBe(false));
  });
});
