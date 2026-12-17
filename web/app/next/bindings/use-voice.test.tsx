// @vitest-environment jsdom
// A field that goes while its recording is being recognized (another chat is opened, a note is attached).
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useVoice } from '@/next/bindings/use-voice';
import type { IDictationEvents } from '@/next/features/composer/voice-socket';
import { connectionStore } from '@/next/stores/connection';
import type { MachineId } from '@/next/protocol/v2';

let events: IDictationEvents;
vi.mock('@/next/features/composer/voice-socket', () => ({
  openDictation: (_m: unknown, _l: unknown, _s: unknown, on: IDictationEvents) => {
    events = on;
    return { ready: true, send: () => {}, stop: () => {}, abort: () => {} };
  },
}));
vi.mock('@/next/stores/machines', async (original) => ({
  ...(await original<object>()),
  hasFeature: () => true,
}));

const M = 'm1' as MachineId;

beforeEach(() => {
  class Recorder {
    static isTypeSupported = () => true;
    state = 'recording';
    mimeType = 'audio/webm';
    onstop: (() => void) | null = null;
    ondataavailable = null;
    start() {}
    stop() {
      this.state = 'inactive';
      this.onstop?.();
    }
  }
  vi.stubGlobal('MediaRecorder', Recorder);
  vi.stubGlobal('navigator', {
    ...navigator,
    mediaDevices: { getUserMedia: () => Promise.resolve({ getTracks: () => [{ stop: () => {} }] }) },
  });
  connectionStore.set(M, { k: 'live' } as never);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const field = async () => {
  let text = '';
  const onEnd = vi.fn();
  const hook = renderHook(() =>
    useVoice(
      M,
      text,
      (v) => {
        text = v;
      },
      () => text,
      null,
      onEnd,
    ),
  );
  await act(async () => hook.result.current.onMic?.());
  return { hook, onEnd, text: () => text };
};

it('runs what was asked once the words are in, after the field is gone', async () => {
  const { hook, onEnd, text } = await field();
  const sent = vi.fn(() => expect(text()).toBe('look at the logs'));
  hook.result.current.onceSaid(sent);
  hook.unmount();
  events.onPartial('look at');
  expect(sent).not.toHaveBeenCalled();
  events.onFinal('look at the logs');
  expect(sent).toHaveBeenCalledTimes(1);
  expect(onEnd).toHaveBeenCalledWith(false);
  expect(hook.result.current.isOn()).toBe(false);
});

it('sends nothing where nothing was recognized', async () => {
  const { hook, onEnd } = await field();
  const sent = vi.fn();
  hook.result.current.onceSaid(sent);
  hook.unmount();
  events.onFailure({ message: 'no', unavailable: false });
  expect(sent).not.toHaveBeenCalled();
  expect(onEnd).toHaveBeenCalledWith(true);
});
