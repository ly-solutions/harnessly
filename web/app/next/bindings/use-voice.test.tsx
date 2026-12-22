// @vitest-environment jsdom
// A field that goes while its recording is being recognized (another chat is opened, a note is attached), and what a
// dictation leaves alone while its words still change: the person's text, another device's, the caret.
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { useVoice } from '@/next/bindings/use-voice';
import type { IDictationEvents } from '@/next/features/composer/voice-socket';
import { takesStore } from '@/next/features/composer/voice-takes';
import { flush } from '@/next/core/store';
import { t } from '@/next/i18n';
import { connectionStore } from '@/next/stores/connection';
import type { MachineId, VoiceReason } from '@/next/protocol/v2';
import { WordedError } from '@/next/core/net/worded';
import { closeVoiceLogin, noteVoiceLogin, useVoiceLoginAsk } from '@/next/stores/voice-login';

let events: IDictationEvents;
vi.mock('@/next/features/composer/voice-socket', async (original) => ({
  ...(await original<object>()),
  openDictation: (_m: unknown, _l: unknown, _s: unknown, on: IDictationEvents) => {
    events = on;
    return { ready: true, send: () => {}, stop: () => {}, abort: () => {} };
  },
}));
vi.mock('@/next/stores/machines', async (original) => ({
  ...(await original<object>()),
  hasFeature: () => true,
}));

const whole = vi.fn<(signal: AbortSignal) => Promise<{ text: string; here?: VoiceReason }>>();
vi.mock('@/next/features/composer/voice-api', () => ({
  transcribe: (_m: unknown, _b: unknown, _l: unknown, signal: AbortSignal) => whole(signal),
}));
/** When the sign-in the machine holds was written; null for none. */
const held = vi.hoisted(() => ({ at: null as number | null }));
vi.mock('@/next/features/providers/speech-keys', () => ({
  loadSpeechKeys: () =>
    Promise.resolve({
      ok: true,
      value: {
        chatgpt: held.at !== null,
        chatgptAccount: held.at === null ? null : { email: '', plan: '', at: held.at },
      },
    }),
}));
const toasts: string[] = [];
const actions: ({ label: string; onClick: () => void } | undefined)[] = [];
vi.mock('@/next/ui/toast', async (original) => ({
  ...(await original<object>()),
  toast: (text: string, options?: { action?: { label: string; onClick: () => void } }) => {
    toasts.push(text);
    actions.push(options?.action);
    return () => {};
  },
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
  toasts.length = 0;
  actions.length = 0;
  closeVoiceLogin();
  held.at = null;
  whole.mockReset();
  for (const id of [...takesStore.keys()]) takesStore.delete(id);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const refused = (reason: VoiceReason) => new WordedError('words', 'conflict', null, 409, reason);
const asked = () => renderHook(() => useVoiceLoginAsk()).result.current;

const field = async (typed = '', at?: number, scope: string | null = null) => {
  let text = typed;
  const onEnd = vi.fn();
  const hook = renderHook(() =>
    useVoice(
      M,
      text,
      (v) => {
        text = v;
      },
      () => text,
      scope,
      onEnd,
    ),
  );
  await act(async () => hook.result.current.onMic?.(at));
  return {
    hook,
    onEnd,
    text: () => text,
    /** The field's text is changed by somebody else than the dictation. */
    write: (v: string) => {
      text = v;
    },
  };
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

it('puts provisional words at the caret, says where they are, and fixes them at the stop', async () => {
  const { hook, text } = await field('Fix it please', 6);
  act(() => events.onPartial('Look at. The logs.'));
  expect(text()).toBe('Fix it Look at. The logs. please');
  const { dictated } = hook.result.current;
  expect(dictated && dictated.text.slice(dictated.from, dictated.to)).toBe('Look at. The logs.');
  act(() => hook.result.current.onFinishRecording());
  act(() => events.onFinal('look at the logs'));
  expect(text()).toBe('Fix it look at the logs please');
  expect(hook.result.current.dictated).toBeNull();
});

it('writes nothing over what the person typed while the words before it changed', async () => {
  const { hook, text, write } = await field();
  act(() => events.onPartial('Привет. Это.'));
  write('Привет! Это — '); // edited by the person
  act(() => events.onPartial('Привет. Это. Живая диктовка.'));
  expect(text()).toBe('Привет! Это — Живая диктовка.');
  const { dictated } = hook.result.current;
  expect(dictated && dictated.text.slice(dictated.from, dictated.to)).toBe('Живая диктовка.');
  // the whole phrase heard once more: a word more in the part that is the person's now
  act(() => events.onFinal('Ну привет, это живая диктовка.'));
  expect(text()).toBe('Привет! Это — живая диктовка.');
});

it('goes on after a text from another device of the person', async () => {
  const { text, write } = await field();
  act(() => events.onPartial('look at'));
  write('look at (from the phone)');
  act(() => events.onPartial('look at the logs'));
  expect(text()).toBe('look at (from the phone) the logs');
  write(''); // sent from the phone
  act(() => events.onFinal('look at the logs again'));
  expect(text()).toBe('again');
});

it('cancel gives the field back as it was', async () => {
  const { hook, text } = await field('Fix it', 6);
  act(() => events.onPartial('look at'));
  act(() => hook.result.current.onCancelRecording());
  expect(text()).toBe('Fix it');
  act(() => events.onPartial('look at the logs')); // late
  expect(text()).toBe('Fix it');
});

it('keeps the words of a stream that dropped and recognizes the whole recording at the stop', async () => {
  whole.mockResolvedValue({ text: 'look at the logs' });
  const { hook, onEnd, text } = await field();
  act(() => events.onPartial('look at.'));
  act(() => events.onLost());
  expect(text()).toBe('look at.');
  expect(toasts).toEqual([t('next.voice.wordsLater')]);
  expect(hook.result.current.recording?.busy).toBe(false); // still recording
  await act(async () => hook.result.current.onFinishRecording());
  expect(text()).toBe('look at the logs');
  expect(onEnd).toHaveBeenCalledWith(false);
});

it('does not take the words heard so far for the text when the stream drops before the final one', async () => {
  const { hook, onEnd, text } = await field();
  act(() => events.onPartial('look at'));
  await act(async () => hook.result.current.onFinishRecording());
  act(() => {
    connectionStore.set(M, { k: 'offline' } as never);
    flush();
  });
  expect(onEnd).toHaveBeenCalledWith(true);
  expect(text()).toBe('look at');
  // the recording waits, and knows which words of the field it stands for
  const [take] = [...takesStore.values()];
  expect(take).toMatchObject({ state: 'failed', heard: { shown: 'look at', taken: '' } });
});

it('recognizes the whole recording when the final text does not come in time', async () => {
  whole.mockResolvedValue({ text: 'look at the logs' });
  const { hook, text } = await field();
  act(() => events.onPartial('look at'));
  vi.useFakeTimers();
  try {
    act(() => hook.result.current.onFinishRecording());
    await act(() => vi.advanceTimersByTimeAsync(70_000));
  } finally {
    vi.useRealTimers();
  }
  expect(whole).toHaveBeenCalledOnce();
  expect(text()).toBe('look at the logs');
});

it('says why the words stopped coming while the recording goes on', async () => {
  const { hook } = await field();
  act(() => events.onNotice?.('limit', 'The limit is reached', null));
  expect(toasts).toEqual(['The limit is reached']);
  expect(hook.result.current.recording?.busy).toBe(false);
});

/** The stores tell their readers after a moment. */
const settle = () => act(async () => flush());

it('goes on recording without a sign-in, keeps the take and recognizes it once there is one', async () => {
  const { hook, text } = await field('', undefined, 'chat-1');
  act(() => events.onFailure({ message: 'words', unavailable: false, reason: 'no-login' }));
  // The person is still speaking: nothing is cut, and the way to sign in is there.
  expect(hook.result.current.recording?.busy).toBe(false);
  expect(toasts).toEqual([t('next.voice.why.no-login')]);
  expect(actions[0]?.label).toBe(t('next.voice.signIn'));

  await act(async () => actions[0]?.onClick());
  await settle();
  expect(asked()).toEqual({ machine: M, why: 'missing' });
  expect(hook.result.current.recording).toBeNull();
  // Known to be refused: the recording is not sent only to hear that again.
  expect(whole).not.toHaveBeenCalled();
  expect(hook.result.current.notice).toMatchObject({
    kind: 'voice',
    busy: false,
    failure: t('next.voice.why.no-login'),
  });

  whole.mockResolvedValue({ text: 'look at the logs' });
  await act(async () => noteVoiceLogin(M));
  await settle();
  await settle();
  expect(whole).toHaveBeenCalledOnce();
  expect(text()).toBe('look at the logs');
  expect(hook.result.current.notice).toBeNull();
});

it.each([
  ['missing', 'no-login', null],
  ['refused', 'login', 1],
] as const)('recognizes what waited once a %s sign-in was made on another device', async (_, reason, at) => {
  held.at = at;
  const { hook, text } = await field('', undefined, 'chat-1');
  await act(async () => hook.result.current.onFinishRecording());
  await act(async () => events.onFailure({ message: 'words', unavailable: false, reason }));
  await settle();
  const back = () => act(async () => void document.dispatchEvent(new Event('visibilitychange')));
  await back();
  await settle();
  // The same sign-in as before is no reason to try again.
  expect(whole).not.toHaveBeenCalled();
  expect(hook.result.current.notice).toMatchObject({ failure: t(`next.voice.why.${reason}`) });

  held.at = 2;
  whole.mockResolvedValue({ text: 'look at the logs' });
  await back();
  await settle();
  await settle();
  expect(whole).toHaveBeenCalledOnce();
  expect(text()).toBe('look at the logs');
  expect(hook.result.current.notice).toBeNull();
});

it('sends the recording when the sign-in was made while the person spoke', async () => {
  const { hook, text } = await field();
  act(() => events.onFailure({ message: 'words', unavailable: false, reason: 'login' }));
  act(() => noteVoiceLogin(M));
  whole.mockResolvedValue({ text: 'done' });
  await act(async () => hook.result.current.onFinishRecording());
  expect(whole).toHaveBeenCalledOnce();
  expect(text()).toBe('done');
});

it('offers the sign-in again for a refused one, after the stop too', async () => {
  const { hook } = await field('', undefined, 'chat-1');
  await act(async () => hook.result.current.onFinishRecording());
  await act(async () => events.onFailure({ message: 'words', unavailable: false, reason: 'login' }));
  await settle();
  expect(toasts).toEqual([t('next.voice.kept')]);
  const { notice } = hook.result.current;
  if (notice?.kind !== 'voice') throw new Error('no notice');
  act(() => notice.onSignIn?.());
  expect(asked()).toEqual({ machine: M, why: 'refused' });
  // «Распознать» asks the machine all the same, and says the reason it gives.
  whole.mockRejectedValue(refused('limit'));
  await act(async () => notice.onRetry());
  await settle();
  const after = hook.result.current.notice;
  expect(after).toMatchObject({ failure: t('next.voice.why.limit'), onSignIn: null });
});

it('says in one line that the machine itself recognizes, and waits for it longer', async () => {
  const { hook, text } = await field();
  vi.useFakeTimers();
  try {
    act(() => hook.result.current.onFinishRecording());
    act(() => events.onNotice?.('local', 'words', 'limit'));
    expect(toasts).toEqual([t('next.voice.here.limit')]);
    expect(actions[0]).toBeUndefined();
    await act(() => vi.advanceTimersByTimeAsync(120_000));
  } finally {
    vi.useRealTimers();
  }
  expect(whole).not.toHaveBeenCalled();
  act(() => events.onFinal('heard here'));
  expect(text()).toBe('heard here');
});

it('says the same of a recording sent whole', async () => {
  const { hook, text } = await field();
  act(() => events.onLost());
  whole.mockResolvedValue({ text: 'heard here', here: 'no-login' });
  await act(async () => hook.result.current.onFinishRecording());
  expect(text()).toBe('heard here');
  expect(toasts.at(-1)).toBe(t('next.voice.here.no-login'));
  expect(actions.at(-1)?.label).toBe(t('next.voice.signIn'));
});
