// Dictation by the ChatGPT plan and the voice talk run on the sign-in of Codex on a machine. Where it is missing or
// refused, the place that needs it opens one sheet with that sign-in (bindings/voice-login-sheet.tsx), and what waits for
// a sign-in (a kept recording, the settings) hears that there is a new one.
import { createKeyedStore, createStore, useKey, useStore } from '@/next/core/store';
import type { MachineId, VoiceReason } from '@/next/protocol/v2';

export const VOICE_LOGIN = {
  /** There is no sign-in, or it was refused: the dictation cannot go on. */
  missing: 'missing',
  refused: 'refused',
  /** The person came to change the account. */
  change: 'change',
} as const;
export type VoiceLoginWhy = (typeof VOICE_LOGIN)[keyof typeof VOICE_LOGIN];

export interface IVoiceLoginAsk {
  machine: MachineId;
  why: VoiceLoginWhy;
}

const askStore = createStore<IVoiceLoginAsk | null>(null);
const signedIn = createKeyedStore<MachineId, number>();

export const useVoiceLoginAsk = (): IVoiceLoginAsk | null => useStore(askStore);
export const openVoiceLogin = (machine: MachineId, why: VoiceLoginWhy = VOICE_LOGIN.missing) =>
  askStore.set({ machine, why });
export const closeVoiceLogin = () => askStore.set(null);

/** Codex was signed in on the machine from this page just now. */
export const noteVoiceLogin = (machine: MachineId) => signedIn.set(machine, voiceLogins(machine) + 1);
/** How many sign-ins this page has seen on the machine: a change of it is a reason to try again. */
export const voiceLogins = (machine: MachineId): number => signedIn.get(machine) ?? 0;
export const useVoiceLogins = (machine: MachineId | null): number => useKey(signedIn, machine) ?? 0;

/** The sheet's reason for a dictation that failed; null when a sign-in would not help. */
export const loginFor = (reason: VoiceReason | null | undefined): VoiceLoginWhy | null => {
  if (reason === 'no-login') return VOICE_LOGIN.missing;
  return reason === 'login' ? VOICE_LOGIN.refused : null;
};
