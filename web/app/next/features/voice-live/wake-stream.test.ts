import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';
import { dropModel, listenForWake } from './wake';

const createModel = vi.hoisted(() => vi.fn());
vi.mock('vosk-browser', () => ({ createModel }));
vi.mock('@/next/core/net/machine', () => ({ platformPath: (p: string) => p, runtimePath: (p: string) => p }));
const machine = 'm1' as MachineId;
const get = vi.fn();
const onWake = vi.fn();
const error = vi.fn();
const remove = vi.fn();
const close = vi.fn();
const finalize = vi.fn();
const accept = vi.fn();
let partial: (text: string) => void;
let wake: () => void;
const model = {
  terminate: vi.fn(),
  KaldiRecognizer: class {
    on(_event: string, callback: (data: unknown) => void) {
      if (_event === 'partialresult') partial = (text) => callback({ result: { partial: text } });
      else wake = () => callback({ result: { text: 'привет хар несли' } });
    }
    setWords = vi.fn();
    retrieveFinalResult = finalize;
    acceptWaveformFloat = accept;
    remove = remove;
  },
};
function microphone() {
  const track = Object.assign(new EventTarget(), { stop: vi.fn() });
  return { track, stream: { getAudioTracks: () => [track], getTracks: () => [track] } };
}
function processor() {
  let push!: (data: unknown) => void;
  vi.stubGlobal(
    'MediaStreamTrackProcessor',
    class {
      readable = new ReadableStream({
        start(controller) {
          push = (v) => controller.enqueue(v);
        },
      });
    },
  );
  return (duration = 4, level = 0) =>
    push({
      sampleRate: 16000,
      numberOfFrames: duration,
      copyTo: (samples: Float32Array) => samples.fill(level),
      close,
    });
}
beforeEach(() => {
  vi.clearAllMocks();
  get.mockReset();
  createModel.mockResolvedValue(model);
  vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: get } });
});
afterEach(() => {
  dropModel();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});
it('does not request a microphone after a cancelled model load', async () => {
  let ready!: (value: typeof model) => void;
  createModel.mockReturnValueOnce(
    new Promise((resolve) => {
      ready = resolve;
    }),
  );
  const controller = new AbortController();
  const task = listenForWake(machine, onWake, controller.signal);
  await vi.waitFor(() => expect(createModel).toHaveBeenCalledOnce());
  controller.abort();
  ready(model);
  await expect(task).rejects.toMatchObject({ name: 'AbortError' });
  expect(get).not.toHaveBeenCalled();
});
it('closes a permission accepted after changing to system wake', async () => {
  const { track, stream } = microphone();
  let give!: (value: typeof stream) => void;
  get.mockReturnValueOnce(
    new Promise((resolve) => {
      give = resolve;
    }),
  );
  const controller = new AbortController();
  const task = listenForWake(machine, onWake, controller.signal);
  await vi.waitFor(() => expect(get).toHaveBeenCalledOnce());
  controller.abort();
  give(stream);
  await expect(task).rejects.toMatchObject({ name: 'AbortError' });
  expect(track.stop).toHaveBeenCalledOnce();
});
it('hears the first phrase without a three second delay and ignores stale callbacks', async () => {
  const { track, stream } = microphone();
  get.mockResolvedValueOnce(stream);
  const push = processor();
  const controller = new AbortController();
  const stop = await listenForWake(machine, onWake, controller.signal);
  push();
  await vi.waitFor(() => expect(close).toHaveBeenCalledOnce());
  const clock = vi.spyOn(performance, 'now').mockReturnValue(50);
  wake();
  wake();
  expect(onWake).toHaveBeenCalledOnce();
  clock.mockReturnValue(1200);
  wake();
  expect(onWake).toHaveBeenCalledOnce();
  clock.mockReturnValue(2500);
  wake();
  expect(onWake).toHaveBeenCalledTimes(2);
  controller.abort();
  stop();
  clock.mockReturnValue(5000);
  wake();
  expect(onWake).toHaveBeenCalledTimes(2);
  expect(track.stop).toHaveBeenCalledOnce();
  expect(remove).toHaveBeenCalledOnce();
});
it('waits for Vosk confirmation even after a complete partial and quiet input', async () => {
  const { stream } = microphone();
  get.mockResolvedValueOnce(stream);
  const push = processor();
  const stop = await listenForWake(machine, onWake);
  push(320, 0.2);
  await vi.waitFor(() => expect(close).toHaveBeenCalledOnce());
  partial('привет');
  push(6400);
  await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(2));
  expect(finalize).not.toHaveBeenCalled();
  partial('привет хар несли');
  push(640, 0.04);
  push(3200);
  await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(4));
  expect(finalize).not.toHaveBeenCalled();
  push(640);
  push(1600);
  await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(6));
  expect(finalize).toHaveBeenCalledOnce();
  expect(onWake).not.toHaveBeenCalled();
  wake();
  expect(onWake).toHaveBeenCalledOnce();
  stop();
});

it('releases the stream if the audio processor cannot start', async () => {
  const { track, stream } = microphone();
  get.mockResolvedValueOnce(stream);
  vi.stubGlobal(
    'MediaStreamTrackProcessor',
    class {
      constructor() {
        throw Error('no processor');
      }
    },
  );
  await expect(listenForWake(machine, onWake)).rejects.toThrow('no processor');
  expect(track.stop).toHaveBeenCalledOnce();
});
it('tears down a disconnected microphone exactly once', async () => {
  const { track, stream } = microphone();
  get.mockResolvedValueOnce(stream);
  processor();
  const stop = await listenForWake(machine, onWake, undefined, error);
  track.dispatchEvent(new Event('ended'));
  stop();
  expect(track.stop).toHaveBeenCalledOnce();
  expect(error).toHaveBeenCalledOnce();
});

it('rests after deep silence, then passes the very first non-silent block at the original rate', async () => {
  const { stream } = microphone();
  get.mockResolvedValueOnce(stream);
  const push = processor();
  const stop = await listenForWake(machine, onWake);
  for (let i = 0; i < 80; i++) push(640, 0.00012);
  await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(80));
  expect(accept).toHaveBeenCalledTimes(50);
  push(640, 0.0006);
  await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(81));
  expect(accept).toHaveBeenCalledTimes(52);
  expect(accept.mock.calls.at(-2)?.[0]).toEqual(new Float32Array(640));
  expect(remove).toHaveBeenCalledOnce();
  expect(accept.mock.calls.at(-1)?.[0][0]).toBeCloseTo(0.0006, 6);
  expect(accept.mock.calls.at(-1)?.[1]).toBe(16000);
  expect(onWake).not.toHaveBeenCalled();
  stop();
});

it('does not drop quiet blocks while waiting for an endpoint decision', async () => {
  const { stream } = microphone();
  get.mockResolvedValueOnce(stream);
  const push = processor();
  const stop = await listenForWake(machine, onWake);
  push(640, 0.1);
  await vi.waitFor(() => expect(close).toHaveBeenCalledOnce());
  partial('привет хар несли');
  for (let i = 0; i < 60; i++) push(640);
  await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(61));
  expect(accept).toHaveBeenCalledTimes(61);
  expect(finalize).toHaveBeenCalledOnce();
  expect(onWake).not.toHaveBeenCalled();
  wake();
  expect(onWake).toHaveBeenCalledOnce();
  stop();
});
