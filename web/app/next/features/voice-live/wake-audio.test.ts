import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createWakeAudio, type IWakeClip } from './wake-audio';

const fixture = (sampleRate = 16000, samples = new Float32Array([0.75, -0.5])) => {
  const controller = new AbortController();
  const clip = {
    sampleRate,
    signal: controller.signal,
    take: vi.fn<IWakeClip['take']>(async () => samples),
    cancel: vi.fn(() => controller.abort()),
  };
  const failed = vi.fn();
  const track = Object.assign(new EventTarget(), { enabled: true });
  const mic = { getAudioTracks: () => [track] } as unknown as MediaStream;
  const outputTrack = { stop: vi.fn() };
  const output = { stream: { getTracks: () => [outputTrack] } };
  const input = { connect: vi.fn(), disconnect: vi.fn() };
  const source = {
    start: vi.fn(),
    stop: vi.fn(),
    connect: vi.fn(),
    disconnect: vi.fn(),
    onended: null as (() => void) | null,
  };
  const data = new Float32Array(samples.length);
  const buffer = { getChannelData: () => data };
  const ctx = {
    state: 'running',
    createMediaStreamDestination: () => output,
    createMediaStreamSource: () => input,
    createBufferSource: () => source,
    createBuffer: vi.fn(() => buffer),
  };
  const wake = createWakeAudio(ctx as unknown as AudioContext, clip, failed);
  wake.attach(mic);
  return { wake, clip, controller, track, output, outputTrack, input, source, samples, data, ctx, failed };
};

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

describe('one-shot wake audio input', () => {
  it.each([8000, 44100, 96000])('plays mono at %i Hz, then joins only the mic', async (rate) => {
    const { wake, clip, input, output, source, data, samples, ctx, failed, outputTrack } = fixture(rate);
    expect(wake.stream).toBe(output.stream);
    wake.ready();
    wake.ready();
    expect(clip.take).not.toHaveBeenCalled();
    wake.connected();
    wake.connected();
    await Promise.resolve();
    expect(ctx.createBuffer).toHaveBeenCalledWith(1, 2, rate);
    expect([...samples]).toEqual([0, 0]);
    expect([...data]).toEqual([0.75, -0.5]);
    expect(source.connect).toHaveBeenCalledExactlyOnceWith(output);
    expect(source.start).toHaveBeenCalledOnce();
    expect(input.connect).not.toHaveBeenCalled();
    source.onended!();
    expect(clip.cancel).toHaveBeenCalledOnce();
    expect(failed).not.toHaveBeenCalled();
    expect(wake.pending).toBe(false);
    expect([...data]).toEqual([0, 0]);
    expect(input.connect).toHaveBeenCalledExactlyOnceWith(output);
    wake.ready();
    wake.connected();
    vi.advanceTimersByTime(30000);
    expect(clip.take).toHaveBeenCalledOnce();
    expect(outputTrack.stop).not.toHaveBeenCalled();
    wake.close();
    wake.close();
    expect(input.disconnect).toHaveBeenCalledOnce();
    expect(outputTrack.stop).toHaveBeenCalledOnce();
    expect(clip.cancel).toHaveBeenCalledOnce();
  });

  it('wipes a late result without starting playback after abort', async () => {
    const { wake, clip, controller, samples, source, failed } = fixture();
    let resolve!: (data: Float32Array) => void;
    clip.take.mockReturnValueOnce(
      new Promise<Float32Array>((done) => {
        resolve = done;
      }),
    );
    wake.connected();
    expect(clip.take).not.toHaveBeenCalled();
    wake.ready();
    controller.abort();
    resolve(samples);
    await Promise.resolve();
    expect([...samples]).toEqual([0, 0]);
    expect(source.start).not.toHaveBeenCalled();
    expect(failed).toHaveBeenCalledOnce();
  });

  it('cancels without connecting the mic if native consent is no longer valid', async () => {
    const { wake, clip, failed, input, source } = fixture();
    clip.take.mockResolvedValueOnce(null);
    wake.connected();
    wake.ready();
    await Promise.resolve();
    expect(failed).toHaveBeenCalledOnce();
    expect(input.connect).not.toHaveBeenCalled();
    expect(source.start).not.toHaveBeenCalled();
  });

  it.each(['abort', 'timeout', 'mute', 'ended'])('stops on %s and ignores late ended', async (reason) => {
    const { wake, controller, track, source, data, input, failed } = fixture();
    wake.connected();
    wake.ready();
    await Promise.resolve();
    const ended = source.onended!;
    if (reason === 'abort') controller.abort();
    else if (reason === 'timeout') vi.advanceTimersByTime(10001);
    else track.dispatchEvent(new Event(reason));
    ended();
    expect(source.stop).toHaveBeenCalledOnce();
    expect([...data]).toEqual([0, 0]);
    expect(input.connect).not.toHaveBeenCalled();
    expect(failed).toHaveBeenCalledOnce();
  });

  it.each([7999, 96001, NaN])('rejects invalid rate %s', (rate) => {
    expect(() => fixture(rate)).toThrow();
  });

  it.each([0, 64001])('rejects %i samples at 8 kHz', async (length) => {
    const { wake, failed, source } = fixture(8000, new Float32Array(length));
    wake.connected();
    wake.ready();
    await Promise.resolve();
    expect(failed).toHaveBeenCalledOnce();
    expect(source.start).not.toHaveBeenCalled();
  });
});
