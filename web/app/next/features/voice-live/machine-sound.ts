// The sound of a call over the machine: for networks that carry no UDP to the voice's media servers, or
// lose its answers on the way back (a VPN client that tunnels TCP well and UDP badly), the machine holds the peer
// connection and the page sends and gets Opus frames over one WebSocket on its usual HTTPS way to the machine
// (internal/voice/realtime/relay.go). The page encodes the microphone and decodes the voice itself (WebCodecs), so the
// machine forwards frames as they are. Gemini Live uses the same socket with raw mono PCM instead of Opus.

/** One Opus frame: 20 ms at 48 kHz. */
const RATE = 48_000;
const FRAME = 960;
/** Gemini takes 20 ms of little-endian PCM16 at 16 kHz and speaks at 24 kHz. */
const PCM_IN = 16_000;
const PCM_OUT = 24_000;
/** How far ahead of now the voice's sound is played: enough for the network's unevenness, short enough to talk. */
const LEAD_S = 0.08;
/** More queued than this and the oldest is dropped: a network that stalled does not leave the voice lagging. */
const BEHIND_S = 0.5;
/** A socket this full skips the microphone's frames instead of queueing a delay. */
const SEND_BUFFERED = 32 << 10;

export const MACHINE_STATE = {
  connecting: 'connecting',
  connected: 'connected',
  failed: 'failed',
  closed: 'closed',
} as const;
export type TMachineState = (typeof MACHINE_STATE)[keyof typeof MACHINE_STATE];
type TSoundFormat = 'opus' | 'pcm';

export interface IMachineSound {
  /** The voice's sound, for the page's audio element and loudness meter. */
  stream: MediaStream;
  /** Sends an event to the call's data channel (the key route's cancels). */
  send: (event: string) => void;
  open: () => boolean;
  /** What the socket brought so far, for the journal: the machine's last state, text and sound messages counted. */
  seen: () => string;
  /** Lets the sound run again after the browser held it back. */
  resume: () => void;
  /** A paused reader discards even the parts of a PCM answer that arrived ahead of playback. */
  hold?: (on: boolean) => void;
  close: () => void;
}

/** Whether this browser can carry Opus over the machine. PCM needs no WebCodecs. */
export const machineSoundWorks = (): boolean =>
  typeof AudioEncoder !== 'undefined' &&
  typeof AudioDecoder !== 'undefined' &&
  typeof AudioData !== 'undefined' &&
  typeof WebSocket !== 'undefined';

/** Cuts a stream of samples into whole frames; the rest waits for the next samples. */
export const framer = (size: number, onFrame: (frame: Float32Array<ArrayBuffer>) => void) => {
  let buf = new Float32Array(size);
  let at = 0;
  return (samples: Float32Array, muted = false) => {
    // A mute also silences the half-frame already waiting for its other half.
    if (muted) buf.fill(0, 0, at);
    let i = 0;
    while (i < samples.length) {
      const n = Math.min(size - at, samples.length - i);
      if (!muted) buf.set(samples.subarray(i, i + n), at);
      at += n;
      i += n;
      if (at === size) {
        onFrame(buf);
        buf = new Float32Array(size);
        at = 0;
      }
    }
  };
};

/** Gemini can send a whole answer in a burst. Only a real-time Opus packet can be late enough to drop. */
export const nextStart = (queued: number, now: number, format: TSoundFormat = 'opus'): number | null => {
  if (format === 'pcm') return queued > now ? queued : now + LEAD_S;
  if (queued < now + 0.01) return now + LEAD_S;
  if (queued > now + BEHIND_S) return null;
  return queued;
};

/** The tap runs at 48 kHz. Average each group of three samples before reducing to 16 kHz. */
const pcmInput = (frame: Float32Array) => {
  const stride = RATE / PCM_IN;
  const bytes = new ArrayBuffer((frame.length / stride) * 2);
  const view = new DataView(bytes);
  for (let i = 0, offset = 0; i < frame.length; i += stride, offset += 2) {
    const sample = (frame[i] + frame[i + 1] + frame[i + 2]) / stride;
    view.setInt16(offset, Math.max(-32768, Math.min(32767, Math.round(sample * 32768))), true);
  }
  return bytes;
};

const pcmOutput = (bytes: ArrayBuffer) => {
  const view = new DataView(bytes);
  const samples = new Float32Array(Math.floor(bytes.byteLength / 2));
  for (let i = 0; i < samples.length; i++) samples[i] = view.getInt16(2 * i, true) / 32768;
  return samples;
};

const TAP = `class Tap extends AudioWorkletProcessor {
  process(inputs) { const ch = inputs[0] && inputs[0][0]; if (ch) this.port.postMessage(ch.slice(0)); return true; }
}
registerProcessor('hx-mic-tap', Tap);`;

/** Calls on with the microphone's samples as they come: an AudioWorklet, or the old ScriptProcessor where none loads. */
const tapMic = async (ctx: AudioContext, mic: MediaStream, on: (s: Float32Array) => void) => {
  const src = ctx.createMediaStreamSource(mic);
  const sink = ctx.createGain();
  sink.gain.value = 0;
  sink.connect(ctx.destination);
  try {
    const url = URL.createObjectURL(new Blob([TAP], { type: 'text/javascript' }));
    try {
      await ctx.audioWorklet.addModule(url);
    } finally {
      URL.revokeObjectURL(url);
    }
    const node = new AudioWorkletNode(ctx, 'hx-mic-tap', {
      numberOfInputs: 1,
      numberOfOutputs: 1,
      channelCount: 1,
      channelCountMode: 'explicit',
    });
    node.port.onmessage = (e: MessageEvent<Float32Array>) => on(e.data);
    src.connect(node).connect(sink);
    return () => {
      node.port.onmessage = null;
      node.port.close();
      src.disconnect();
      node.disconnect();
      sink.disconnect();
    };
  } catch {
    const node = ctx.createScriptProcessor(1024, 1, 1);
    node.onaudioprocess = (e) => on(e.inputBuffer.getChannelData(0).slice(0));
    src.connect(node).connect(sink);
    return () => {
      node.onaudioprocess = null;
      src.disconnect();
      node.disconnect();
      sink.disconnect();
    };
  }
};

/** Keep all WebCodecs access on the Opus path, including construction and configuration. */
const opusCodec = (ws: WebSocket, play: (samples: Float32Array<ArrayBuffer>, rate: number) => void) => {
  const decoder = new AudioDecoder({
    output: (d) => {
      try {
        const pcm = new Float32Array(d.numberOfFrames);
        d.copyTo(pcm, { planeIndex: 0, format: 'f32-planar' });
        play(pcm, d.sampleRate);
      } finally {
        d.close();
      }
    },
    error: () => undefined,
  });
  let inAt = 0;
  let outAt = 0;
  const encoder = new AudioEncoder({
    output: (chunk) => {
      if (ws.readyState !== WebSocket.OPEN || ws.bufferedAmount > SEND_BUFFERED) return;
      const b = new Uint8Array(chunk.byteLength);
      chunk.copyTo(b);
      ws.send(b);
    },
    error: () => undefined,
  });
  const close = () => {
    for (const c of [encoder, decoder]) if (c.state !== 'closed') c.close();
  };
  try {
    decoder.configure({ codec: 'opus', sampleRate: RATE, numberOfChannels: 1 });
    encoder.configure({
      codec: 'opus',
      sampleRate: RATE,
      numberOfChannels: 1,
      bitrate: 32_000,
      opus: { frameDuration: 20_000, useinbandfec: true },
    } as AudioEncoderConfig);
  } catch (error) {
    close();
    throw error;
  }
  const encode = (frame: Float32Array<ArrayBuffer>) => {
    if (encoder.state !== 'configured') return;
    const data = new AudioData({
      format: 'f32-planar',
      sampleRate: RATE,
      numberOfFrames: FRAME,
      numberOfChannels: 1,
      timestamp: outAt,
      data: frame,
    });
    outAt += (FRAME / RATE) * 1e6;
    try {
      encoder.encode(data);
    } finally {
      data.close();
    }
  };
  const decode = (data: ArrayBuffer) => {
    if (decoder.state !== 'configured') return;
    decoder.decode(new EncodedAudioChunk({ type: 'key', timestamp: inAt, data }));
    inAt += (FRAME / RATE) * 1e6;
  };
  return { encode, decode, close };
};

/** Joins the audio socket. The call owns the microphone, the returned sound owns the output stream. */
export const joinMachineSound = (
  url: string,
  mic: MediaStream,
  on: {
    state: (s: TMachineState) => void;
    event: (data: string) => void;
    /** A connected socket can precede worklet installation. Wait for a real capture frame. */
    inputReady?: () => void;
    /** True when Gemini acknowledged an interruption, false with the first sound of the next reply. */
    interrupted?: (cut: boolean) => void;
  },
  format: TSoundFormat = 'opus',
): IMachineSound => {
  const ctx = new AudioContext({ sampleRate: RATE, latencyHint: 'interactive' });
  let closed = false;
  let held = false;
  let interrupted = false;
  let untap = () => undefined as void;
  let socket: WebSocket | undefined;
  let output: MediaStream | undefined;
  let opus: ReturnType<typeof opusCodec> | undefined;
  let queued = 0;
  const playing = new Set<AudioBufferSourceNode>();
  const clear = () => {
    queued = 0;
    for (const src of playing) {
      src.onended = null;
      src.stop();
      src.disconnect();
    }
    playing.clear();
  };
  const close = () => {
    if (closed) return;
    closed = true;
    untap();
    clear();
    socket?.close();
    opus?.close();
    for (const track of output?.getTracks() ?? []) track.stop();
    void ctx.close();
  };
  try {
    const dest = ctx.createMediaStreamDestination();
    output = dest.stream;
    const play = (samples: Float32Array<ArrayBuffer>, rate: number) => {
      if (closed || held || !samples.length) return;
      const at = nextStart(queued, ctx.currentTime, format);
      if (at === null) return;
      const buf = ctx.createBuffer(1, samples.length, rate);
      buf.copyToChannel(samples, 0);
      const src = ctx.createBufferSource();
      src.buffer = buf;
      src.connect(dest);
      src.onended = () => playing.delete(src);
      src.start(at);
      playing.add(src);
      queued = at + buf.duration;
      if (interrupted) {
        interrupted = false;
        on.interrupted?.(false);
      }
    };
    const ws = new WebSocket(url);
    socket = ws;
    ws.binaryType = 'arraybuffer';
    if (format === 'opus') opus = opusCodec(ws, play);
    let last = 'none';
    let texts = 0;
    let frames = 0;
    ws.addEventListener('message', (m: MessageEvent<ArrayBuffer | string>) => {
      if (closed) return;
      if (typeof m.data === 'string') {
        texts++;
        const type = (() => {
          try {
            return JSON.parse(m.data) as { type?: string; state?: TMachineState };
          } catch {
            return {};
          }
        })();
        if (type.type === 'relay.state' && type.state) {
          last = type.state;
          on.state(type.state);
        } else if (format === 'pcm' && type.type === 'relay.interrupted') {
          clear();
          interrupted = true;
          on.interrupted?.(true);
        } else on.event(m.data);
        return;
      }
      frames++;
      if (opus) opus.decode(m.data);
      else if (!held) play(pcmOutput(m.data), PCM_OUT);
    });
    ws.addEventListener('close', () => {
      if (!closed) on.state(MACHINE_STATE.closed);
    });

    const [track] = mic.getAudioTracks();
    let inputReady = on.inputReady;
    const toFrames = framer(FRAME, (frame) => {
      if (closed) return;
      if (opus) return opus.encode(frame);
      if (ws.readyState !== WebSocket.OPEN || ws.bufferedAmount > SEND_BUFFERED) return;
      ws.send(pcmInput(frame));
    });
    // Give the call ownership of close() immediately, even while the worklet module is still loading.
    void tapMic(ctx, mic, (samples) => {
      if (closed) return;
      if (!opus && last !== MACHINE_STATE.connected) return;
      if (
        inputReady &&
        samples.length &&
        track.enabled &&
        last === MACHINE_STATE.connected &&
        ws.readyState === WebSocket.OPEN &&
        ws.bufferedAmount <= SEND_BUFFERED
      ) {
        const notify = inputReady;
        inputReady = undefined;
        notify();
      }
      // Silence keeps server VAD running even if the browser still delivers samples captured before mute.
      toFrames(samples, !opus && !track.enabled);
    }).then(
      (release) => {
        if (closed) release();
        else untap = release;
      },
      () => {
        if (closed) return;
        close();
        on.state(MACHINE_STATE.failed);
      },
    );
    if (ctx.state === 'suspended') void ctx.resume();
    return {
      stream: dest.stream,
      send: (event) => {
        if (!closed && ws.readyState === WebSocket.OPEN) ws.send(event);
      },
      open: () => !closed && ws.readyState === WebSocket.OPEN,
      seen: () => `machine=${last} texts=${texts} frames=${frames}`,
      resume: () => void ctx.resume(),
      hold: (on) => {
        if (format !== 'pcm') return;
        held = on;
        if (on) clear();
      },
      close,
    };
  } catch (error) {
    close();
    throw error;
  }
};

const PREFER_KEY = 'harnessly.voice.overMachine';
/** How long a device that needed the machine goes there first, before it tries the direct way again. */
const PREFER_MS = 3 * 24 * 3600_000;

/** Whether this device's last call needed the machine (not long ago). */
export const prefersMachine = (now = Date.now()): boolean => {
  try {
    const at = Number(localStorage.getItem(PREFER_KEY));
    return at > 0 && now - at < PREFER_MS;
  } catch {
    return false;
  }
};

/** Remembers on this device that its calls go over the machine (true) or the direct way again (false). */
export const preferMachine = (on: boolean, now = Date.now()) => {
  try {
    if (on) localStorage.setItem(PREFER_KEY, String(now));
    else localStorage.removeItem(PREFER_KEY);
  } catch {
    // A private window keeps nothing: the next call tries the direct way first again.
  }
};
