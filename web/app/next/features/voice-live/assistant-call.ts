// The assistant's talk started from an agent chat (docs/voice-assistant.md «Migration»): with the switch on,
// a chat's voice button asks for the assistant with that chat in focus; the voice layer mounts the assistant's voice
// for the machine, which takes the ask and starts. There is one assistant's talk at a time.
import { useSyncExternalStore } from 'react';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import type { TVoiceRoute } from './api';
import type { IWakeClip } from './wake-audio';

export interface IAssistantClip extends IWakeClip {
  readonly route: TVoiceRoute;
}

export interface IAssistantAsk {
  machine: MachineId;
  /** The chat to put in focus. */
  focus: ConvId | null;
  clip?: IAssistantClip;
  at: number;
}

/** An ask nobody took in this long is dropped (the microphone refused, the layer is gone). */
const ASK_MS = 20_000;

let pending: IAssistantAsk | null = null;
/** The chat in the assistant's focus while its talk goes on (the plaque in that chat's field). */
let focusNow: ConvId | null = null;
const listeners = new Set<() => void>();
const emit = () => {
  for (const l of [...listeners]) l();
};
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

/** Asks for the assistant's talk with this chat in focus (it joins the talk if one goes on). */
export const askAssistant = (machine: MachineId, focus: ConvId | null, clip?: IAssistantClip) => {
  pending?.clip?.cancel();
  const ask = { machine, focus, at: Date.now(), ...(clip ? { clip } : {}) };
  pending = ask;
  emit();
  window.setTimeout(() => {
    if (pending !== ask) return;
    pending = null;
    clip?.cancel();
    emit();
  }, ASK_MS);
};

/** The ask waiting to be taken, for the layer (it mounts the assistant's voice for its machine). */
export const useAssistantAsk = (): IAssistantAsk | null =>
  useSyncExternalStore(
    subscribe,
    () => pending,
    () => null,
  );

/** The assistant's voice is up: the ask is done with. */
export const doneAssistantAsk = (ask: IAssistantAsk) => {
  if (pending !== ask) return;
  pending = null;
  emit();
};

export const setAssistantFocusNow = (conv: ConvId | null) => {
  if (focusNow === conv) return;
  focusNow = conv;
  emit();
};

export const useAssistantFocusNow = (): ConvId | null =>
  useSyncExternalStore(
    subscribe,
    () => focusNow,
    () => null,
  );

/** Which voice a chat's field gets. */
export const DOCK_VOICE = {
  /** The assistant's own talk (its screen). */
  assistant: 'assistant',
  /** A ChatGPT talk's voice. */
  gpt: 'gpt',
  /** The voice inside the chat, as before the assistant. */
  agent: 'agent',
  /** The button that starts the assistant with this chat in focus. */
  button: 'button',
} as const;
export type TDockVoice = (typeof DOCK_VOICE)[keyof typeof DOCK_VOICE];

export interface IDockVoiceIn {
  isAssistant: boolean;
  isGpt: boolean;
  /** The switch of the settings. */
  assistantOn: boolean;
  /** A board or a file open for quick edits beside the chat (Sinopia): its voice stays the old one. */
  overBoard: boolean;
  /** This chat's own old talk goes on: it is not cut. */
  ownTalk: boolean;
}

export const dockVoice = (v: IDockVoiceIn): TDockVoice => {
  if (v.isAssistant) return DOCK_VOICE.assistant;
  if (v.isGpt) return DOCK_VOICE.gpt;
  if (!v.assistantOn || v.overBoard || v.ownTalk) return DOCK_VOICE.agent;
  return DOCK_VOICE.button;
};
