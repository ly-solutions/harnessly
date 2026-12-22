// The assistant's talk on the page (docs/voice-assistant.md): the talk of each machine read from the runtime
// and kept current by its stream, the live partial line of the voice, whether a call is on, and the handler of typed
// text. Plain external stores read through useSyncExternalStore: the screen, the sidebar row and the voice
// (bindings/voice-live-assistant.tsx) all lean on this file.
import { useEffect, useSyncExternalStore, type ReactNode } from 'react';
import { appendLines, loadTalk, watchTalk } from '@/next/features/assistant/api';
import type { IAssistantLine, IAssistantTalk, TNewAssistantLine } from '@/next/features/assistant/api';
import type { MachineId } from '@/next/protocol/v2';

const EMPTY: IAssistantTalk = { rev: 0, focus: null, chats: [], lines: [] };

interface ITalkEntry {
  talk: IAssistantTalk;
  /** The talk has been read at least once. */
  loaded: boolean;
  /** The last read did not come through. */
  failed: boolean;
  /** Older lines are all read (a read with `before` brought none). */
  complete: boolean;
}

const NONE: ITalkEntry = { talk: EMPTY, loaded: false, failed: false, complete: false };
const entries = new Map<string, ITalkEntry>();
const listeners = new Set<() => void>();
const emit = (): void => {
  for (const l of [...listeners]) l();
};
const subscribe = (l: () => void): (() => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};
const entryOf = (m: string): ITalkEntry => entries.get(m) ?? NONE;
const put = (m: string, patch: Partial<ITalkEntry>): void => {
  entries.set(m, { ...entryOf(m), ...patch });
  emit();
};
const isLocal = (l: IAssistantLine): boolean => l.id.startsWith('local:');

/** Reads the talk anew (the newest lines); older lines already read stay in front of them. */
export const loadAssistantTalk = async (m: MachineId): Promise<void> => {
  const talk = await loadTalk(m).catch((err: unknown) => {
    put(m, { failed: true });
    throw err;
  });
  const first = talk.lines[0]?.at ?? Infinity;
  const ids = new Set(talk.lines.map((l) => l.id));
  const older = entryOf(m).talk.lines.filter((l) => !isLocal(l) && !ids.has(l.id) && l.at < first);
  put(m, { talk: { ...talk, lines: [...older, ...talk.lines] }, loaded: true, failed: false });
};

/** Reads one page of older lines (before the oldest known) and puts them in front. */
export const loadOlderLines = async (m: MachineId): Promise<void> => {
  const first = entryOf(m).talk.lines.find((l) => !isLocal(l));
  if (!first || entryOf(m).complete) return;
  const page = await loadTalk(m, first.id);
  const prev = entryOf(m);
  const ids = new Set(prev.talk.lines.map((l) => l.id));
  const fresh = page.lines.filter((l) => !ids.has(l.id));
  put(m, { talk: { ...prev.talk, lines: [...fresh, ...prev.talk.lines] }, complete: fresh.length === 0 });
};

/** Keeps the talk of a machine current: reads it, and again on each new rev the stream tells; returns the stop. */
export const watchAssistantTalk = (m: MachineId): (() => void) => {
  let stopped = false;
  const read = (): void => {
    loadAssistantTalk(m).catch(() => undefined);
  };
  read();
  const stop = watchTalk(m, (rev) => {
    if (!stopped && rev !== entryOf(m).talk.rev) read();
  });
  return () => {
    stopped = true;
    stop();
  };
};

/** The talk of a machine, kept current while the caller is mounted. */
export const useAssistantTalk = (
  m: MachineId | null | undefined,
): IAssistantTalk & { loaded: boolean; failed: boolean; complete: boolean } => {
  useEffect(() => (m ? watchAssistantTalk(m) : undefined), [m]);
  const e = useSyncExternalStore(subscribe, () => (m ? entryOf(m) : NONE));
  return { ...e.talk, loaded: e.loaded, failed: e.failed, complete: e.complete };
};

let localSeq = 0;
/**
 * Puts lines into the talk at once (the person's words, an answer) and sends them to the runtime. The runtime's lines
 * replace the local copies; a failed send takes them back out and gives false.
 */
export const appendToTalk = async (m: MachineId, lines: TNewAssistantLine[]): Promise<boolean> => {
  const at = Date.now();
  const local: IAssistantLine[] = lines.map((l) => ({ ...l, id: `local:${++localSeq}`, at }));
  put(m, { talk: { ...entryOf(m).talk, lines: [...entryOf(m).talk.lines, ...local] } });
  try {
    const res = await appendLines(m, lines);
    const cur = entryOf(m);
    const rest = cur.talk.lines.filter((l) => !local.includes(l) && !res.lines.some((r) => r.id === l.id));
    put(m, { talk: { ...cur.talk, rev: Math.max(cur.talk.rev, res.rev), lines: [...rest, ...res.lines] } });
    return true;
  } catch {
    const cur = entryOf(m);
    put(m, { talk: { ...cur.talk, lines: cur.talk.lines.filter((l) => !local.includes(l)) } });
    return false;
  }
};

// The live line: what is being said now, before it is a line of the talk.
export interface ILiveLine {
  role: 'user' | 'assistant';
  text: string;
}
let live: ILiveLine | null = null;
export const setLiveLine = (role: 'user' | 'assistant', text: string | null): void => {
  const next = text ? { role, text } : null;
  if (live?.role === next?.role && live?.text === next?.text) return;
  live = next;
  emit();
};
export const useLiveLine = (): ILiveLine | null => useSyncExternalStore(subscribe, () => live);

// Whether a voice call of the assistant is on.
let isLive = false;
export const setAssistantLive = (on: boolean): void => {
  if (isLive === on) return;
  isLive = on;
  emit();
};
export const useAssistantLive = (): boolean => useSyncExternalStore(subscribe, () => isLive);

// Typed text goes to the handler the voice registers (a call: into the talk as the person's words).
// false: the words did not reach the runtime.
export type TAssistantTextHandler = (text: string) => void | Promise<void | boolean>;
let machineForText: MachineId | null = null;
/** The machine the screen shows; the default handler writes there. */
export const setAssistantMachine = (m: MachineId | null): void => {
  machineForText = m;
};
const defaultHandler: TAssistantTextHandler = (text) => {
  if (machineForText) return appendToTalk(machineForText, [{ role: 'user', text }]);
};
let handler: TAssistantTextHandler = defaultHandler;
/** Registers the handler of typed text (null: the default); returns the stop that puts the default back. */
export const setAssistantTextHandler = (fn: TAssistantTextHandler | null): (() => void) => {
  const mine = fn ?? defaultHandler;
  handler = mine;
  return () => {
    if (handler === mine) handler = defaultHandler;
  };
};
export const sendAssistantText = (text: string): void | Promise<void | boolean> => handler(text);

// The voice button the voice layer puts into the composer of the assistant's screen (the slot).
let voiceSlot: ReactNode = null;
/** Registers the voice button for the screen's composer (null takes it away). */
export const setAssistantVoiceSlot = (node: ReactNode): void => {
  voiceSlot = node;
  emit();
};
export const useAssistantVoiceSlot = (): ReactNode => useSyncExternalStore(subscribe, () => voiceSlot);

/** Tests: forget everything. */
export const resetAssistantStore = (): void => {
  entries.clear();
  live = null;
  isLive = false;
  handler = defaultHandler;
  machineForText = null;
  voiceSlot = null;
  emit();
};
