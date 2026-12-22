// @vitest-environment jsdom
// «Послушать» where the voice cannot start: the notice leads to the sign-in the voice runs on, or to its switch.
import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flush } from '@/next/core/store';
import type { MachineId } from '@/next/protocol/v2';
import { closeVoiceLogin, useVoiceLoginAsk } from '@/next/stores/voice-login';

vi.mock('@/next/i18n', () => ({ t: (key: string) => key }));
const toasts = vi.hoisted(() => [] as { text: string; label?: string; run?: () => void }[]);
vi.mock('@/next/ui/toast', () => ({
  toast: (text: string, o: { action?: { label: string; onClick: () => void } } = {}) => {
    toasts.push({ text, label: o.action?.label, run: o.action?.onClick });
    return () => undefined;
  },
}));
const state = vi.hoisted(() => ({ current: {} as object }));
vi.mock('@/next/features/voice-live/api', async (original) => ({
  ...(await original<object>()),
  loadVoiceState: () => Promise.resolve(state.current),
}));
const digest = vi.hoisted(() => ({ fail: null as string | null, play: vi.fn() }));
vi.mock('@/next/features/voice-live/use-digest-voice', () => ({ useDigestVoice: () => digest }));
const goTo = vi.hoisted(() => vi.fn());
vi.mock('@/next/routes/routes', () => ({ goTo, ROUTE: { settings: 'settings' } }));

import { useDayVoice } from '@/next/features/day/day-voice';

const M = 'm1' as MachineId;
const listen = async () => {
  const { result } = renderHook(() => useDayVoice([], M));
  await act(async () => result.current.listen());
};
const act1 = () =>
  act(() => {
    toasts[0]?.run?.();
    flush();
  });
const asked = () => renderHook(() => useVoiceLoginAsk()).result.current;

beforeEach(() => {
  toasts.length = 0;
  digest.fail = null;
  goTo.mockReset();
});
afterEach(() => act(() => closeVoiceLogin()));

it('opens the sign-in of Codex where there is none', async () => {
  state.current = { ready: false, subscription: true, signedIn: false };
  await listen();
  expect(toasts).toMatchObject([
    { text: 'next.chatgpt.voice.fail.noLogin', label: 'next.chatgpt.voice.signIn' },
  ]);
  act1();
  expect(asked()).toEqual({ machine: M, why: 'missing' });
  expect(goTo).not.toHaveBeenCalled();
});

it('opens it for a refused one too', () => {
  digest.fail = 'login';
  renderHook(() => useDayVoice([], M));
  expect(toasts).toMatchObject([
    { text: 'next.chatgpt.voice.fail.login', label: 'next.chatgpt.voice.signIn' },
  ]);
  act1();
  expect(asked()).toEqual({ machine: M, why: 'refused' });
});

it('leads to the switch of the voice mode where it is off', async () => {
  state.current = { ready: false, subscription: false };
  await listen();
  act1();
  expect(goTo).toHaveBeenCalledWith({ kind: 'settings', section: 'voice' });
  expect(asked()).toBeNull();
});
