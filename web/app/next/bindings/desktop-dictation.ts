import { transcribe } from '@/next/features/composer/voice-api';
import type { NativeEvents } from '@/next/lib/native/schema.gen';
import type { MachineId } from '@/next/protocol/v2';
import { connectionStore } from '@/next/stores/connection';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import { hasFeature, machinesStore } from '@/next/stores/machines';
import { dictationLang, voicePrefs } from '@/next/stores/voice';

// Native event payloads still need runtime validation before opening the microphone.
export function isDictationAction(value: unknown): value is NativeEvents['desktop.dictation'] {
  if (!value || typeof value !== 'object') return false;
  const e = value as Partial<NativeEvents['desktop.dictation']>;
  return (
    e.action === 'dictation' &&
    (e.phase === 'start' || e.phase === 'finish' || e.phase === 'cancel') &&
    typeof e.requestId === 'string' &&
    e.requestId.trim().length > 0 &&
    (e.chat === null || (typeof e.chat === 'string' && !!e.chat)) &&
    (e.machine === null ? e.chat === null : typeof e.machine === 'string' && !!e.machine)
  );
}

type NativeCall = (op: string, args?: Record<string, unknown>) => Promise<unknown>;
const types = ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4', 'audio/aac'];

// One request owns its recorder, upload and terminal reply. No streaming, saved takes or outbox.
export function desktopDictation(
  requestId: string,
  machine: MachineId,
  current: () => boolean,
  call: NativeCall,
  settled: () => void,
) {
  const account = readGeneration();
  const controller = new AbortController();
  const chunks: Blob[] = [];
  let phase: 'waiting' | 'opening' | 'recording' | 'processing' | 'closed' = 'waiting';
  let stream: MediaStream | undefined;
  let recorder: MediaRecorder | undefined;
  let timer: ReturnType<typeof setTimeout>;
  const live = () =>
    phase !== 'closed' &&
    current() &&
    account === readGeneration() &&
    connectionStore.get(machine)?.k === 'live' &&
    hasFeature(machine, 'voice');

  const release = () => {
    for (const track of stream?.getTracks() ?? []) {
      track.removeEventListener('ended', cancel);
      track.stop();
    }
    stream = undefined;
  };
  function end(text?: string, notify = true) {
    if (phase === 'closed') return;
    phase = 'closed';
    clearTimeout(timer);
    unwatch.forEach((stop) => stop());
    controller.abort();
    if (recorder) {
      recorder.ondataavailable = recorder.onstop = recorder.onerror = null;
      if (recorder.state !== 'inactive') {
        try {
          recorder.stop();
        } catch {
          // Still release the tracks if the device has already disappeared.
        }
      }
      recorder = undefined;
    }
    release();
    chunks.length = 0;
    settled();
    if (notify) {
      const args = text ? { requestId, phase: 'done', text } : { requestId, phase: 'error' };
      void call('control.dictation', args).catch(() => undefined);
    }
  }
  function cancel() {
    end();
  }
  const check = () => {
    if (!live()) cancel();
  };
  const unwatch = [
    connectionStore.subscribeKey(machine, check),
    machinesStore.subscribeKey(machine, check),
    onReadsForgotten(cancel),
  ];
  const limit = (ms: number) => {
    clearTimeout(timer);
    timer = setTimeout(cancel, ms);
  };
  limit(15_000);

  const permitted = async () => {
    if (!live()) return false;
    const state = (await call('control.active')) as { active?: boolean; controlPanel?: boolean } | null;
    return live() && state?.active === true && state.controlPanel !== false;
  };

  const recognize = async () => {
    if (phase !== 'processing' || !recorder || !chunks.length || !live()) return cancel();
    const mimeType = recorder.mimeType || chunks[0].type;
    recorder = undefined;
    if ((await call('control.dictation', { requestId, phase: 'processing' })) === false) return cancel();
    if (!(await permitted()) || !live()) return cancel();
    const blob = new Blob(chunks, { type: mimeType });
    chunks.length = 0;
    const { text } = await transcribe(machine, blob, dictationLang(), controller.signal);
    if (!(await permitted()) || !live()) return cancel();
    const result = text.trim();
    end(result.length <= 2000 ? result : undefined);
  };

  const start = async () => {
    if (phase !== 'waiting') return;
    phase = 'opening';
    try {
      if (!(await permitted()) || !live() || typeof MediaRecorder === 'undefined') return cancel();
      const { deviceId } = voicePrefs();
      const granted = await navigator.mediaDevices.getUserMedia({
        audio: {
          channelCount: 1,
          echoCancellation: true,
          noiseSuppression: true,
          ...(deviceId ? { deviceId: { exact: deviceId } } : {}),
        },
      });
      if (!live()) {
        granted.getTracks().forEach((t) => t.stop());
        return cancel();
      }
      stream = granted;
      const track = granted.getAudioTracks()[0];
      if (!track || track.readyState === 'ended') return cancel();
      track.addEventListener('ended', cancel);
      if (!(await permitted()) || !live()) return cancel();
      const mimeType = types.find((type) => MediaRecorder.isTypeSupported(type));
      const rec = new MediaRecorder(granted, mimeType ? { mimeType } : undefined);
      recorder = rec;
      rec.onerror = cancel;
      rec.ondataavailable = ({ data }) => {
        if (recorder === rec && data.size) chunks.push(data);
      };
      rec.onstop = () => {
        if (recorder !== rec) return;
        rec.onstop = rec.ondataavailable = rec.onerror = null;
        void recognize().catch(cancel);
      };
      rec.start();
      phase = 'recording';
      // A lost finish must release the microphone, never submit on a timer.
      limit(60_000);
      if ((await call('control.dictation', { requestId, phase: 'recording' })) === false) cancel();
    } catch {
      cancel();
    }
  };
  const finish = () => {
    if (phase === 'processing' || phase === 'closed') return;
    if (phase !== 'recording' || !recorder || recorder.state !== 'recording' || !live()) return cancel();
    phase = 'processing';
    limit(65_000);
    try {
      recorder.stop();
      release();
    } catch {
      cancel();
    }
  };
  return { requestId, start, finish, cancel, discard: () => end(undefined, false) };
}
