// One microphone, no call or network. Only a complete phrase leaves the audio
// thread. The renderer and its timers stay idle between commands.
const RATE = 16_000;
const LIMIT_SECONDS = 45;
const SETUP_TIMEOUT = 15_000;

interface ICommandMic {
  signal: AbortSignal;
  onSpeech: (audio: Blob) => void;
  onState: (state: 'listening' | 'speaking') => void;
  onError: (error: unknown) => void;
  deviceId?: string;
}

/** Mono PCM16LE for /api/v2/voice. A wake clip can have a different sample rate. */
export function wavBlob(samples: Float32Array, sampleRate: number): Blob {
  if (
    !Number.isInteger(sampleRate) ||
    sampleRate < 8000 ||
    sampleRate > 96000 ||
    !samples.length ||
    samples.length > sampleRate * LIMIT_SECONDS
  )
    throw new RangeError('Invalid command audio');
  const bytes = samples.length * 2;
  const data = new DataView(new ArrayBuffer(44 + bytes));
  const tag = (offset: number, name: string) => {
    for (let i = 0; i < name.length; i++) data.setUint8(offset + i, name.charCodeAt(i));
  };
  tag(0, 'RIFF');
  data.setUint32(4, 36 + bytes, true);
  tag(8, 'WAVEfmt ');
  data.setUint32(16, 16, true);
  data.setUint16(20, 1, true);
  data.setUint16(22, 1, true);
  data.setUint32(24, sampleRate, true);
  data.setUint32(28, 2 * sampleRate, true);
  data.setUint16(32, 2, true);
  data.setUint16(34, 16, true);
  tag(36, 'data');
  data.setUint32(40, bytes, true);
  for (let i = 0; i < samples.length; i++) {
    const v = Math.max(-1, Math.min(1, samples[i]));
    data.setInt16(44 + 2 * i, Math.round(v * (v < 0 ? 32768 : 32767)), true);
  }
  return new Blob([data.buffer], { type: 'audio/wav' });
}

// Self-contained, local AudioWorklet VAD:
// 20 ms frames, 320 ms circular pre-roll, fast 460 ms end-of-speech cutoff (keeping 100 ms trailing silence)
// so short commands ("открой Safari", "стоп") dispatch immediately without stalling.
const PROCESSOR = `
class CommandMic extends AudioWorkletProcessor {
  constructor() {
    super();
    this.frame = new Float32Array(sampleRate / 50);
    this.pre = new Float32Array(this.frame.length * 16);
    this.pos = this.head = this.used = this.onset = 0;
    this.noise = 0.003;
    this.recording = null;
  }

  process(inputs) {
    const samples = inputs[0]?.[0];
    if (!samples) return true;
    for (let i = 0; i < samples.length; i++) {
      this.frame[this.pos++] = samples[i];
      if (this.pos === this.frame.length) {
        this.pos = 0;
        if (!this.consume()) return false;
      }
    }
    return true;
  }

  consume() {
    const f = this.frame;
    let sum = 0, power = 0, crossings = 0;
    for (let i = 0; i < f.length; i++) {
      sum += f[i];
      power += f[i] * f[i];
      if (i && f[i] * f[i-1] < 0) crossings++;
    }
    const rms = Math.sqrt(Math.max(0, power / f.length - (sum / f.length) ** 2));
    const threshold = this.recording ? Math.max(0.003, this.noise * 1.8) : Math.max(0.006, this.noise * 3);
    const voiced = rms >= threshold && crossings < f.length * 0.4;
    if (!this.recording) {
      this.pre.set(f, this.head);
      this.head = (this.head + f.length) % this.pre.length;
      this.used = Math.min(this.used + f.length, this.pre.length);
      if (!voiced) {
        this.onset = 0;
        this.noise += (Math.min(0.04, rms) - this.noise) * 0.05;
        return true;
      }
      if (++this.onset < 3) return true;
      this.storage ??= new Float32Array(sampleRate * ${LIMIT_SECONDS});
      this.recording = this.storage;
      const start = this.used === this.pre.length ? this.head : 0;
      this.recording.set(this.pre.subarray(start, this.used));
      this.recording.set(this.pre.subarray(0, start), this.used - start);
      this.length = this.used;
      this.pre.fill(0);
      this.head = this.used = this.onset = this.quiet = 0;
      this.voiced = 3;
      return true;
    }

    if (this.length + f.length <= this.recording.length) {
      this.recording.set(f, this.length);
    } else if (voiced) {
      this.recording.fill(0);
      this.recording = null;
      this.port.postMessage('too-long');
      return false;
    }
    this.length += f.length;
    if (voiced) {
      this.quiet = 0;
      if (++this.voiced === 7) this.port.postMessage('speaking');
    } else if (++this.quiet === 23) {
      // Wait 460 ms of quiet, retain 100 ms of trailing silence in the WAV.
      if (this.voiced >= 7) {
        const pcm = this.recording.slice(0, Math.max(0, this.length - 18 * f.length));
        this.port.postMessage(pcm, [pcm.buffer]);
      }
      this.recording.fill(0, 0, this.length);
      this.recording = null;
    }
    return true;
  }
}
registerProcessor('hx-command-mic', CommandMic);
`;

export async function listenCommands({
  signal,
  onSpeech,
  onState,
  onError,
  deviceId,
}: ICommandMic): Promise<void> {
  signal.throwIfAborted();
  let stream: MediaStream | undefined;
  let track: MediaStreamTrack | undefined;
  let ctx: AudioContext | undefined;
  let src: MediaStreamAudioSourceNode | undefined;
  let node: AudioWorkletNode | undefined;
  let url: string | undefined;
  let stopped = false;
  let rejectStart: ((reason: unknown) => void) | undefined;
  const interrupted = new Promise<never>((_, reject) => {
    rejectStart = reject;
  });
  const timer = setTimeout(
    () => fail(new DOMException('Microphone startup timed out', 'TimeoutError')),
    SETUP_TIMEOUT,
  );
  function close() {
    stopped = true;
    clearTimeout(timer);
    signal.removeEventListener('abort', abort);
    track?.removeEventListener('ended', ended);
    track?.removeEventListener('mute', ended);
    if (node) {
      node.onprocessorerror = null;
      node.port.onmessage = null;
      node.port.close();
      node.disconnect();
    }
    src?.disconnect();
    for (const t of stream?.getTracks() ?? []) t.stop();
    if (ctx) {
      ctx.onstatechange = null;
      void ctx.close().catch(() => undefined);
    }
    if (url) URL.revokeObjectURL(url);
    url = undefined;
  }
  function abort() {
    if (stopped) return;
    close();
    rejectStart?.(signal.reason);
  }
  function fail(error: unknown) {
    if (stopped) return;
    close();
    if (rejectStart) rejectStart(error);
    else onError(error);
  }
  function ended() {
    fail(new DOMException('Microphone input stopped', 'NotReadableError'));
  }

  async function start() {
    const granted = await navigator.mediaDevices.getUserMedia({
      audio: {
        channelCount: 1,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
        ...(deviceId ? { deviceId: { exact: deviceId } } : {}),
      },
    });
    if (stopped) {
      granted.getTracks().forEach((t) => t.stop());
      return;
    }
    stream = granted;
    track = stream.getAudioTracks()[0];
    if (!track || track.readyState === 'ended') return ended();
    track.addEventListener('ended', ended);
    track.addEventListener('mute', ended);
    ctx = new AudioContext({ sampleRate: RATE, latencyHint: 'balanced' });
    url = URL.createObjectURL(new Blob([PROCESSOR], { type: 'text/javascript' }));
    await ctx.audioWorklet.addModule(url);
    if (stopped) return;
    URL.revokeObjectURL(url);
    url = undefined;
    await ctx.resume();
    if (stopped) return;
    if (ctx.state !== 'running' || ctx.sampleRate !== RATE) return ended();
    const context = ctx;
    ctx.onstatechange = () => {
      if (context.state !== 'running') ended();
    };
    src = ctx.createMediaStreamSource(stream);
    node = new AudioWorkletNode(ctx, 'hx-command-mic', {
      numberOfInputs: 1,
      numberOfOutputs: 1,
      channelCount: 1,
      channelCountMode: 'explicit',
      outputChannelCount: [1],
    });
    node.onprocessorerror = ended;
    node.port.onmessage = ({ data }: MessageEvent<unknown>) => {
      if (stopped) return;
      try {
        if (data === 'too-long') return fail(new DOMException('Command exceeds 45 seconds', 'TimeoutError'));
        if (data === 'speaking') return onState('speaking');
        if (!(data instanceof Float32Array)) return ended();
        try {
          const audio = wavBlob(data, RATE);
          onState('listening');
          if (!stopped) onSpeech(audio);
        } finally {
          data.fill(0);
        }
      } catch (error) {
        fail(error);
      }
    };
    src.connect(node);
    // The processor writes no output. Connecting the silent output keeps
    // audio rendering active without sending the microphone to speakers.
    node.connect(ctx.destination);
    onState('listening');
  }

  signal.addEventListener('abort', abort, { once: true });
  try {
    await Promise.race([start(), interrupted]);
    signal.throwIfAborted();
  } catch (error) {
    if (!stopped) close();
    throw error;
  } finally {
    clearTimeout(timer);
    rejectStart = undefined;
  }
}
