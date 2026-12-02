// The voice assistant's routes on a machine (cmd/runtime/routes_assistant.go, HRN-1867, docs/voice-assistant.md): one
// pinned talk of the person's, the chats it runs and the one in focus. The screen (assistant-screen.tsx) and the voice
// (bindings/voice-live-assistant.tsx) both go through here.
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { postJson, runtimeJson } from '@/next/core/net/runtime-json';
import type { ConvId, MachineId } from '@/next/protocol/v2';

/** The voice layer's conv id of the assistant's talk (voice-layer.tsx mounts VoiceLiveAssistant for it). */
export const ASSISTANT_CONV = 'assistant:' as ConvId;
export const isAssistantConv = (conv: string): boolean => conv === ASSISTANT_CONV;

export type TAssistantRole = 'user' | 'assistant' | 'event';
export type TAssistantEvent =
  'created' | 'sent' | 'focused' | 'stopped' | 'done' | 'asked' | 'failed' | 'note';

export interface IAssistantLine {
  id: string;
  at: number;
  role: TAssistantRole;
  text: string;
  kind?: TAssistantEvent;
  /** The chat an event is about. */
  chat?: ConvId;
  /** An event's long part (the prompt sent to an agent): folded in the feed. */
  detail?: string;
}

export type TNewAssistantLine = Omit<IAssistantLine, 'id' | 'at'>;

export interface IAssistantChat {
  conv: ConvId;
  title: string;
  since: number;
}

export interface IAssistantTalk {
  rev: number;
  focus: ConvId | null;
  chats: IAssistantChat[];
  lines: IAssistantLine[];
}

const path = (tail = ''): `/${string}` => platformPath(`/assistant${tail}` as `/${string}`);
const send = (method: 'PUT' | 'DELETE', body?: unknown): RequestInit => ({
  method,
  headers: { 'Content-Type': 'application/json' },
  ...(body === undefined ? {} : { body: JSON.stringify(body) }),
});

export const loadTalk = (m: MachineId, before?: string) =>
  runtimeJson<{ talk: IAssistantTalk }>(
    m,
    before ? (`${path()}?before=${encodeURIComponent(before)}` as `/${string}`) : path(),
  ).then((a) => ({ ...a.talk, chats: a.talk.chats ?? [], lines: a.talk.lines ?? [] }));

export const appendLines = (m: MachineId, lines: TNewAssistantLine[]) =>
  runtimeJson<{ lines: IAssistantLine[]; rev: number }>(m, path('/lines'), postJson({ lines }));

export const clearLines = (m: MachineId) => runtimeJson<{ rev: number }>(m, path('/lines'), send('DELETE'));

export const setFocus = (m: MachineId, conv: ConvId | null) =>
  runtimeJson<{ rev: number }>(m, path('/focus'), send('PUT', { conv }));

export const followChat = (m: MachineId, conv: ConvId, title: string) =>
  runtimeJson<{ rev: number }>(m, path('/chats'), postJson({ conv, title }));

export const unfollowChat = (m: MachineId, conv: ConvId) =>
  runtimeJson<{ rev: number }>(m, path(`/chats/${encodeURIComponent(conv)}`), send('DELETE'));

/** Calls `onChange(rev)` on every change of the talk (another tab, the voice); returns the stop. */
export const watchTalk = (m: MachineId, onChange: (rev: number) => void): (() => void) => {
  const source = new EventSource(runtimePath(path('/stream'), m));
  source.addEventListener('changed', (e) => {
    try {
      const rev = Number((JSON.parse((e as MessageEvent<string>).data) as { rev?: number }).rev);
      if (Number.isFinite(rev)) onChange(rev);
    } catch {
      /* a broken event is skipped; the next one carries the rev too */
    }
  });
  return () => source.close();
};
