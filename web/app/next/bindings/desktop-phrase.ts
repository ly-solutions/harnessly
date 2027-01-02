import type { TVoiceRoute } from '@/next/features/voice-live/api';
import type { IWakeSpeech } from '@/next/features/voice-live/wake';
import type { IAssistantClip } from '@/next/features/voice-live/assistant-call';

export type PhraseAccess = { id: string; chat: string; machine: string; route: TVoiceRoute };

export const phraseAccess = (input: unknown): PhraseAccess | null => {
  if (!input || typeof input !== 'object') return null;
  const { id, chat, machine, route } = input as Partial<PhraseAccess>;
  if (
    typeof id !== 'string' ||
    !/^[a-f0-9-]{36}$/i.test(id) ||
    !chat ||
    typeof chat !== 'string' ||
    !machine ||
    typeof machine !== 'string' ||
    (route !== 'key' && route !== 'subscription' && route !== 'gemini')
  )
    return null;
  return { id, chat, machine, route };
};

// PCM never enters an event, the native bridge or application storage. Keep it
// in the closure of this one call and refuse concurrent and subsequent takes.
export function assistantClip(
  grant: PhraseAccess,
  speech: IWakeSpeech,
  current: () => boolean,
  approve: () => Promise<boolean>,
): IAssistantClip {
  const { samples, sampleRate, consent } = speech;
  let claimed = false;
  const controller = new AbortController();
  const { signal } = controller;
  const deadline = Date.now() + 20_000;
  const cancel = (reason?: 'expired') => {
    clearTimeout(timer);
    samples.fill(0);
    controller.abort(reason);
  };
  const timer = setTimeout(() => cancel('expired'), 20_000);
  // Check again after the local prompt. Do not begin a phrase that cannot finish.
  const valid = () =>
    !signal.aborted && Date.now() + (1000 * samples.length) / sampleRate + 500 < deadline && current();
  async function take() {
    if (claimed) return null;
    claimed = true;
    try {
      if (valid() && (await approve()) && valid()) {
        // The Web Audio transport owns the playback deadline once it takes the samples.
        clearTimeout(timer);
        return samples;
      }
    } catch {
      /* A missing local decision ends the handoff. */
    }
    cancel();
    return null;
  }
  if (
    consent !== grant.id ||
    !Number.isInteger(sampleRate) ||
    sampleRate < 8000 ||
    sampleRate > 96000 ||
    !samples.length ||
    samples.length > sampleRate * 8
  )
    cancel();
  return { sampleRate, signal, cancel, take, route: grant.route };
}
