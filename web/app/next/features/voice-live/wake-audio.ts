/** A single consented utterance. take transfers ownership of its samples to the caller. */
export interface IWakeClip {
  readonly sampleRate: number;
  readonly signal: AbortSignal;
  take(): Promise<Float32Array | null>;
  cancel(): void;
}

/** One silent outbound track, then the clip, then the microphone. Never connects to speakers.
 * Attach the mic before signalling transport connection. The caller owns the mic and context. */
export function createWakeAudio(ctx: AudioContext, clip: IWakeClip, failed: (withdrawn: boolean) => void) {
  const rate = clip.sampleRate;
  if (clip.signal.aborted || !Number.isInteger(rate) || rate < 8000 || rate > 96000)
    throw new Error('Invalid wake clip');
  const output = ctx.createMediaStreamDestination();
  output.channelCount = 1;
  let mic: MediaStreamAudioSourceNode | undefined;
  let track: MediaStreamTrack | undefined;
  let source: AudioBufferSourceNode | undefined;
  let buffer: AudioBuffer | undefined;
  let ready = false;
  let connected = false;
  let started = false;
  let closed = false;
  let finished = false;
  let timer: ReturnType<typeof setTimeout>;

  const release = () => {
    clearTimeout(timer);
    clip.signal.removeEventListener('abort', fail);
    track?.removeEventListener('ended', fail);
    track?.removeEventListener('mute', fail);
    if (source) {
      source.onended = null;
      source.disconnect();
      if (!finished) source.stop();
      source = undefined;
    }
    buffer?.getChannelData(0).fill(0);
    buffer = undefined;
    if (!clip.signal.aborted) clip.cancel();
  };

  function close() {
    if (closed) return;
    closed = true;
    if (!finished) release();
    mic?.disconnect();
    for (const t of output.stream.getTracks()) t.stop();
  }

  function fail() {
    if (closed || finished) return;
    const withdrawn = clip.signal.aborted && clip.signal.reason !== 'expired';
    close();
    failed(withdrawn);
  }

  const play = async () => {
    if (closed || started || !ready || !connected) return;
    started = true;
    clearTimeout(timer);
    // Leave room for the native check and a full eight seconds of audio.
    const deadline = performance.now() + 10_000;
    timer = setTimeout(fail, 10_000);
    try {
      if (!mic || !track) return fail();
      if (ctx.state === 'suspended') await ctx.resume();
      if (closed) return;
      if (ctx.state !== 'running' || performance.now() >= deadline) return fail();
      const samples = await clip.take();
      try {
        if (closed) return;
        if (
          !samples?.length ||
          samples.length > rate * 8 ||
          performance.now() + (samples.length * 1000) / rate > deadline ||
          clip.signal.aborted ||
          ctx.state !== 'running'
        )
          return fail();
        buffer = ctx.createBuffer(1, samples.length, rate);
        buffer.getChannelData(0).set(samples);
      } finally {
        // Also erase late results after cancellation during the native check.
        samples?.fill(0);
      }
      const node = ctx.createBufferSource();
      node.buffer = buffer;
      node.connect(output);
      node.onended = () => {
        if (closed || finished) return;
        if (
          !mic ||
          !track?.enabled ||
          track.muted ||
          track.readyState === 'ended' ||
          performance.now() > deadline
        )
          return fail();
        try {
          mic.connect(output);
        } catch {
          return fail();
        }
        finished = true;
        release();
      };
      node.start();
      source = node;
    } catch {
      fail();
    }
  };

  timer = setTimeout(fail, 15_000);
  clip.signal.addEventListener('abort', fail, { once: true });
  return {
    stream: output.stream,
    get pending() {
      return !finished && !closed;
    },
    attach(stream: MediaStream) {
      if (closed || mic) return;
      track = stream.getAudioTracks()[0];
      if (!track?.enabled || track.muted || track.readyState === 'ended') return fail();
      track.addEventListener('ended', fail);
      track.addEventListener('mute', fail);
      mic = ctx.createMediaStreamSource(stream);
    },
    ready() {
      ready = true;
      void play();
    },
    connected() {
      connected = true;
      void play();
    },
    close,
  };
}
