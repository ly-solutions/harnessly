// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { desktopDictation, isDictationAction } from './desktop-dictation';

const state = vi.hoisted(() => ({
  live: true,
  generation: 1,
  listeners: new Set<() => void>(),
  transcribe: vi.fn(),
}));
vi.mock('@/next/stores/connection', () => ({
  connectionStore: {
    get: () => ({ k: state.live ? 'live' : 'offline' }),
    subscribeKey: (_: string, fn: () => void) => {
      state.listeners.add(fn);
      return () => state.listeners.delete(fn);
    },
  },
}));
vi.mock('@/next/stores/machines', () => ({
  machinesStore: { subscribeKey: () => () => {} },
  hasFeature: () => true,
}));
vi.mock('@/next/stores/kept-reads', () => ({
  readGeneration: () => state.generation,
  onReadsForgotten: () => () => {},
}));
vi.mock('@/next/stores/voice', () => ({
  voicePrefs: () => ({ deviceId: 'chosen' }),
  dictationLang: () => 'ru',
}));
vi.mock('@/next/features/composer/voice-api', () => ({ transcribe: state.transcribe }));

class Recorder {
  static isTypeSupported = () => true;
  static last: Recorder;
  state = 'inactive';
  mimeType = 'audio/webm';
  ondataavailable: ((e: { data: Blob }) => void) | null = null;
  onstop: (() => void) | null = null;
  onerror: (() => void) | null = null;
  start() {
    Recorder.last = this;
    this.state = 'recording';
  }
  stop = vi.fn(() => {
    this.state = 'inactive';
    queueMicrotask(() => {
      this.ondataavailable?.({ data: new Blob(['synthetic']) });
      this.onstop?.();
    });
  });
}

const setup = () => {
  const track = Object.assign(new EventTarget(), { stop: vi.fn() });
  const stream = { getTracks: () => [track], getAudioTracks: () => [track] };
  const getUserMedia = vi.fn(async () => stream);
  vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
  vi.stubGlobal('MediaRecorder', Recorder);
  const call = vi.fn(async (op: string, _args?: Record<string, unknown>): Promise<unknown> =>
    op === 'control.active' ? { active: true, controlPanel: true } : true,
  );
  const settled = vi.fn();
  const current = vi.fn(() => true);
  const session = desktopDictation('req', 'home', current, call, settled);
  const replies = () => call.mock.calls.filter(([op]) => op === 'control.dictation').map(([, args]) => args);
  return { track, stream, getUserMedia, session, current, replies, settled, call };
};

beforeEach(() => {
  vi.useFakeTimers();
  state.live = true;
  state.transcribe.mockResolvedValue({ text: '  Привет  ' });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.resetAllMocks();
  state.listeners.clear();
});

it('only uploads on explicit finish, stops first and returns the draft once', async () => {
  const { session, track, replies, getUserMedia, settled } = setup();
  expect(getUserMedia).not.toHaveBeenCalled();
  await session.start();
  await session.start();
  expect(getUserMedia).toHaveBeenCalledExactlyOnceWith({
    audio: expect.objectContaining({ deviceId: { exact: 'chosen' } }),
  });
  expect(state.transcribe).not.toHaveBeenCalled();
  session.finish();
  session.finish();
  expect(track.stop).toHaveBeenCalledOnce();
  await vi.advanceTimersByTimeAsync(0);
  expect(state.transcribe).toHaveBeenCalledExactlyOnceWith(
    'home',
    expect.any(Blob),
    'ru',
    expect.any(AbortSignal),
  );
  expect(replies()).toEqual([
    { requestId: 'req', phase: 'recording' },
    { requestId: 'req', phase: 'processing' },
    { requestId: 'req', phase: 'done', text: 'Привет' },
  ]);
  expect(settled).toHaveBeenCalledOnce();
  expect(state.listeners.size).toBe(0);
});

it('drops a permission grant after cancellation and never starts the recorder', async () => {
  const { session, stream, getUserMedia, track, replies } = setup();
  let grant!: (s: typeof stream) => void;
  getUserMedia.mockReturnValueOnce(
    new Promise<typeof stream>((resolve) => {
      grant = resolve;
    }),
  );
  const opening = session.start();
  await vi.advanceTimersByTimeAsync(0);
  session.discard();
  grant(stream);
  await opening;
  expect(track.stop).toHaveBeenCalledOnce();
  expect(replies()).toEqual([]);
  expect(state.transcribe).not.toHaveBeenCalled();
});

it.each(['offline', 'timeout', 'device', 'error', 'cancel'])('drops the recording on %s', async (reason) => {
  const { session, track, replies } = setup();
  await session.start();
  if (reason === 'offline') {
    state.live = false;
    state.listeners.forEach((f) => f());
  } else if (reason === 'device') track.dispatchEvent(new Event('ended'));
  else if (reason === 'error') Recorder.last.onerror?.();
  else if (reason === 'cancel') session.cancel();
  else await vi.advanceTimersByTimeAsync(60001);
  session.finish();
  await vi.advanceTimersByTimeAsync(0);
  expect(track.stop).toHaveBeenCalledOnce();
  expect(state.transcribe).not.toHaveBeenCalled();
  expect(replies().at(-1)).toEqual({ requestId: 'req', phase: 'error' });
});

it.each(['abort', 'account', 'context', 'timeout'])('discards late recognition on %s', async (reason) => {
  const { session, current, replies } = setup();
  let complete!: (answer: { text: string }) => void;
  state.transcribe.mockReturnValueOnce(
    new Promise((resolve) => {
      complete = resolve;
    }),
  );
  await session.start();
  session.finish();
  await vi.advanceTimersByTimeAsync(0);
  if (reason === 'abort') session.cancel();
  if (reason === 'account') state.generation++;
  if (reason === 'context') current.mockReturnValue(false);
  if (reason === 'timeout') await vi.advanceTimersByTimeAsync(65001);
  complete({ text: 'private' });
  await vi.advanceTimersByTimeAsync(0);
  expect(state.transcribe).toHaveBeenCalledOnce();
  expect(state.transcribe.mock.calls[0][3].aborted).toBe(true);
  expect(replies().at(-1)).toEqual({ requestId: 'req', phase: 'error' });
});

it('does not upload when the native island rejects the processing phase', async () => {
  const { session, call, replies } = setup();
  await session.start();
  call.mockResolvedValueOnce(false);
  session.finish();
  await vi.advanceTimersByTimeAsync(0);
  expect(state.transcribe).not.toHaveBeenCalled();
  expect(replies().at(-1)).toEqual({ requestId: 'req', phase: 'error' });
});

it.each(['', 'x'.repeat(2001)])('rejects empty or oversized drafts', async (text) => {
  const { session, replies } = setup();
  state.transcribe.mockResolvedValueOnce({ text });
  await session.start();
  session.finish();
  await vi.advanceTimersByTimeAsync(0);
  expect(replies().at(-1)).toEqual({ requestId: 'req', phase: 'error' });
});

it('requires a valid phase, id and complete context at the native boundary', () => {
  const event = { action: 'dictation', phase: 'start', requestId: 'one', chat: null, machine: null };
  expect(isDictationAction(event)).toBe(true);
  for (const patch of [{ requestId: '' }, { phase: 'done' }, { chat: 'tab' }, { machine: undefined }])
    expect(isDictationAction({ ...event, ...patch })).toBe(false);
});
