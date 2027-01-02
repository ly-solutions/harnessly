// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Conversation } from '@/next/protocol/v2';
import type { IVoiceState } from '@/next/features/voice-live/api';
import type { NativeEvents } from '@/next/lib/native/schema.gen';
import { useDesktopControl, wakeDesktop, voiceChoices } from './desktop-control';

const state = vi.hoisted(() => ({
  listeners: new Map<string, (event: unknown) => void>(),
  detached: false,
  dictation: true,
  call: vi.fn(),
  ask: vi.fn(),
  send: vi.fn(),
  sendControl: vi.fn(),
  runDirect: vi.fn(),
  stopDirect: vi.fn(),
  warmDirect: vi.fn(),
  save: vi.fn(),
  welcome: vi.fn(),
  wake: vi.fn(),
  busy: false,
  record: vi.fn(),
  finish: vi.fn(),
  cancel: vi.fn(),
  discard: vi.fn(),
}));
vi.mock('./desktop-dictation', async (original) => ({
  ...(await original<typeof import('./desktop-dictation')>()),
  desktopDictation: (
    requestId: string,
    machine: string,
    current: () => boolean,
    _call: unknown,
    settled: () => void,
  ) => ({
    requestId,
    start: () => state.record(machine, current()),
    finish: state.finish,
    cancel: () => {
      state.cancel();
      settled();
    },
    discard: () => {
      state.discard();
      settled();
    },
  }),
}));
vi.mock('@/next/lib/native/native', () => {
  const native = {
    has: (name: string) => {
      if (name === 'desktop.detached') return state.detached;
      if (name === 'desktop.dictation') return state.dictation;
      return true;
    },
    call: state.call,
    on: (name: string, fn: (event: unknown) => void) => {
      state.listeners.set(name, fn);
      return () => state.listeners.delete(name);
    },
  };
  return { nativeShell: async () => native, nativeShellNow: () => native };
});
vi.mock('./desktop-commands', () => ({
  linkControl: vi.fn(),
  needChat: 'Сначала откройте нужный чат.',
  controlOrigin: vi.fn(),
  desktopWords: async () => null,
  sendControlText: state.send,
}));
vi.mock('./control-chat', () => ({
  sendToControlChat: state.sendControl,
}));
vi.mock('./direct-computer', () => ({
  runDirectComputer: state.runDirect,
  stopDirectComputer: state.stopDirect,
  warmDirectComputer: state.warmDirect,
  abortDirectPoll: vi.fn(),
}));
vi.mock('@/next/features/voice-live/assistant-call', () => ({ askAssistant: state.ask }));
vi.mock('@/next/features/voice-live/api', () => ({
  loadVoiceState: async () => ({
    hasKey: true,
    hasGeminiKey: true,
    signedIn: true,
    route: 'key',
    subscription: false,
    voice: 'echo',
  }),
  saveVoiceSettings: state.save,
  settingsOf: (s: IVoiceState) => ({ voice: s.voice }),
}));
vi.mock('@/next/features/voice-live/field', () => ({
  voiceNow: () => (state.busy ? { floor: 'listening' } : null),
  markWakeStart: state.wake,
  setVoiceExpanded: vi.fn(),
  observeVoiceControl: (f: (s: unknown) => void) => {
    f({ wake: false, floor: '', reply: '' });
    return () => {};
  },
}));
const chat: Pick<Conversation, 'id' | 'machineId' | 'title' | 'lastTurn'> = {
  id: 'tab-chat',
  machineId: 'machine',
  title: 'План',
  lastTurn: null,
};
const render = () => renderHook(() => useDesktopControl({ chat, home: 'machine' }));
const emit = (event: NativeEvents['desktop.control']) => state.listeners.get('desktop.control')?.(event);
const emitDictation = (event: NativeEvents['desktop.dictation']) =>
  state.listeners.get('desktop.dictation')?.(event);
beforeEach(() => {
  state.busy = false;
  state.detached = false;
  state.dictation = true;
  state.call.mockResolvedValue({ active: true, systemWake: true });
  state.send.mockReturnValue(true);
  state.sendControl.mockResolvedValue({ chat: 'tab-control', created: false });
  state.runDirect.mockResolvedValue({
    ok: true,
    steered: false,
    task: { id: 'lt_1', device: 'dv_1', goal: 'test', state: 'running' },
  });
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  state.listeners.clear();
});
it('does not open a standby microphone in system mode, but a shortcut starts a timed call', async () => {
  const { result } = render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  expect(result.current).toBe(false);
  expect(state.ask).not.toHaveBeenCalled();
  emit({ action: 'shortcut' });
  expect(state.ask).toHaveBeenCalledWith('machine', 'tab-chat');
  expect(state.wake).toHaveBeenCalledTimes(1);
  act(() => state.listeners.get('desktop.state')?.({ systemWake: false, controlActive: true }));
  expect(result.current).toBe(true);
  act(() => state.listeners.get('desktop.state')?.({ systemWake: false, controlActive: false }));
  expect(result.current).toBe(false);
});
it('does not start a delayed local wake after the user locked the desktop or switched mode', async () => {
  render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  act(() => state.listeners.get('desktop.state')?.({ systemWake: false, controlActive: true }));
  let release!: (v: boolean) => void;
  state.call.mockReturnValueOnce(
    new Promise<boolean>((resolve) => {
      release = resolve;
    }),
  );
  expect(wakeDesktop()).toBe(true);
  await act(async () => {
    state.listeners.get('desktop.state')?.({ systemWake: true, controlActive: false });
    release(true);
  });
  expect(state.ask).not.toHaveBeenCalled();
  act(() => state.listeners.get('desktop.state')?.({ systemWake: false, controlActive: true }));
  state.call.mockResolvedValueOnce(false);
  await act(async () => {
    wakeDesktop();
  });
  expect(state.ask).not.toHaveBeenCalled();
});

it('prevents a second ear in a detached window', async () => {
  state.detached = true;
  const { result } = render();
  await act(async () => {
    await Promise.resolve();
  });
  expect(result.current).toBe(false);
  expect(wakeDesktop()).toBe(false);
  expect(state.listeners.has('desktop.dictation')).toBe(false);
  expect(state.listeners.size).toBe(0);
});
it('only saves the explicit provider choice and passes no key material to the panel', async () => {
  state.save.mockResolvedValue({
    provider: 'gemini',
    route: 'gemini',
    hasGeminiKey: true,
    hasKey: true,
    signedIn: true,
  });
  render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  emit({ action: 'inspect' });
  await waitFor(() =>
    expect(state.call).toHaveBeenCalledWith(
      'desktop.call',
      expect.objectContaining({
        args: { provider: { route: 'key', key: true, gemini: true, subscription: true } },
      }),
    ),
  );
  expect(state.save).not.toHaveBeenCalled();
  emit({ action: 'provider', provider: 'gemini', chat: 'tab-chat' });
  await waitFor(() =>
    expect(state.save).toHaveBeenCalledWith('machine', {
      provider: 'gemini',
      subscription: false,
      voice: 'echo',
    }),
  );
  expect(
    voiceChoices({
      signedIn: true,
      hasKey: false,
      hasGeminiKey: false,
      route: 'subscription',
      about: 'not shared',
    } as IVoiceState),
  ).toEqual({ route: 'subscription', subscription: true, key: false, gemini: false });
});
it('does not submit a draft to a different chat', async () => {
  state.send.mockReturnValue(true);
  render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  emit({ action: 'text', chat: 'other', machine: 'machine', text: 'Send this' });
  await act(async () => {
    await Promise.resolve();
  });
  expect(state.send).not.toHaveBeenCalled();
  emit({ action: 'text', chat: 'tab-chat', machine: 'machine', text: 'Send this' });
  await waitFor(() => expect(state.send).toHaveBeenCalledTimes(1));
});

const phrase = {
  id: 'aaaaabcd-8000-4000-8000-00000000abcd',
  chat: chat.id,
  machine: chat.machineId,
  route: 'gemini',
};
const armed = { controlActive: true, systemWake: false, phrase };
const sample = () => ({ consent: phrase.id, sampleRate: 16000, samples: new Float32Array(4000).fill(0.5) });
it('checks consent again before taking the command, never sends audio through IPC and allows one take', async () => {
  const onConsent = vi.fn();
  renderHook(() => useDesktopControl({ chat, home: 'machine', onConsent }));
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  act(() => state.listeners.get('desktop.state')?.(armed));
  expect(onConsent).toHaveBeenLastCalledWith(phrase.id);
  state.call.mockResolvedValue(true);
  const audio = sample();
  await act(async () => {
    wakeDesktop(audio);
  });
  expect(state.ask).toHaveBeenCalledOnce();
  const clip = state.ask.mock.calls[0]![2];
  expect(clip.route).toBe('gemini');
  const first = clip.take();
  expect(await clip.take()).toBeNull();
  expect(await first).toBe(audio.samples);
  expect(state.call).toHaveBeenCalledWith('desktop.call', {
    op: 'control.phrase',
    args: {
      phrase: phrase.id,
      chat: chat.id,
      machine: chat.machineId,
      route: 'gemini',
    },
  });
  expect(JSON.stringify(state.call.mock.calls)).not.toContain('samples');
  clip.cancel();
  expect(audio.samples.every((x) => x === 0)).toBe(true);
});
it('cancels a late take on lock even after returning to the same conversation', async () => {
  render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  act(() => state.listeners.get('desktop.state')?.(armed));
  state.call.mockResolvedValue(true);
  const audio = sample();
  await act(async () => {
    wakeDesktop(audio);
  });
  const clip = state.ask.mock.calls[0]![2];
  let release!: (ok: boolean) => void;
  state.call.mockReturnValueOnce(
    new Promise<boolean>((resolve) => {
      release = resolve;
    }),
  );
  const take = clip.take();
  act(() => {
    state.listeners.get('desktop.state')?.({ controlActive: false, systemWake: false });
    state.listeners.get('desktop.state')?.(armed);
  });
  release(true);
  expect(await take).toBeNull();
  expect(clip.signal.aborted).toBe(true);
  expect(audio.samples.every((x) => x === 0)).toBe(true);
});
it('rejects a stale grant and denies an unconfirmed wake without starting a call', async () => {
  render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  act(() => state.listeners.get('desktop.state')?.(armed));
  const stale = sample(),
    valid = sample();
  stale.consent = 'old';
  state.call.mockResolvedValue(false);
  await act(async () => {
    wakeDesktop(stale);
    wakeDesktop(valid);
  });
  expect(state.ask).not.toHaveBeenCalled();
  expect(stale.samples.every((x) => x === 0)).toBe(true);
  expect(valid.samples.every((x) => x === 0)).toBe(true);
});

it('hands the compact assistant controls to the visible panel on this account only', async () => {
  const onPanel = vi.fn();
  renderHook(() => useDesktopControl({ chat, home: 'machine', onPanel }));
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  act(() => state.listeners.get('desktop.state')?.({ controlActive: true, controlPanel: true }));
  expect(onPanel).toHaveBeenLastCalledWith(true);
  act(() => state.listeners.get('desktop.state')?.({ controlActive: false, controlPanel: true }));
  expect(onPanel).toHaveBeenLastCalledWith(false);
  act(() => state.listeners.get('desktop.state')?.({ controlActive: true }));
  expect(onPanel).toHaveBeenLastCalledWith(false);
});

const dictate: NativeEvents['desktop.dictation'] = {
  action: 'dictation',
  phase: 'start',
  requestId: 'draft-1',
  chat: chat.id,
  machine: chat.machineId,
};

it('keeps desktop controls on older shells without subscribing to dictation', async () => {
  state.dictation = false;
  render();
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  expect(state.listeners.has('desktop.dictation')).toBe(false);
  act(() => state.listeners.get('desktop.control')?.(dictate));
  expect(state.record).not.toHaveBeenCalled();
});

it('ignores malformed dictation events and dictation on the legacy channel', async () => {
  render();
  await waitFor(() => expect(state.listeners.has('desktop.dictation')).toBe(true));
  act(() => {
    state.listeners.get('desktop.dictation')?.({ ...dictate, requestId: '' });
    state.listeners.get('desktop.control')?.(dictate);
  });
  expect(state.record).not.toHaveBeenCalled();
});

it('pauses local wake for dictation, fences duplicate events and resumes after cancel', async () => {
  const { result } = render();
  await waitFor(() => expect(state.listeners.has('desktop.dictation')).toBe(true));
  act(() => state.listeners.get('desktop.state')?.(armed));
  expect(result.current).toBe(true);
  act(() => {
    emitDictation(dictate);
    emitDictation(dictate);
  });
  expect(result.current).toBe(false);
  expect(state.record).toHaveBeenCalledExactlyOnceWith('machine', true);
  await act(async () => {
    wakeDesktop();
    emitDictation({ ...dictate, phase: 'finish', requestId: 'wrong' });
  });
  expect(state.finish).not.toHaveBeenCalled();
  act(() => emitDictation({ ...dictate, phase: 'finish' }));
  expect(state.finish).toHaveBeenCalledOnce();
  act(() => emitDictation({ ...dictate, phase: 'cancel' }));
  expect(result.current).toBe(true);
  expect(state.discard).toHaveBeenCalledOnce();
  act(() => emitDictation(dictate));
  expect(state.record).toHaveBeenCalledOnce();
  expect(state.ask).not.toHaveBeenCalled();
  expect(state.send).not.toHaveBeenCalled();
});

it('dictates on home without a chat, including in system wake mode', async () => {
  renderHook(() => useDesktopControl({ home: 'personal', chat: null }));
  await waitFor(() => expect(state.listeners.has('desktop.dictation')).toBe(true));
  act(() => emitDictation({ ...dictate, chat: null, machine: null }));
  expect(state.record).toHaveBeenCalledExactlyOnceWith('personal', true);
});

it.each(['lock', 'panel', 'stop', 'switch', 'offline'])('cancels the island request on %s', async (why) => {
  const { rerender } = renderHook((home: string) => useDesktopControl({ home, chat }), {
    initialProps: 'machine',
  });
  await waitFor(() => expect(state.listeners.has('desktop.dictation')).toBe(true));
  act(() => emitDictation(dictate));
  act(() => {
    if (why === 'switch') rerender('another');
    if (why === 'stop') emit({ action: 'stop' });
    if (why === 'lock') state.listeners.get('desktop.state')?.({ controlActive: false });
    if (why === 'panel') state.listeners.get('desktop.state')?.({ controlPanel: false });
    if (why === 'offline') window.dispatchEvent(new Event('offline'));
    if (why !== 'switch') emitDictation({ ...dictate, phase: 'finish' });
  });
  expect(state.cancel).toHaveBeenCalledOnce();
  expect(state.finish).not.toHaveBeenCalled();
  expect(state.send).not.toHaveBeenCalled();
});

it('rejects a stale target, a live voice and an inactive account before opening the mic', async () => {
  render();
  await waitFor(() => expect(state.listeners.has('desktop.dictation')).toBe(true));
  act(() => {
    emitDictation({ ...dictate, chat: 'other' });
    state.busy = true;
    emitDictation({ ...dictate, requestId: 'busy' });
    state.busy = false;
    state.listeners.get('desktop.state')?.({ controlActive: false });
    emitDictation({ ...dictate, requestId: 'inactive' });
  });
  expect(state.record).not.toHaveBeenCalled();
  expect(state.ask).not.toHaveBeenCalled();
  expect(state.send).not.toHaveBeenCalled();
  expect(state.call).toHaveBeenCalledWith('desktop.call', {
    op: 'control.dictation',
    args: { requestId: 'busy', phase: 'error' },
  });
});

it('routes global commands directly to the chat-free live session without creating a chat', async () => {
  renderHook(() => useDesktopControl({ chat: null, home: 'machine' }));
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  await act(async () => {
    emit({ action: 'text', chat: null, machine: null, text: 'В Time найди Рому и напиши привет' });
  });
  expect(state.runDirect).toHaveBeenCalledWith(
    'machine',
    expect.objectContaining({ text: 'В Time найди Рому и напиши привет' }),
  );
  expect(state.sendControl).not.toHaveBeenCalled();
  expect(state.ask).not.toHaveBeenCalled();
});

it('falls back to «Управление» chat only when an older runtime rejects the direct live endpoint', async () => {
  state.runDirect.mockResolvedValueOnce({ ok: false, unsupported: true, message: '404' });
  renderHook(() => useDesktopControl({ chat: null, home: 'machine' }));
  await waitFor(() => expect(state.listeners.has('desktop.control')).toBe(true));
  await act(async () => {
    emit({ action: 'text', chat: null, machine: null, text: 'Открой музыку' });
  });
  expect(state.sendControl).toHaveBeenCalledWith('Открой музыку', 'machine');
  expect(state.call).toHaveBeenCalledWith('desktop.call', {
    op: 'control.context',
    args: { notice: 'Отправлено в «Управление»' },
  });
});

it('keeps global dictation alive when the open chat changes in the main window', async () => {
  const { rerender } = renderHook(
    ({ currentChat }: { currentChat: typeof chat | null }) =>
      useDesktopControl({ chat: currentChat, home: 'machine' }),
    { initialProps: { currentChat: chat as typeof chat | null } },
  );
  await waitFor(() => expect(state.listeners.has('desktop.dictation')).toBe(true));
  act(() => emitDictation({ ...dictate, chat: null, machine: null }));
  expect(state.record).toHaveBeenCalledExactlyOnceWith('machine', true);
  act(() => rerender({ currentChat: { ...chat, id: 'tab-other', title: 'Другой' } }));
  expect(state.cancel).not.toHaveBeenCalled();
  act(() => emitDictation({ ...dictate, chat: null, machine: null, phase: 'finish' }));
  expect(state.finish).toHaveBeenCalledOnce();
});
