// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { startCommands } from './continuous-commands';

const state = vi.hoisted(() => ({
  onSpeech: null as ((audio: Blob) => void) | null,
  onState: null as ((s: 'listening' | 'speaking') => void) | null,
  transcribe: vi.fn(),
  live: true,
}));

vi.mock('./continuous-mic', () => ({
  listenCommands: async ({
    onSpeech,
    onState,
  }: {
    onSpeech: (b: Blob) => void;
    onState: (s: 'listening' | 'speaking') => void;
  }) => {
    state.onSpeech = onSpeech;
    state.onState = onState;
    onState('listening');
  },
}));
vi.mock('@/next/features/composer/voice-api', () => ({
  transcribe: (...args: unknown[]) => state.transcribe(...args),
}));
vi.mock('@/next/stores/connection', () => ({
  connectionStore: {
    get: () => ({ k: state.live ? 'live' : 'offline' }),
    subscribeKey: () => () => {},
  },
}));
vi.mock('@/next/stores/machines', () => ({
  hasFeature: () => true,
  machinesStore: { subscribeKey: () => () => {} },
}));
vi.mock('@/next/stores/kept-reads', () => ({
  readGeneration: () => 1,
  onReadsForgotten: () => () => {},
}));
vi.mock('@/next/stores/voice', () => ({
  dictationLang: () => 'ru',
  voicePrefs: () => ({}),
}));

beforeEach(() => {
  state.onSpeech = null;
  state.onState = null;
  state.live = true;
  state.transcribe.mockReset();
});

afterEach(() => {
  vi.clearAllMocks();
});

it('transcribes and dispatches stop-word out-of-band even while a slow command is still executing', async () => {
  let releaseSlow!: () => void;
  const slow = new Promise<void>((resolve) => {
    releaseSlow = resolve;
  });
  const executed: string[] = [];
  const stopWords: number[] = [];
  const onStop = vi.fn();

  state.transcribe
    .mockResolvedValueOnce({ text: 'В Time найди Рому и напиши привет' })
    .mockResolvedValueOnce({ text: 'Стоп!' });

  const cancel = startCommands({
    machine: 'm1',
    current: () => true,
    onState: vi.fn(),
    onStop,
    onStopWord: () => {
      stopWords.push(Date.now());
    },
    execute: async (text) => {
      executed.push(text);
      await slow;
    },
  });

  await vi.waitFor(() => expect(state.onSpeech).not.toBeNull());
  state.onSpeech!(new Blob(['a1'], { type: 'audio/wav' }));
  await vi.waitFor(() => expect(executed).toEqual(['В Time найди Рому и напиши привет']));

  // Second utterance arrives while first execute() is still pending — «Стоп!» triggers immediately!
  state.onSpeech!(new Blob(['a2'], { type: 'audio/wav' }));
  await vi.waitFor(() => expect(stopWords).toHaveLength(1));
  expect(onStop).not.toHaveBeenCalled();

  releaseSlow();
  cancel();
  expect(onStop).toHaveBeenCalledWith('stop');
});

it('stops continuous listening on explicit mic-off phrase without crashing on continuous bursts', async () => {
  const executed: string[] = [];
  const onStop = vi.fn();
  state.transcribe
    .mockResolvedValueOnce({ text: 'открой Safari' })
    .mockResolvedValueOnce({ text: 'открой Telegram' })
    .mockResolvedValueOnce({ text: 'открой youtube.com' })
    .mockResolvedValueOnce({ text: 'выключи микрофон' });

  startCommands({
    machine: 'm1',
    current: () => true,
    onState: vi.fn(),
    onStop,
    execute: async (text) => {
      executed.push(text);
    },
  });

  await vi.waitFor(() => expect(state.onSpeech).not.toBeNull());
  for (let i = 0; i < 4; i++) state.onSpeech!(new Blob([`chunk-${i}`], { type: 'audio/wav' }));

  await vi.waitFor(() => expect(onStop).toHaveBeenCalledWith('stop'));
  expect(executed).toEqual(['открой Safari', 'открой Telegram', 'открой youtube.com']);
});
