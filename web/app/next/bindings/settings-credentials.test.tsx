// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import type { LoginFlow } from '@/next/protocol/v2';

const api = vi.hoisted(() => ({
  startLogin: vi.fn(),
  loadLogin: vi.fn(),
  sendLoginCode: vi.fn(),
  cancelLogin: vi.fn(),
  logoutAgent: vi.fn(),
  putAgentKey: vi.fn(),
}));
vi.mock('@/next/features/accounts/api', () => api);

import { useAgentCredentials } from '@/next/bindings/settings-credentials';

beforeAll(() => pinLocale('en'));
beforeEach(() => {
  vi.resetAllMocks();
  api.loadLogin.mockResolvedValue({ ok: true, value: { flow: null } });
});
afterEach(cleanup);

const flow = (over: Partial<LoginFlow>): LoginFlow => ({
  id: 'f1',
  provider: 'claude',
  mode: 'subscription',
  state: 'awaiting',
  input: 'code',
  url: 'https://example.test/auth',
  userCode: null,
  startedAt: 1,
  expiresAt: 2,
  reason: null,
  ...over,
});

describe('the sign-in of an agent', () => {
  it('waits for the code and sends it with the flow id', async () => {
    api.startLogin.mockResolvedValue({ ok: true, value: { flow: flow({}) } });
    api.sendLoginCode.mockResolvedValue({ ok: true, value: { flow: flow({ state: 'checking' }) } });
    const reload = vi.fn();
    const { result } = renderHook(() => useAgentCredentials('m', 'claude', null, reload));
    await act(async () => {
      await result.current.onLogin('subscription');
    });
    expect(result.current.login).toEqual({
      k: 'waiting',
      url: 'https://example.test/auth',
      userCode: null,
      asksCode: true,
    });
    await act(async () => {
      expect(await result.current.onSubmitCode('abc-123')).toBeNull();
    });
    expect(api.sendLoginCode).toHaveBeenCalledWith('m', 'claude', 'f1', 'abc-123', undefined);
    await waitFor(() => expect(result.current.login.k).toBe('checking'));
  });

  it('reads the settings again when the login is done', async () => {
    api.startLogin.mockResolvedValue({ ok: true, value: { flow: flow({ state: 'done' }) } });
    const reload = vi.fn();
    const { result } = renderHook(() => useAgentCredentials('m', 'claude', null, reload));
    await act(async () => {
      await result.current.onLogin('console');
    });
    expect(reload).toHaveBeenCalled();
    expect(result.current.login.k).toBe('idle');
  });

  it('says why a login was refused', async () => {
    api.startLogin.mockResolvedValue({ r: 'refused', code: 'conflict', status: 409 });
    const { result } = renderHook(() => useAgentCredentials('m', 'claude', null, vi.fn()));
    let text: string | null = null;
    await act(async () => {
      text = await result.current.onLogin('subscription');
    });
    expect(text).toBe('A sign-in is already running');
    expect(result.current.login.k).toBe('idle');
  });
});

describe('a device sign-in and a phone', () => {
  const device = (over: Partial<LoginFlow> = {}) =>
    flow({ provider: 'codex', mode: 'device', input: 'none', userCode: 'AB12-CD345', ...over });
  const answer = (f: LoginFlow | null) => ({ ok: true, value: { flow: f } });
  const open = async (onChanged = vi.fn()) => {
    const view = renderHook(() => useAgentCredentials('m', 'codex', null, onChanged));
    await act(async () => {});
    return view;
  };

  it('takes up after a reload the sign-in that is on, and leaves an old one alone', async () => {
    api.loadLogin.mockResolvedValue(answer(device()));
    const { result } = await open();
    expect(result.current.login).toMatchObject({ k: 'waiting', userCode: 'AB12-CD345' });

    cleanup();
    const reload = vi.fn();
    api.loadLogin.mockResolvedValue(answer(device({ state: 'done' })));
    const again = await open(reload);
    expect(again.result.current.login.k).toBe('idle');
    expect(reload).not.toHaveBeenCalled();
  });

  it('goes on with the sign-in another screen has started', async () => {
    const { result } = await open();
    api.startLogin.mockResolvedValue({ r: 'refused', code: 'conflict', status: 409 });
    api.loadLogin.mockResolvedValue(answer(device()));
    await act(async () => {
      expect(await result.current.onLogin('subscription')).toBeNull();
    });
    expect(result.current.login).toMatchObject({ k: 'waiting', userCode: 'AB12-CD345' });
  });

  it('finds the sign-in whose start was not answered in time', async () => {
    const { result } = await open();
    api.startLogin.mockResolvedValue({ r: 'timeout' });
    api.loadLogin.mockResolvedValue(answer(device({ state: 'starting', url: null, userCode: null })));
    await act(async () => {
      expect(await result.current.onLogin('subscription')).toBeNull();
    });
    expect(result.current.login).toEqual({ k: 'starting', installing: false });
  });

  it('asks at once when the person comes back from the sign-in page', async () => {
    const reload = vi.fn();
    api.loadLogin.mockResolvedValue(answer(device()));
    const { result } = await open(reload);
    api.loadLogin.mockClear();
    api.loadLogin.mockResolvedValue(answer(device({ state: 'done' })));
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    expect(api.loadLogin).toHaveBeenCalledTimes(1);
    expect(reload).toHaveBeenCalledTimes(1);
    expect(result.current.login.k).toBe('idle');
  });

  it('says that a restart of the machine ended the sign-in', async () => {
    api.loadLogin.mockResolvedValue(answer(device()));
    const { result } = await open();
    api.loadLogin.mockResolvedValue(answer(null));
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    expect(result.current.login).toEqual({
      k: 'failed',
      reason: 'The machine restarted and the sign-in was lost. Start it again',
    });
  });

  it('tells that the agent is being installed, and why it could not be', async () => {
    const { result } = await open();
    api.startLogin.mockResolvedValue(
      answer(device({ state: 'starting', url: null, userCode: null, installing: true })),
    );
    await act(async () => {
      await result.current.onLogin('subscription');
    });
    expect(result.current.login).toEqual({ k: 'starting', installing: true });
    api.loadLogin.mockResolvedValue(
      answer(device({ state: 'failed', url: null, reason: 'not-installed', detail: 'No room.' })),
    );
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    expect(result.current.login).toEqual({
      k: 'failed',
      reason: 'Could not install Codex on the machine. No room.',
    });
  });
});
