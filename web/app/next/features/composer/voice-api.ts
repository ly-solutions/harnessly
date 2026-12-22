// Voice over v2 (POST /api/v2/voice): a whole recording in, what was said out — "" for silence. The machine recognizes it
// piece by piece with the person's engine and may take up to its five minutes for a long one, so the page waits
// a little longer than that.
import { wordedPage } from '@/next/core/net/worded';
import {
  parsePage,
  parseRefusal,
  VOICE_REASONS,
  type MachineId,
  type RefuseCode,
  type VoiceReason,
} from '@/next/protocol/v2';
import type { TDictationLang } from '@/next/stores/voice';

const RECOGNIZE_MS = 310_000;

export const readVoiceReason = (v: unknown): VoiceReason | null =>
  VOICE_REASONS.find((reason) => reason === v) ?? null;

// A refusal of the voice page may carry why the recording failed, worded for the person (no key for the picked model,
// a recording the decoder cannot read); without it the page says its own words for the code. `reason` is why the ChatGPT
// plan did not recognize; one this page does not know is left out.
export const readVoiceRefusal = (
  v: unknown,
): { code: RefuseCode; message: string; reason: VoiceReason | null } => {
  const body = v !== null && typeof v === 'object' ? { ...(v as Record<string, unknown>) } : {};
  const message = typeof body.message === 'string' ? body.message : '';
  const reason = readVoiceReason(body.reason);
  delete body.message;
  delete body.reason;
  return { code: parseRefusal(body).code, message, reason };
};

export const transcribe = (m: MachineId, recording: Blob, lang: TDictationLang, signal: AbortSignal) =>
  wordedPage(m, `/voice?lang=${lang}&caps=voicereason`, parsePage.voice, readVoiceRefusal, {
    method: 'POST',
    body: recording,
    signal,
    timeoutMs: RECOGNIZE_MS,
  });
