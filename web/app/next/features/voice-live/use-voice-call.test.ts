// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { RuntimeError } from '@/next/core/net/runtime-json';
import {
  callAudioSocket,
  followCall,
  hangCall,
  loadVoiceState,
  sayInCall,
  startCall,
  VOICE_MODE,
  VOICE_ROUTE,
  type IVoiceState,
} from '@/next/features/voice-live/api';
import { preferMachine, prefersMachine } from '@/next/features/voice-live/machine-sound';
import {
  CALL,
  PROMISE_WAIT_MS,
  useVoiceCall,
  VIA,
  VOICE_FAIL,
} from '@/next/features/voice-live/use-voice-call';
import type { MachineId } from '@/next/protocol/v2';

vi.mock('@/next/core/journal', () => ({ journal: vi.fn() }));
vi.mock('@/next/stores/voice', () => ({ voicePrefs: () => ({ deviceId: '' }) }));
vi.mock('@/next/features/voice-live/api', async (orig) => ({
  ...(await orig<typeof import('@/next/features/voice-live/api')>()),
  loadVoiceState: vi.fn(),
  startCall: vi.fn(),
  hangCall: vi.fn(),
  followCall: vi.fn(),
  callAudioSocket: vi.fn(),
  sayInCall: vi.fn(),
}));

const machine = 'm1' as MachineId;
const state = { route: VOICE_ROUTE.gemini, relay: true, barge: true };
const answer = { ...state, id: 'call', model: 'live', sdp: '' };
const url = 'wss://example.com/calls/call/audio';

class Socket extends EventTarget {
  static OPEN = 1;
  static all: Socket[] = [];
  readyState = Socket.OPEN;
  bufferedAmount = 0;
  binaryType = '';
  send = vi.fn<(data: ArrayBuffer) => void>();
  close = vi.fn();
  constructor(readonly url: string) {
    super();
    Socket.all.push(this);
  }
  receive(data: string | ArrayBuffer) {
    this.dispatchEvent(new MessageEvent('message', { data }));
  }
  connected() {
    this.receive('{"type":"relay.state","state":"connected"}');
  }
}

const node = () => ({ connect: (dest: unknown) => dest, disconnect: vi.fn() });
const source = () => ({ ...node(), start: vi.fn(), stop: vi.fn() });

/** Exercise the real relay and hook, replacing only the browser devices, socket and control API. */
const mount = (audioWorklet?: { addModule: () => Promise<void> }) => {
  const mic = { enabled: true, stop: vi.fn() };
  const output = { stop: vi.fn() };
  const stream = { getTracks: () => [mic], getAudioTracks: () => [mic] };
  const getUserMedia = vi.fn(async () => stream);
  const audio = { muted: false, play: vi.fn(async () => undefined) };
  const closeContext = vi.fn();
  const sources: ReturnType<typeof source>[] = [];
  const buffers: { channels: number; rate: number; samples: Float32Array }[] = [];
  const tap = {
    ...node(),
    onaudioprocess: null as null | ((e: { inputBuffer: { getChannelData: () => Float32Array } }) => void),
  };
  const input = (samples: Float32Array) =>
    tap.onaudioprocess?.({ inputBuffer: { getChannelData: () => samples } });
  class Context {
    audioWorklet = audioWorklet;
    currentTime = 10;
    close = closeContext;
    createMediaStreamSource = node;
    createAnalyser = () => ({ getFloatTimeDomainData: (buf: Float32Array) => buf.fill(0.1) });
    createGain = () => ({ ...node(), gain: { value: 1 } });
    createMediaStreamDestination = () => ({ stream: { getTracks: () => [output] } });
    createScriptProcessor = () => tap;
    createBufferSource() {
      const next = source();
      sources.push(next);
      return next;
    }
    createBuffer(channels: number, length: number, rate: number) {
      return {
        duration: length / rate,
        copyToChannel: (samples: Float32Array) => buffers.push({ channels, rate, samples }),
      };
    }
  }
  vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
  vi.stubGlobal('AudioContext', Context);
  vi.stubGlobal(
    'Audio',
    class {
      constructor() {
        return audio;
      }
    },
  );
  const onTask = vi.fn();
  const onEnd = vi.fn();
  const { result, unmount } = renderHook(() =>
    useVoiceCall({ machine, mode: VOICE_MODE.agent, model: '', voice: '', context: () => '', onTask, onEnd }),
  );
  return {
    result,
    unmount,
    onTask,
    onEnd,
    mic,
    output,
    input,
    audio,
    sources,
    buffers,
    closeContext,
    getUserMedia,
    stream,
  };
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal(
    'requestAnimationFrame',
    vi.fn(() => 1),
  );
  vi.stubGlobal('cancelAnimationFrame', vi.fn());
  vi.stubGlobal('RTCPeerConnection', vi.fn());
  vi.stubGlobal('WebSocket', Socket);
  for (const codec of ['AudioEncoder', 'AudioDecoder', 'AudioData', 'EncodedAudioChunk'])
    vi.stubGlobal(codec, undefined);
  Socket.all = [];
  vi.mocked(loadVoiceState).mockResolvedValue(state as IVoiceState);
  vi.mocked(startCall).mockResolvedValue(answer);
  vi.mocked(callAudioSocket).mockReturnValue(url);
  vi.mocked(followCall).mockReturnValue(vi.fn());
  vi.mocked(hangCall).mockResolvedValue({ ok: true });
  vi.mocked(sayInCall).mockResolvedValue({ ok: true });
});

afterEach(() => {
  cleanup();
  preferMachine(false);
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.resetAllMocks();
});

describe('Gemini Live audio', () => {
  it('forces the PCM socket without WebRTC or WebCodecs, and silences buffered microphone data on mute', async () => {
    const { result, input, mic } = mount();
    await act(() => result.current.start('live', VIA.direct, 'voice', state));
    expect(loadVoiceState).not.toHaveBeenCalled();
    expect(RTCPeerConnection).not.toHaveBeenCalled();
    expect(startCall).toHaveBeenCalledWith(
      machine,
      expect.objectContaining({
        provider: 'gemini',
        sdp: '',
        relay: true,
        voice: 'voice',
        model: 'live',
      }),
    );
    const [ws] = Socket.all;
    expect(ws.url).toBe(url);
    expect(ws.binaryType).toBe('arraybuffer');
    expect(result.current.call).toBe(CALL.connecting);
    input(new Float32Array(960));
    expect(ws.send).not.toHaveBeenCalled();
    act(() => ws.connected());
    expect(result.current.call).toBe(CALL.live);

    const frame = new Float32Array(960);
    frame.set([-1, -1, -1, 1, 1, 1, 0.5, 0.5, 0.5, -0.5, -0.5, -0.5]);
    input(frame.subarray(0, 128));
    expect(ws.send).not.toHaveBeenCalled();
    input(frame.subarray(128));
    const sent = ws.send.mock.calls[0][0];
    expect(sent.byteLength).toBe(320 * 2);
    expect([...new Uint8Array(sent, 0, 8)]).toEqual([0, 128, 255, 127, 0, 64, 0, 192]);
    input(frame.subarray(0, 128));
    act(() => {
      result.current.toggleMute();
      expect(mic.enabled).toBe(false);
      input(frame.subarray(128));
    });
    expect(new Uint8Array(ws.send.mock.calls[1][0]).every((x) => x === 0)).toBe(true);
    act(() => result.current.toggleMute());
    expect(mic.enabled).toBe(true);
    input(frame);
    expect(ws.send.mock.calls[2][0]).toEqual(sent);
  });

  it('schedules every 24 kHz chunk, clears all sources on interruption and immediately lets the new reply through', async () => {
    const { result, unmount, audio, sources, buffers, output, mic, closeContext } = mount();
    await act(() => result.current.start());
    expect(loadVoiceState).toHaveBeenCalledWith(machine);
    const [ws] = Socket.all;
    const chunk = new ArrayBuffer(24_000 * 2);
    new Uint8Array(chunk).set([0, 128, 0, 64]);
    act(() => {
      ws.connected();
      ws.receive(chunk);
      ws.receive(chunk);
      ws.receive(chunk);
    });
    expect(buffers).toHaveLength(3);
    expect(buffers[0]).toMatchObject({ channels: 1, rate: 24_000 });
    expect([...buffers[0].samples.slice(0, 2)]).toEqual([-1, 0.5]);
    expect(sources.map((s) => s.start.mock.calls[0][0])).toEqual([10.08, 11.08, 12.08]);
    act(() => ws.receive('{"type":"relay.interrupted"}'));
    for (const src of sources) expect(src.stop).toHaveBeenCalledOnce();
    expect(audio.muted).toBe(true);
    expect(result.current.interrupted).toBe(true);
    act(() => ws.receive(chunk));
    expect(sources[3].start).toHaveBeenCalledWith(10.08);
    expect(audio.muted).toBe(false);
    expect(result.current.interrupted).toBe(false);
    act(() => {
      result.current.hold(true);
      ws.receive('{"type":"relay.interrupted"}');
      ws.receive(chunk);
    });
    expect(audio.muted).toBe(true);
    expect(sources[3].stop).toHaveBeenCalledOnce();
    expect(sources).toHaveLength(4);
    act(() => result.current.hold(false));
    act(() => ws.receive(chunk));
    expect(audio.muted).toBe(false);
    expect(ws.send).not.toHaveBeenCalled();

    unmount();
    ws.receive(chunk);
    expect(sources).toHaveLength(5);
    expect(sources[4].stop).toHaveBeenCalledOnce();
    expect(ws.close).toHaveBeenCalledOnce();
    expect(mic.stop).toHaveBeenCalledOnce();
    expect(output.stop).toHaveBeenCalledOnce();
    expect(closeContext).toHaveBeenCalledTimes(2);
    expect(hangCall).toHaveBeenCalledWith(machine, answer.id);
  });

  it('waits for the task event even when the voice promises work and the handoff is late', async () => {
    const { result, onTask } = mount();
    await act(() => result.current.start());
    const event = vi.mocked(followCall).mock.calls[0][2];
    act(() => {
      Socket.all[0].connected();
      event({ seq: 1, type: 'ready' });
      event({ seq: 2, type: 'turn', role: 'user', text: 'Поменяй заголовок' });
      event({ seq: 3, type: 'turn', role: 'assistant', text: 'Сейчас сделаю.' });
      vi.advanceTimersByTime(PROMISE_WAIT_MS + 1);
    });
    expect(sayInCall).toHaveBeenCalledOnce();
    expect(onTask).not.toHaveBeenCalled();
    act(() => event({ seq: 4, type: 'task', id: 'task1', text: 'Edit title' }));
    expect(onTask).toHaveBeenCalledOnce();
    expect(onTask.mock.calls[0][0]).toEqual({ id: 'task1', text: 'Edit title', said: 'Поменяй заголовок' });
  });

  it.each([true, false])('honours barge=%s without sending OpenAI cancel messages', async (barge) => {
    const { result, audio } = mount();
    await act(() => result.current.start('', undefined, '', { ...state, barge }));
    const [ws] = Socket.all;
    const tick = vi.mocked(requestAnimationFrame).mock.calls[0][0];
    act(() => {
      ws.connected();
      tick(performance.now());
      vi.advanceTimersByTime(200);
      tick(performance.now());
    });
    expect(result.current.interrupted).toBe(barge);
    expect(audio.muted).toBe(barge);
    expect(ws.send).not.toHaveBeenCalled();
  });

  it('still uses remembered Opus and the promise fallback for OpenAI', async () => {
    preferMachine(true);
    const configure = vi.fn();
    const close = vi.fn();
    class Codec {
      state = 'configured';
      configure = configure;
      close = close;
    }
    vi.stubGlobal('AudioEncoder', Codec);
    vi.stubGlobal('AudioDecoder', Codec);
    vi.stubGlobal('AudioData', vi.fn());
    vi.mocked(startCall).mockResolvedValueOnce({ ...answer, route: VOICE_ROUTE.key });
    const { result, onTask } = mount();
    await act(() => result.current.start('', undefined, '', { ...state, route: VOICE_ROUTE.key }));
    expect(startCall).toHaveBeenCalledWith(
      machine,
      expect.objectContaining({ provider: 'key', relay: true }),
    );
    expect(configure).toHaveBeenCalledTimes(2);
    expect(configure).toHaveBeenCalledWith(expect.objectContaining({ codec: 'opus', sampleRate: 48_000 }));
    const event = vi.mocked(followCall).mock.calls[0][2];
    act(() => {
      Socket.all[0].connected();
      event({ seq: 1, type: 'turn', role: 'user', text: 'Проверь текст' });
      event({ seq: 2, type: 'turn', role: 'assistant', text: 'Проверю.' });
      vi.advanceTimersByTime(PROMISE_WAIT_MS + 1);
    });
    expect(onTask).toHaveBeenCalledOnce();
    act(() => result.current.stop());
    expect(close).toHaveBeenCalledTimes(2);
    expect(prefersMachine()).toBe(true);
  });

  it.each([
    ['voice_gemini_key', VOICE_FAIL.geminiKey],
    ['voice_gemini_quota', VOICE_FAIL.geminiQuota],
    ['voice_gemini_failed', VOICE_FAIL.geminiFailed],
    ['voice_provider_changed', VOICE_FAIL.providerChanged],
    ['voice_bad_request', VOICE_FAIL.broken],
  ])('maps %s without falling back or changing the OpenAI transport preference', async (code, fail) => {
    preferMachine(true);
    vi.mocked(startCall).mockRejectedValueOnce(new RuntimeError(code, { error: code }));
    const { result, mic } = mount();
    await act(() => result.current.start());
    expect(result.current.call).toBe(CALL.failed);
    expect(result.current.fail).toBe(fail);
    expect(mic.stop).toHaveBeenCalledOnce();
    expect(startCall).toHaveBeenCalledOnce();
    expect(prefersMachine()).toBe(true);
  });

  it('preserves the terminal SSE error if the audio socket closes first', async () => {
    const { result, onEnd } = mount();
    await act(() => result.current.start());
    const event = vi.mocked(followCall).mock.calls[0][2];
    act(() => {
      Socket.all[0].connected();
      Socket.all[0].dispatchEvent(new Event('close'));
      event({ seq: 1, type: 'error', message: 'voice_gemini_quota' });
      event({ seq: 2, type: 'ended' });
      vi.advanceTimersByTime(1000);
    });
    expect(result.current.fail).toBe(VOICE_FAIL.geminiQuota);
    expect(result.current.call).toBe(CALL.failed);
    expect(onEnd).toHaveBeenCalledOnce();
  });

  it('never sends PCM to a machine returning an OpenAI relay', async () => {
    vi.mocked(startCall).mockResolvedValueOnce({ ...answer, route: VOICE_ROUTE.subscription });
    const { result } = mount();
    await act(() => result.current.start());
    expect(result.current.fail).toBe(VOICE_FAIL.providerChanged);
    expect(Socket.all).toHaveLength(0);
    expect(hangCall).toHaveBeenCalledWith(machine, answer.id);
  });

  it('releases a late microphone after a stop during the permission prompt', async () => {
    const { result, mic, getUserMedia, stream } = mount();
    let grant!: (value: typeof stream) => void;
    getUserMedia.mockReturnValueOnce(
      new Promise<typeof stream>((resolve) => {
        grant = resolve;
      }),
    );
    await act(async () => {
      const pending = result.current.start('', undefined, '', state);
      result.current.stop();
      grant(stream);
      await pending;
    });
    expect(mic.stop).toHaveBeenCalledOnce();
    expect(startCall).not.toHaveBeenCalled();
    expect(result.current.call).toBe(CALL.ended);
  });

  it('closes the socket immediately and releases a late worklet after unmount', async () => {
    let loaded!: () => void;
    const pending = new Promise<void>((resolve) => {
      loaded = resolve;
    });
    const port = { close: vi.fn(), onmessage: null };
    vi.stubGlobal('URL', { createObjectURL: () => 'blob:tap', revokeObjectURL: vi.fn() });
    vi.stubGlobal(
      'AudioWorkletNode',
      class {
        port = port;
        connect = vi.fn();
        disconnect = vi.fn();
      },
    );
    const { result, unmount, closeContext } = mount({ addModule: () => pending });
    await act(() => result.current.start());
    unmount();
    expect(Socket.all[0].close).toHaveBeenCalledOnce();
    expect(closeContext).toHaveBeenCalledTimes(2);
    await act(async () => loaded());
    expect(port.onmessage).toBeNull();
    expect(port.close).toHaveBeenCalledOnce();
  });
});
