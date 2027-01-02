import { describe, it, vi, expect } from 'vitest';
import { wakeCapture, type IWakeSpeech } from './wake';

const words = [
  { word: 'привет', start: 0, end: 0.4, conf: 1 },
  { word: 'хар', start: 0.42, end: 0.7, conf: 0.97 },
  { word: 'несли', start: 0.7, end: 1.125, conf: 1 },
];
const rate = 16000;
function setup() {
  const done = vi.fn<(speech?: IWakeSpeech) => void>();
  const gate = wakeCapture('consent', rate, done);
  gate.feed(new Float32Array(rate).fill(0.9), 0);
  gate.partial();
  gate.feed(new Float32Array(rate / 8).fill(0.8), 0);
  return { gate, done };
}

describe('opt-in continuation of a spoken greeting', () => {
  it('only yields the post-name command after both final recognition and a complete phrase', () => {
    for (const early of [false, true]) {
      const { gate, done } = setup();
      if (early) gate.commit(words, 0);
      gate.feed(new Float32Array(rate / 2).fill(0.25), 0);
      gate.feed(new Float32Array(rate / 2), 500);
      expect(done).not.toHaveBeenCalled();
      gate.feed(new Float32Array(rate / 5), 700);
      if (!early) {
        expect(done).not.toHaveBeenCalled();
        gate.commit(words, 700);
      }
      expect(done).toHaveBeenCalledOnce();
      const clip = done.mock.calls[0]![0]!;
      expect(clip.sampleRate).toBe(rate);
      expect(clip.consent).toBe('consent');
      expect(clip.samples).toHaveLength(rate * 0.65);
      expect(clip.samples.every((x, i) => x === (i < rate / 2 ? 0.25 : 0))).toBe(true);
    }
  });
  it('discards partial matches, speech on cancellation and stalled input', () => {
    vi.useFakeTimers();
    try {
      const { gate, done } = setup();
      gate.feed(new Float32Array(rate), 0);
      vi.advanceTimersByTime(9000);
      gate.feed(new Float32Array(rate), 1000);
      expect(done).not.toHaveBeenCalled();
      const another = setup();
      another.gate.commit(words, 0);
      another.gate.feed(new Float32Array(rate).fill(0.8), 0);
      another.gate.clear();
      another.gate.feed(new Float32Array(rate), 1000);
      expect(another.done).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });
  it('never sends a truncated command, low confidence, missing or misaligned intervals', () => {
    for (const stamp of [
      words,
      undefined,
      words.slice(1),
      [...words.slice(0, 2), { ...words[2]!, end: 0.1 }],
      [...words.slice(0, 2), { ...words[2]!, conf: 0.3 }],
    ]) {
      const { gate, done } = setup();
      gate.commit(stamp, 0);
      gate.feed(new Float32Array(stamp === words ? rate * 8 : rate).fill(0.6), 0);
      gate.feed(new Float32Array(rate), 1000);
      expect(done).toHaveBeenCalledExactlyOnceWith();
    }
  });
  it('keeps the plain wake path for a greeting without a command', () => {
    const { gate, done } = setup();
    gate.commit(words, 0);
    gate.feed(new Float32Array(rate), 1000);
    expect(done).toHaveBeenCalledExactlyOnceWith();
  });
});

it('retains the first syllable when the decoder reports the name 250 ms late and discards the name', () => {
  const ready = vi.fn<(speech?: IWakeSpeech) => void>();
  const gate = wakeCapture('approved', rate, ready);
  gate.feed(new Float32Array(rate).fill(0.8), 0);
  gate.feed(new Float32Array(rate / 8).fill(0.7), 0);
  gate.feed(new Float32Array(rate / 4).fill(0.125), 0);
  gate.partial();
  gate.feed(new Float32Array(rate / 4).fill(0.25), 0);
  gate.commit(words, 0);
  gate.feed(new Float32Array(rate), 1000);
  expect(ready).toHaveBeenCalledOnce();
  const output = ready.mock.calls[0]![0]!.samples;
  expect(output.length).toBe(rate * 0.65);
  expect(output.every((v, i) => v === (i < rate / 4 ? 0.125 : i < rate / 2 ? 0.25 : 0))).toBe(true);
});

it('trims a slowly spoken name using its confirmed end and keeps the following audio', () => {
  const { gate, done } = setup();
  gate.feed(new Float32Array(rate / 2).fill(0.8), 0);
  gate.commit([...words.slice(0, 2), { ...words[2]!, end: 1.625 }], 0);
  gate.feed(new Float32Array(rate / 2).fill(0.25), 0);
  gate.feed(new Float32Array(rate), 1000);
  expect(done).toHaveBeenCalledOnce();
  const clip = done.mock.calls[0]![0]!;
  expect(clip.samples.every((x, i) => x === (i < rate / 2 ? 0.25 : 0))).toBe(true);
});
