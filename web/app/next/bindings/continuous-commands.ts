import { transcribe } from '@/next/features/composer/voice-api';
import type { MachineId } from '@/next/protocol/v2';
import { connectionStore } from '@/next/stores/connection';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import { hasFeature, machinesStore } from '@/next/stores/machines';
import { dictationLang, voicePrefs } from '@/next/stores/voice';
import { listenCommands } from './continuous-mic';

type MicState = 'listening' | 'speaking';
type CommandState = MicState | 'processing';
type StopReason = 'stop' | 'error' | 'timeout';

interface ICommands {
  machine: MachineId;
  current: () => boolean;
  onState: (state: CommandState) => void;
  onStop: (reason: StopReason) => void;
  onStopWord?: () => Promise<void> | void;
  execute: (text: string) => Promise<void>;
  first?: Blob;
}

const STOP_MIC =
  /^(?:останови диктовку|выключи микрофон|хватит слушать|прекрати слушать|стоп диктовка|stop listening|mic off)$/iu;
const STOP_TASK =
  /^(?:(?:привет|хей|эй|hey|hello)[, ]+(?:harnessly|харнесли|хар несли)[,!. ]+)?(?:стоп|останови|останови управление|останови работу|отмена|отмени|хватит|пауза|stop|cancel|abort|pause)$/iu;
const MAX_WAITING = 6;

const normalizeSpoken = (text: string) =>
  text.replace(/^[«"“\s]+|[»"”\s.!?,…]+$/gu, '').replace(/\s+/gu, ' ');

/**
 * Continuous hands-free command session.
 * - Transcribes each spoken phrase immediately without waiting for slow task execution,
 *   so «стоп» and realtime follow-up corrections take effect on the fly.
 * - Never kills the session after N commands ("бесконечно диктовать").
 */
export function startCommands({
  machine,
  current,
  onState,
  onStop,
  onStopWord,
  execute,
  first,
}: ICommands): () => void {
  const account = readGeneration();
  const controller = new AbortController();
  const { signal } = controller;
  const waiting: Blob[] = [];
  const seen = new WeakSet<Blob>();
  let openTimer: ReturnType<typeof setTimeout> | undefined;
  let ready = false;
  let transcribing = false;
  let mic: MicState = 'listening';
  let shown: CommandState | undefined;

  function stop(reason: StopReason) {
    if (signal.aborted) return;
    clearTimeout(openTimer);
    waiting.length = 0;
    controller.abort();
    unwatch.forEach((remove) => remove());
    onStop(reason);
  }

  function fail(error: unknown) {
    stop(error instanceof DOMException && error.name === 'TimeoutError' ? 'timeout' : 'error');
  }

  function active() {
    if (signal.aborted) return false;
    if (
      account !== readGeneration() ||
      !current() ||
      connectionStore.get(machine)?.k === 'offline' ||
      !hasFeature(machine, 'voice')
    ) {
      stop('stop');
      return false;
    }
    return true;
  }
  const cancel = () => stop('stop');
  const unwatch = [
    onReadsForgotten(cancel),
    connectionStore.subscribeKey(machine, active),
    machinesStore.subscribeKey(machine, active),
  ];

  function display() {
    const state = transcribing ? 'processing' : mic;
    if (ready && !signal.aborted && shown !== state) {
      shown = state;
      onState(state);
    }
  }

  async function drain() {
    if (transcribing || !ready || !active()) return;
    transcribing = true;
    try {
      for (let audio = waiting.shift(); audio; audio = waiting.shift()) {
        display();
        if (!active()) return;
        const reqCtrl = new AbortController();
        const linkAbort = () => reqCtrl.abort();
        signal.addEventListener('abort', linkAbort, { once: true });
        const reqTimer = setTimeout(() => reqCtrl.abort(), 30_000);
        let text = '';
        try {
          const result = await transcribe(machine, audio, dictationLang(), reqCtrl.signal);
          text = result.text.trim();
        } catch (err) {
          if (signal.aborted) return;
          // Transient timeout/error on one utterance does not kill continuous dictation.
          if (err instanceof DOMException && err.name === 'AbortError') continue;
          continue;
        } finally {
          clearTimeout(reqTimer);
          signal.removeEventListener('abort', linkAbort);
        }
        if (!active() || !text) continue;
        const clean = normalizeSpoken(text);
        if (STOP_MIC.test(clean)) {
          return stop('stop');
        }
        if (STOP_TASK.test(clean)) {
          if (onStopWord) {
            void Promise.resolve(onStopWord()).catch(() => undefined);
            continue;
          }
          return stop('stop');
        }
        if (text.length > 2000) continue;
        // Dispatch command asynchronously so subsequent speech (including «стоп» or live steering)
        // is transcribed immediately without blocking on a multi-step task.
        void execute(text).catch(() => undefined);
      }
    } finally {
      transcribing = false;
      display();
    }
  }

  function enqueue(audio: Blob) {
    if (!active() || !audio.size || seen.has(audio)) return;
    // Keep the most recent phrases rather than crashing the continuous session on a burst.
    while (waiting.length >= MAX_WAITING) waiting.shift();
    seen.add(audio);
    waiting.push(audio);
    void drain();
  }

  async function open() {
    if (!active()) return;
    try {
      clearTimeout(openTimer);
      openTimer = setTimeout(() => stop('timeout'), 15_000);
      const { deviceId } = voicePrefs();
      await listenCommands({
        signal,
        ...(deviceId ? { deviceId } : {}),
        onSpeech: enqueue,
        onState: (state) => {
          if (!active()) return;
          mic = state;
          display();
        },
        onError: fail,
      });
      if (!active()) return;
      clearTimeout(openTimer);
      ready = true;
      display();
      void drain();
    } catch (error) {
      fail(error);
    }
  }

  if (first?.size) {
    seen.add(first);
    waiting.push(first);
  }
  queueMicrotask(() => void open());
  return cancel;
}
