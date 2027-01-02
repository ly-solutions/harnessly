// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { answerConfirm } from '@/next/features/app-views/confirm';
import {
  addArgs,
  EMPTY_PROXY,
  errorText,
  readDesktopState,
  withScheme,
} from '@/next/features/settings/desktop-app';
import DesktopSection from '@/next/features/settings/desktop-section';
import { pinLocale } from '@/next/i18n';
import { resetNativeShell } from '@/next/lib/native/native';

beforeAll(() => pinLocale('en'));
afterEach(() => {
  cleanup();
  resetNativeShell();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const STATE = {
  mode: 'shared',
  browser: 'local',
  theme: null,
  active: { server: 'a', chat: null },
  servers: [
    {
      id: 'a',
      name: 'Work hub',
      type: 'remote',
      url: 'https://hub.example.com',
      state: 'online',
      proxy: { url: 'http://proxy:3128', bypass: '', username: 'me', hasPassword: true },
      chats: [],
      projects: [],
    },
    { id: 'b', name: 'Laptop', type: 'local', state: 'offline', proxy: null, chats: [], projects: [] },
    { id: 'c', name: 'Box', type: 'ssh', host: 'box.example.com', state: 'auth', proxy: null },
  ],
};

const fakeShell = (call: (method: string, params: unknown) => Promise<unknown>) => {
  const listeners = new Set<(payload: unknown) => void>();
  vi.stubGlobal('harnessly', {
    ready: async () => ({
      protocol: 2,
      shell: { kind: 'electron', version: '1.0.0', os: 'macos', arch: 'arm64' },
      methods: ['desktop.call'],
      events: ['desktop.state'],
    }),
    call,
    on: (_name: string, cb: (payload: unknown) => void) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
  });
  return { emit: (payload: unknown) => act(() => listeners.forEach((cb) => cb(payload))) };
};

describe('the desktop state reader', () => {
  it('keeps servers with an id and falls back on unknown values', () => {
    const read = readDesktopState({
      ...STATE,
      mode: 'weird',
      servers: [...STATE.servers, { name: 'no id' }],
    });
    expect(read?.mode).toBe('shared');
    expect(read?.servers.map((s) => s.id)).toEqual(['a', 'b', 'c']);
    expect(read?.servers[0]?.proxy?.hasPassword).toBe(true);
    expect(read?.active.server).toBe('a');
    expect(readDesktopState(null)).toBeNull();
  });

  it('strips the Electron prefix from an error', () => {
    expect(
      errorText(new Error("Error invoking remote method 'desktop:call': Error: The server did not answer")),
    ).toBe('The server did not answer');
    expect(errorText(new Error('plain'))).toBe('plain');
  });

  it('builds server.add args', () => {
    expect(withScheme('hub.example.com')).toBe('https://hub.example.com');
    expect(withScheme('http://x')).toBe('http://x');
    const base = { url: '', host: '', user: '', port: '', name: '', proxy: EMPTY_PROXY };
    expect(addArgs({ ...base, type: 'remote' })).toBeNull();
    expect(addArgs({ ...base, type: 'remote', url: 'hub.example.com/x' })).toEqual({
      type: 'remote',
      url: 'https://hub.example.com/x',
      host: '',
      user: '',
      port: 0,
      name: 'hub.example.com',
    });
    expect(addArgs({ ...base, type: 'ssh', host: 'box', user: 'u' })).toMatchObject({
      host: 'box',
      user: 'u',
      port: 18022,
      name: 'box',
    });
    expect(addArgs({ ...base, type: 'ssh', host: 'box', port: 'x' })).toBeNull();
    expect(addArgs({ ...base, type: 'local' })).toMatchObject({ type: 'local', name: 'This computer' });
    expect(
      addArgs({ ...base, type: 'remote', url: 'h', proxy: { ...EMPTY_PROXY, url: ' socks5://p:1 ' } })?.proxy,
    ).toEqual({ url: 'socks5://p:1', username: '', password: '', bypass: '' });
  });
});

describe('Settings → Desktop app', () => {
  it('offers control options only when advertised and keeps the current state on acknowledgement', async () => {
    const call = vi.fn(async (_method: string, params: unknown) =>
      (params as { op: string }).op === 'state' ? STATE : { ok: true },
    );
    const shell = fakeShell(call);
    render(<DesktopSection />);
    await screen.findByText('Work hub');
    const options = () => screen.queryByRole('button', { name: 'Control settings' });
    expect(options()).toBeNull();
    shell.emit({ ...STATE, controlOptions: 'true' });
    expect(options()).toBeNull();
    shell.emit({ ...STATE, controlOptions: true });
    call.mockClear();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Control settings' }));
    });
    expect(call.mock.calls).toEqual([['desktop.call', { op: 'control.options', args: {} }]]);
    expect(screen.getByText('Work hub')).toBeTruthy();
    expect(options()).toBeTruthy();
    shell.emit({ ...STATE, controlOptions: false });
    expect(options()).toBeNull();
  });

  it('shows the servers, calls an op and shows a refusal inline', async () => {
    const call = vi.fn(async (_method: string, params: unknown) => {
      const { op } = params as { op: string };
      if (op === 'state') return STATE;
      if (op === 'select')
        throw new Error("Error invoking remote method 'desktop:call': Error: Laptop is offline");
      return undefined;
    });
    const shell = fakeShell(call);
    render(<DesktopSection />);

    expect(await screen.findByText('Work hub')).toBeTruthy();
    expect(screen.getByText('https://hub.example.com · via http://proxy:3128')).toBeTruthy();
    expect(screen.getAllByText('This computer').length).toBeGreaterThan(1);
    expect(screen.getByText('SSH · box.example.com')).toBeTruthy();
    expect(screen.getByText('Sign-in needed')).toBeTruthy();
    expect(call).toHaveBeenCalledWith('desktop.call', { op: 'state', args: {} });

    // The active server has no «Open»; the others do.
    const open = screen.getAllByRole('button', { name: 'Open' });
    expect(open).toHaveLength(2);
    fireEvent.click(open[0]!);
    expect(call).toHaveBeenCalledWith('desktop.call', { op: 'select', args: { server: 'b' } });
    expect((await screen.findByRole('alert')).textContent).toContain('Laptop is offline');

    fireEvent.click(screen.getByRole('radio', { name: 'One per server' }));
    await waitFor(() =>
      expect(call).toHaveBeenCalledWith('desktop.call', { op: 'sidebar.mode', args: { mode: 'own' } }),
    );
    await waitFor(() =>
      expect(screen.getByRole('radio', { name: 'One per server' }).getAttribute('aria-checked')).toBe('true'),
    );

    shell.emit({ ...STATE, servers: [STATE.servers[0]] });
    expect(screen.queryByText('Laptop')).toBeNull();
  });

  it('removes a server only after the confirmation', async () => {
    const call = vi.fn(async (_method: string, params: unknown) =>
      (params as { op: string }).op === 'state' ? STATE : undefined,
    );
    fakeShell(call);
    render(<DesktopSection />);
    await screen.findByText('Work hub');
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[1]!);
    await act(async () => answerConfirm(true));
    await waitFor(() =>
      expect(call).toHaveBeenCalledWith('desktop.call', { op: 'server.remove', args: { server: 'b' } }),
    );
  });

  it('turns control of this computer on only where the build has the executor', async () => {
    const computer = { available: true, enabled: false, running: false, error: null };
    const call = vi.fn(async (_method: string, params: unknown) =>
      (params as { op: string }).op === 'state' ? { ...STATE, computer } : undefined,
    );
    const shell = fakeShell(call);
    render(<DesktopSection />);
    expect(await screen.findByText('Control of this computer')).toBeTruthy();
    fireEvent.click(screen.getByRole('radio', { name: 'On' }));
    await waitFor(() =>
      expect(call).toHaveBeenCalledWith('desktop.call', { op: 'computer', args: { enabled: true } }),
    );
    shell.emit({ ...STATE, computer: { ...computer, available: false } });
    await waitFor(() => expect(screen.queryByText('Control of this computer')).toBeNull());
  });

  it('tracks Mac permissions and recovery without showing On before the helper starts', async () => {
    const computer = { available: true, enabled: true, separate: true, running: false, permissions: null };
    const call = vi.fn(async (_method: string, params: unknown) =>
      (params as { op: string }).op === 'state' ? { ...STATE, controlOptions: true, computer } : undefined,
    );
    const shell = fakeShell(call);
    render(<DesktopSection />);
    expect(await screen.findByText('Starting Harnessly Control…')).toBeTruthy();
    expect(screen.queryByRole('radio', { name: 'On' })).toBeNull();
    const update = (patch: Record<string, unknown>) =>
      shell.emit({ ...STATE, controlOptions: true, computer: { ...computer, ...patch } });
    update({ permissions: { accessibility: 0, screen: 0, input: 0 } });
    expect(
      screen.getByText('Allow Accessibility, Screen Recording, Input Monitoring in macOS System Settings.'),
    ).toBeTruthy();
    update({ permissions: { accessibility: 1, screen: 0, input: 1 } });
    expect(screen.getByText('Allow Screen Recording in macOS System Settings.')).toBeTruthy();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Set up' }));
    });
    expect(call).toHaveBeenLastCalledWith('desktop.call', {
      op: 'control.options',
      args: { page: 'access' },
    });
    update({ recovering: true, error: 'lost connection' });
    expect(screen.getByText('Reconnecting to Harnessly Control…')).toBeTruthy();
    expect(screen.queryByText(/lost connection/)).toBeNull();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Turn off' }));
    });
    expect(call).toHaveBeenLastCalledWith('desktop.call', { op: 'computer', args: { enabled: false } });
    update({ enabled: false });
    expect(screen.getByRole('radio', { name: 'Off' }).getAttribute('aria-checked')).toBe('true');
    update({ running: true, permissions: { accessibility: 1, screen: 1, input: 1, mic: 0 } });
    expect(screen.getByRole('radio', { name: 'On' }).getAttribute('aria-checked')).toBe('true');
    update({ running: true, permissions: { accessibility: 1, screen: 1, input: 0 } });
    expect(screen.queryByRole('radio', { name: 'On' })).toBeNull();
    expect(screen.getByText('Allow Input Monitoring in macOS System Settings.')).toBeTruthy();
  });

  it('retains the legacy on-demand control and only opens advertised options', async () => {
    const computer = { available: true, enabled: true, running: false };
    const shell = fakeShell(async () => ({ ...STATE, computer }));
    render(<DesktopSection />);
    expect((await screen.findByRole('radio', { name: 'On' })).getAttribute('aria-checked')).toBe('true');
    shell.emit({ ...STATE, computer: { ...computer, separate: true, error: 'Unavailable' } });
    expect(screen.queryByRole('button', { name: 'Set up' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Turn off' })).toBeTruthy();
    expect(screen.getByText(/Unavailable/)).toBeTruthy();
  });

  it('says it is only for the desktop in a browser', async () => {
    render(<DesktopSection />);
    expect(await screen.findByText('These settings are only in Harnessly Desktop.')).toBeTruthy();
  });
});
