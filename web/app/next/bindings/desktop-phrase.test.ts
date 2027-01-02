import { it, expect, vi } from 'vitest';
import { assistantClip } from './desktop-phrase';
it('rejects a delayed connection rather than transmitting a partial request', async () => {
  vi.useFakeTimers();
  try {
    const grant = { id: 'fixture', route: 'gemini', machine: 'm', chat: 'c' } as const;
    const speech = { sampleRate: 16000, consent: grant.id, samples: new Float32Array(128000).fill(0.4) };
    const request = assistantClip(
      grant,
      speech,
      () => true,
      async () => {
        vi.advanceTimersByTime(9000);
        return true;
      },
    );
    vi.advanceTimersByTime(4000);
    expect(await request.take()).toBeNull();
    expect(speech.samples.every((x) => x === 0)).toBe(true);
    expect(request.signal.aborted).toBe(true);
  } finally {
    vi.useRealTimers();
  }
});
