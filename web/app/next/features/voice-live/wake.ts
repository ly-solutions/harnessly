// The wake phrase: «Привет, harnessly» starts the voice without a button. The page hears it itself, with a
// small Russian speech model run in the browser (Vosk, WebAssembly, Apache-2.0) and a grammar of a few phrases; no
// sound leaves the page until the phrase is heard. The model (≈46 MB) comes from the machine (realtime/wake.go) only
// when the setting is on, and the browser engine keeps it by its address; the microphone is held only while listening.
import { platformPath, runtimePath } from '@/next/core/net/machine';
import type { MachineId } from '@/next/protocol/v2';

/** The model's words for «harnessly»: the word itself is not in its vocabulary, «хар несли» sounds the same. */
const WAKE = 'привет хар несли';
// Competing words matter even more in a continuous stream. A greeting followed
// by «хороший день» can otherwise decode as the complete wake phrase.
export const WAKE_GRAMMAR = [
  WAKE,
  'привет',
  'хар',
  'несли',
  'харли',
  'характер',
  '[unk]',
  'хороший день',
  'хорошо',
  'принесли',
  'как дела',
  'арсений',
] as const;

/** A final result of the grammar is the wake phrase. */
export const isWake = (text: string): boolean =>
  /(?:^|\s)привет\s+(?:хар\s+несли|харнесли|harnessly)(?:$|\s)/iu.test(norm(text).join(' '));

type TWakeWord = { word: string; conf: number; start: number; end: number };

// Vosk can split “привет” and the name into adjacent final results. Only the time of a
// standalone greeting is retained, within this one recognizer. Use the audio clock,
// so delayed callbacks after a pause never join two unrelated phrases.
export function wakeSequence() {
  let greeting = -Infinity;
  return (text: string, words?: readonly TWakeWord[]) => {
    const first = words?.[0];
    const gap = first ? first.start - greeting : Infinity;
    greeting =
      text.trim() === 'привет' && words?.length === 1 && first?.word === 'привет' && first.conf >= 0.75
        ? first.end
        : -Infinity;
    if (isWake(text)) {
      // Only a greeting addressed to the app can start a call. A pair of
      // uncertain syllables can otherwise turn a similar name into a wake.
      if (!words?.length) return true;
      const [hello, firstPart, lastPart] = words;
      if (hello?.word !== 'привет' || !firstPart) return false;
      if (firstPart.word !== 'хар')
        return (firstPart.word === 'харнесли' || firstPart.word === 'harnessly') && firstPart.conf >= 0.75;
      return !!lastPart && lastPart.word === 'несли' && firstPart.conf >= 0.6 && lastPart.conf >= 0.6;
    }
    return (
      gap >= 0 &&
      gap <= 0.9 &&
      text.trim() === 'хар несли' &&
      words?.length === 2 &&
      words[0]?.word === 'хар' &&
      words[1]?.word === 'несли' &&
      words.every((w) => w.conf >= 0.8)
    );
  };
}

const norm = (text: string) =>
  text
    .toLowerCase()
    .replaceAll('ё', 'е')
    .replace(/[^\p{L}\p{N}\s]/gu, ' ')
    .split(/\s+/)
    .filter(Boolean);

/** «Пока» or «спасибо, всё» closing a short line of the person: the conversation is over. «Пока ты это делаешь…»
 *  and long lines that only end so are not. */
export const isBye = (text: string): boolean => {
  const w = norm(text);
  if (w.length === 0 || w.length > 5) return false;
  const tail = w.slice(-2).join(' ');
  return w[w.length - 1] === 'пока' || tail === 'спасибо все' || tail === 'все спасибо';
};

/** Seconds of nobody speaking that end a call the phrase started, unless Settings say otherwise. */
export const WAKE_SILENCE_DEFAULT = 20;

const modelUrl = (m: MachineId) => runtimePath(platformPath('/voice/live/wake/model'), m);

type TVosk = typeof import('vosk-browser');
type TModel = Awaited<ReturnType<TVosk['createModel']>>;

let loading: { machine: MachineId; model: Promise<TModel> } | null = null;

const loadModel = (m: MachineId): Promise<TModel> => {
  if (loading?.machine === m) return loading.model;
  dropModel();
  const model = import('vosk-browser').then((vosk) => vosk.createModel(modelUrl(m), -1));
  loading = { machine: m, model };
  model.catch(() => {
    if (loading?.model === model) loading = null;
  });
  return model;
};

/** The setting was turned off: the model's worker and memory go too. */
export const dropModel = () => {
  const was = loading;
  loading = null;
  void was?.model.then((m) => m.terminate()).catch(() => undefined);
};

interface IAudioDataLike {
  numberOfFrames: number;
  sampleRate: number;
  copyTo: (into: Float32Array, opt: { planeIndex: number; format: 'f32-planar' }) => void;
  close: () => void;
}
type TTrackProcessor = new (init: { track: MediaStreamTrack }) => {
  readable: ReadableStream<IAudioDataLike>;
};

/** Feeds the microphone's samples to `on` until the returned function is called. Chrome reads the track directly
 *  (no AudioContext: it would stay suspended until a click after a reload); elsewhere an AudioContext does. */
const feed = (
  track: MediaStreamTrack,
  on: (pcm: Float32Array, rate: number) => void,
  failed: (reason: unknown) => void,
): (() => void) => {
  const Processor = (globalThis as { MediaStreamTrackProcessor?: TTrackProcessor }).MediaStreamTrackProcessor;
  if (Processor) {
    const reader = new Processor({ track }).readable.getReader();
    let live = true;
    void (async () => {
      while (live) {
        const { value, done } = await reader.read();
        if (done || !value) {
          if (live) failed(new DOMException('Track ended', 'NotFoundError'));
          return;
        }
        try {
          if (!live) return;
          const pcm = new Float32Array(value.numberOfFrames);
          value.copyTo(pcm, { planeIndex: 0, format: 'f32-planar' });
          on(pcm, value.sampleRate);
        } finally {
          value.close();
        }
      }
    })().catch(failed);
    return () => {
      live = false;
      void reader.cancel().catch(() => undefined);
    };
  }
  const ctx = new AudioContext();
  const src = ctx.createMediaStreamSource(new MediaStream([track]));
  // ScriptProcessor is old but everywhere and enough for a 16 kHz grammar; its output is silenced.
  const proc = ctx.createScriptProcessor(4096, 1, 1);
  const mute = ctx.createGain();
  mute.gain.value = 0;
  proc.onaudioprocess = (e) => {
    try {
      on(new Float32Array(e.inputBuffer.getChannelData(0)), ctx.sampleRate);
    } catch (error) {
      failed(error);
    }
  };
  src.connect(proc);
  proc.connect(mute);
  mute.connect(ctx.destination);
  const wake = () => void ctx.resume().catch(() => undefined);
  if (ctx.state === 'suspended') {
    window.addEventListener('pointerdown', wake, { once: true });
    window.addEventListener('keydown', wake, { once: true });
  }
  return () => {
    window.removeEventListener('pointerdown', wake);
    window.removeEventListener('keydown', wake);
    proc.onaudioprocess = null;
    proc.disconnect();
    src.disconnect();
    void ctx.close().catch(() => undefined);
  };
};

// An opt-in local handoff for a single desktop chat. A provisional match
// may start a bounded in-memory capture. Only a timestamped final can release it.
// No microphone pre-roll, previous utterances, names or strings are forwarded.
export interface IWakeSpeech {
  readonly consent: string;
  readonly sampleRate: number;
  readonly samples: Float32Array;
}

export function wakeCapture(consent: string, rate: number, done: (speech?: IWakeSpeech) => void) {
  let total = 0,
    start = 0,
    used = 0,
    trim = 0;
  let buffer: Float32Array | null = null;
  let confirmed = false;
  // The decoder can report the name after the first command syllable.
  // Only for the opt-in mode, keep 400 ms in volatile RAM. A final word
  // timestamp determines the cut. Erase every earlier sample before release.
  const capacity = Number.isInteger(rate) && rate >= 8000 && rate <= 96000 ? Math.ceil(rate * 0.4) : 0;
  const tail = new Float32Array(capacity);
  let written = 0,
    cursor = 0,
    detected = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let began = 0;
  const clear = () => {
    clearTimeout(timer);
    buffer?.fill(0);
    tail.fill(0);
    written = cursor = 0;
    buffer = null;
    used = trim = 0;
    confirmed = false;
  };
  const finish = (samples?: Float32Array) => {
    clear();
    if (samples) done({ consent, sampleRate: rate, samples });
    else done();
  };
  const partial = () => {
    if (buffer || !capacity) return;
    start = total - written;
    detected = total;
    began = performance.now();
    buffer = new Float32Array(8 * rate + written);
    if (written === capacity) buffer.set(tail.subarray(cursor));
    buffer.set(tail.subarray(0, cursor), written - cursor);
    used = written;
    tail.fill(0);
    written = cursor = 0;
    // Stalled audio must never deliver a delayed command.
    timer = setTimeout(clear, 8500);
  };
  // Only release a complete utterance, after a quiet end. Never deliver
  // a truncated command when it reaches the size limit.
  const settle = (silence: number) => {
    if (!confirmed || !buffer || silence < 650) return;
    const end = Math.min(used, used - Math.round(((silence - 150) * rate) / 1000));
    const frame = Math.round(rate * 0.02);
    let voice = 0;
    for (let i = trim; i + frame <= end; i += frame) {
      let energy = 0;
      for (let j = i; j < i + frame; j++) energy += buffer[j]! ** 2;
      if (energy > 0.00008 * frame) voice++;
    }
    finish(voice >= 7 ? buffer.slice(trim, end) : undefined);
  };
  const feed = (pcm: Float32Array, silence: number) => {
    total += pcm.length;
    if (!buffer) {
      if (!capacity) return;
      const recent = pcm.subarray(Math.max(0, pcm.length - capacity));
      const first = Math.min(capacity - cursor, recent.length);
      tail.set(recent.subarray(0, first), cursor);
      if (first < recent.length) tail.set(recent.subarray(first));
      cursor = (cursor + recent.length) % capacity;
      written = Math.min(capacity, written + recent.length);
      return;
    }
    if (pcm.length + used > buffer.length || performance.now() - began > 8400) {
      if (confirmed) finish();
      else clear();
      return;
    }
    buffer.set(pcm, used);
    used += pcm.length;
    settle(silence);
  };
  const commit = (words: readonly TWakeWord[] | undefined, silence: number) => {
    if (confirmed) return;
    const name = words?.[2];
    const end = Math.ceil((name?.end ?? 0) * rate);
    // Reject a substituted, split, or stale recognition. Never compensate
    // missing timestamps by sending the whole buffer.
    if (
      !buffer ||
      !name ||
      words?.[0]?.word !== 'привет' ||
      words[1]?.word !== 'хар' ||
      name.word !== 'несли' ||
      !(name.conf >= 0.75) ||
      !Number.isSafeInteger(end) ||
      end < start ||
      end < 1 ||
      end > total ||
      // Slow speech may finish the name well after a provisional match.
      // Only the trailing audio is eligible, never time before the buffer.
      end < detected - rate * 0.36 ||
      end > detected + rate * 1.2
    )
      return finish();
    confirmed = true;
    trim = Math.max(0, end - start);
    buffer.fill(0, 0, trim);
    settle(silence);
  };
  return { feed, partial, commit, clear, waiting: () => confirmed };
}

/** Listens for the phrase on machine `m`'s model; `onWake` is called once per phrase. The returned function lets the
 *  microphone go (the model stays loaded for the next listen). Rejects when the model or the microphone is refused. */
export const listenForWake = async (
  m: MachineId,
  onWake: (speech?: IWakeSpeech) => void,
  signal?: AbortSignal,
  failed?: (reason: unknown) => void,
  consent?: string,
): Promise<() => void> => {
  signal?.throwIfAborted();
  const model = await loadModel(m);
  // A machine switch, lock, or native wake mode may finish before the model download.
  signal?.throwIfAborted();
  const mic = await navigator.mediaDevices.getUserMedia({
    audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
  });
  const track = mic.getAudioTracks()[0];
  let rec: InstanceType<TModel['KaldiRecognizer']> | null = null;
  let stopFeed: (() => void) | undefined;
  let capture: ReturnType<typeof wakeCapture> | undefined;
  // Silence is a hint to ask Vosk for a final decision, never permission to start listening externally.
  // Keep the normal endpoint when noise obscures the gap. Only the opt-in desktop mode captures the rest of the utterance.
  let pending = false,
    partial = false,
    quietMs = 0,
    silentSamples = 0;
  let rate = 0,
    last = -Infinity,
    live = true;
  const ended = () => fail(new DOMException('Track ended', 'NotFoundError'));
  const stop = () => {
    if (!live) return;
    live = false;
    capture?.clear();
    signal?.removeEventListener('abort', stop);
    track?.removeEventListener('ended', ended);
    for (const t of mic.getTracks()) t.stop();
    try {
      stopFeed?.();
    } finally {
      rec?.remove();
    }
    rec = null;
  };
  function fail(error: unknown) {
    if (!live) return;
    stop();
    failed?.(error);
  }
  try {
    // getUserMedia cannot be cancelled. Stop a late grant before attaching a recognizer.
    signal?.throwIfAborted();
    if (!track || track.readyState === 'ended') throw new DOMException('No microphone', 'NotFoundError');
    signal?.addEventListener('abort', stop, { once: true });
    track.addEventListener('ended', ended, { once: true });
    stopFeed = feed(
      track,
      (pcm, sampleRate) => {
        if (!live) return;
        // A noise-suppressed device may deliver hours of digital silence.
        // Leave two full seconds for endpointing. Only skip blocks where
        // every sample is below -66 dBFS. Never skip a pending decision or
        // cut into a command. Vosk and capture share the same sample clock.
        let energy = 0,
          silent = true;
        for (let i = 0; i < pcm.length; i++) {
          const value = pcm[i]!;
          energy += value * value;
          if (Math.abs(value) >= 0.0005) silent = false;
        }
        silentSamples = silent ? (rate === sampleRate ? silentSamples : 0) + pcm.length : 0;
        if (silentSamples > 2 * sampleRate && !pending && !partial && !capture?.waiting()) {
          // A fresh decoder on the next audible block avoids joining old
          // hypotheses across silence or carrying a stale audio clock.
          if (rec) {
            rec.remove();
            rec = null;
            capture?.clear();
            capture = undefined;
          }
          return;
        }
        const waking = !rec && rate === sampleRate;
        if (!rec || rate !== sampleRate) {
          rec?.remove();
          rate = sampleRate;
          capture?.clear();
          capture = consent
            ? wakeCapture(consent, rate, (speech) => {
                if (!live || signal?.aborted) {
                  speech?.samples.fill(0);
                  return;
                }
                last = performance.now();
                if (speech) onWake(speech);
                else onWake();
              })
            : undefined;
          const next = new model.KaldiRecognizer(sampleRate, JSON.stringify(WAKE_GRAMMAR));
          rec = next;
          pending = partial = false;
          quietMs = 0;
          next.setWords(true);
          const matches = wakeSequence();
          next.on('partialresult', (msg) => {
            if (!live || rec !== next || !('result' in msg) || !('partial' in msg.result)) return;
            partial = isWake(msg.result.partial);
            if (partial && performance.now() - last > 2000) capture?.partial();
          });
          next.on('result', (msg) => {
            if (!live || rec !== next || signal?.aborted) return;
            pending = false;
            partial = false;
            const r = 'result' in msg ? msg.result : null;
            const text = r && 'text' in r ? r.text : '';
            const now = performance.now();
            if (capture?.waiting()) return;
            const words = r && 'result' in r ? r.result : undefined;
            if (matches(text, words) && now - last > 2000) {
              last = now;
              if (capture) capture.commit(words, quietMs);
              else onWake();
            } else capture?.clear();
          });
        }
        if (waking) {
          // Give the new decoder one 40 ms silent frame of context before the first consonant.
          const leading = new Float32Array(Math.round(sampleRate * 0.04));
          capture?.feed(leading, 40);
          rec.acceptWaveformFloat(leading, sampleRate);
        }
        quietMs = energy < 0.00004 * pcm.length ? quietMs + (1000 * pcm.length) / sampleRate : 0;
        capture?.feed(pcm, quietMs);
        if (!live) return;
        rec.acceptWaveformFloat(pcm, sampleRate);
        if (!pending && partial && quietMs >= 230) {
          pending = true;
          rec.retrieveFinalResult();
        }
      },
      fail,
    );
    return stop;
  } catch (error) {
    stop();
    throw error;
  }
};

/** A short quiet chime: rising when the voice starts listening, falling when the conversation is over. Made here,
 *  no sound files. */
export const chime = (kind: 'start' | 'end') => {
  try {
    const ctx = new AudioContext();
    const notes = kind === 'start' ? [659.25, 880] : [880, 659.25];
    const t0 = ctx.currentTime + 0.02;
    notes.forEach((hz, i) => {
      const at = t0 + i * 0.11;
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = 'sine';
      osc.frequency.value = hz;
      gain.gain.setValueAtTime(0.0001, at);
      gain.gain.exponentialRampToValueAtTime(0.07, at + 0.015);
      gain.gain.exponentialRampToValueAtTime(0.0001, at + 0.22);
      osc.connect(gain).connect(ctx.destination);
      osc.start(at);
      osc.stop(at + 0.25);
    });
    window.setTimeout(() => void ctx.close().catch(() => undefined), 700);
  } catch {
    // No sound where the page may not play any: the head's state still shows it.
  }
};
