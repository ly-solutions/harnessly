// @vitest-environment jsdom
// The voice's sign-in from the place that needs it: the box says which sign-in it is, the code is there to copy, and the
// end of it reaches the person and what waited, also with the box closed.
import { useRef } from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest';
import VoiceLoginHost from '@/next/bindings/voice-login-host';
import { flush } from '@/next/core/store';
import { pinLocale } from '@/next/i18n';
import type { LoginFlow } from '@/next/protocol/v2';
import { PortalContext } from '@/next/ui/portal';
import { closeVoiceLogin, openVoiceLogin, voiceLogins } from '@/next/stores/voice-login';

const api = vi.hoisted(() => ({
  startLogin: vi.fn(),
  loadLogin: vi.fn(),
  cancelLogin: vi.fn(),
  sendLoginCode: vi.fn(),
  logoutAgent: vi.fn(),
  putAgentKey: vi.fn(),
}));
vi.mock('@/next/features/accounts/api', () => api);
const plain = vi.hoisted(() => ({ accounts: null as unknown }));
vi.mock('@/next/features/chatgpt/api', () => ({
  loadState: () => Promise.resolve({ accounts: plain.accounts, pending: false }),
}));
const account = vi.hoisted(() => ({ value: { email: 'person@example.org', plan: 'plus' } }));
vi.mock('@/next/features/providers/speech-keys', () => ({
  loadSpeechKeys: () =>
    Promise.resolve({ ok: true, value: { chatgpt: true, chatgptAccount: account.value } }),
}));
vi.mock('@/next/stores/agent-accounts', async (original) => ({
  ...(await original<object>()),
  noteAgentAccount: vi.fn(() => Promise.resolve()),
}));
const toasts: string[] = [];
vi.mock('@/next/ui/toast', async (original) => ({
  ...(await original<object>()),
  toast: (text: string) => {
    toasts.push(text);
    return () => {};
  },
}));

const flow = (over: Partial<LoginFlow> = {}) => ({
  ok: true,
  value: {
    flow: {
      id: 'f1',
      provider: 'codex',
      mode: 'device',
      state: 'awaiting',
      input: 'none',
      url: 'https://example.test/device',
      userCode: 'AB12-CD345',
      startedAt: 1,
      expiresAt: 2,
      reason: null,
      ...over,
    },
  },
});
const back = () => act(async () => void document.dispatchEvent(new Event('visibilitychange')));

beforeAll(() => pinLocale('en'));
beforeEach(() => {
  vi.clearAllMocks();
  toasts.length = 0;
  plain.accounts = null;
  account.value = { email: 'person@example.org', plan: 'plus' };
  api.loadLogin.mockResolvedValue({ ok: true, value: { flow: null } });
  api.startLogin.mockResolvedValue(flow());
});
afterEach(() => {
  act(() => closeVoiceLogin());
  cleanup();
});

const ask = (change: () => void) =>
  act(async () => {
    change();
    flush();
  });

const Page = () => {
  const host = useRef<HTMLDivElement>(null);
  return (
    <PortalContext value={host}>
      <div ref={host} />
      <VoiceLoginHost />
    </PortalContext>
  );
};
const open = async (machine: string) => {
  render(<Page />);
  await ask(() => openVoiceLogin(machine));
};
const start = () =>
  act(async () => void fireEvent.click(screen.getByRole('button', { name: 'Sign in with a subscription' })));

it('signs the machine in where it was asked for', async () => {
  await open('m1');
  expect(screen.getByText('Sign in to ChatGPT for voice')).toBeTruthy();
  await start();
  expect(api.startLogin).toHaveBeenCalledWith('m1', 'codex', 'subscription', undefined);
  expect(screen.getByText('AB12-CD345')).toBeTruthy();
  api.loadLogin.mockResolvedValue(flow({ state: 'done' }));
  await back();
  expect(screen.getByText('Signed in as person@example.org')).toBeTruthy();
  expect(voiceLogins('m1')).toBe(1);
  expect(toasts).toEqual([]);
});

it('says why the sign-in of the plain chat does not do', async () => {
  plain.accounts = [
    { key: 'k', label: 'chat@example.org', signedIn: true, planUse: true, active: true },
    { key: 'o', label: 'old@example.org', signedIn: false, planUse: true, active: false },
  ];
  await open('m2');
  expect(screen.getByText(/plain ChatGPT chat \(chat@example\.org\)/)).toBeTruthy();
});

it('goes on after it was closed, and tells when it is done', async () => {
  await open('m3');
  await start();
  await ask(closeVoiceLogin);
  api.loadLogin.mockResolvedValue(flow({ state: 'done' }));
  await back();
  expect(toasts).toEqual(['Signed in to ChatGPT: voice works']);
  expect(voiceLogins('m3')).toBe(1);
  // Asked for once more, it starts anew.
  api.loadLogin.mockResolvedValue(flow({ state: 'done' }));
  await ask(() => openVoiceLogin('m3', 'refused'));
  expect(screen.getByRole('button', { name: 'Sign in with a subscription' })).toBeTruthy();
  expect(screen.queryByText('Signed in as person@example.org')).toBeNull();
});

it('warns of an account without a plan and lets another one in', async () => {
  account.value = { email: 'person@example.org', plan: 'free' };
  await open('m4');
  await start();
  api.loadLogin.mockResolvedValue(flow({ state: 'done' }));
  await back();
  expect(screen.getByText(/^This account has no ChatGPT plan/)).toBeTruthy();
  await act(async () => void fireEvent.click(screen.getByRole('button', { name: 'Another account' })));
  expect(screen.getByRole('button', { name: 'Sign in with a subscription' })).toBeTruthy();
});
