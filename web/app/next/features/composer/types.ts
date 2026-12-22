// What the dock under the feed draws, as plain props: the composer's attachments and model, the queue's rows, the
// notices over the field. Message and queue shapes follow protocol/v2.ts (see features/chat/types.ts).
import type { AttachmentRef, LocalMessageState, Ms, Provider, QueuePause } from '@/next/features/chat/types';
import type { MessageRef } from '@/next/protocol/v2';

export type { QueuePause };

export interface ComposerAttachment {
  id: string;
  name: string;
  kind: 'image' | 'file';
  status: 'uploading' | 'ready' | 'error';
  /** Why it cannot go: empty, wrong type, too large. */
  error: string | null;
  size?: number;
  preview?: string;
  /** While it goes: bytes sent of the file's size, and the speed (bytes a second, 0 until known). */
  progress?: { sent: number; size: number; speed: number };
}

export interface ComposerModel {
  provider: Provider;
  name: string;
  effort: string | null;
}

export interface ComposerContext {
  id: string;
  label: string;
  icon: 'folder' | 'list-checks' | 'image' | 'key-round';
}

/** How the field is used now; it changes the placeholder. */
/** stopped: the agent is not running; a message resumes it where it left off. */
export type ComposerMode = 'new' | 'idle' | 'stopped' | 'working' | 'answer';

export interface QueueRow {
  clientId: string;
  text: string;
  attachments: AttachmentRef[];
  /** The places it points at, while the runtime has not written their block into the text yet. */
  refs?: MessageRef[];
  state: LocalMessageState;
  /** Typed into the working agent's turn (Now / ⌃↵), not left for the end of it. */
  steer?: boolean;
  /** Sent «now»: it stays ahead of the messages that merely wait, whoever is carried. */
  ahead?: boolean;
  /** Typed in, and the agent has not read it yet: it reads it after its current step. */
  handed?: boolean;
  /** Taken back, and nobody has confirmed it yet: it may still reach the agent. */
  cancelling?: boolean;
}

/** A one-line notice over the field: the machine stopped answering, or the subscription's limit ran out. */
export type DockNotice =
  /**
   * A dictation the machine could not recognize, kept in the browser; `more`: how many others wait after it. `busy`:
   * the machine is recognizing it again (it takes a while for a long one); `failure`: why the last try did not work.
   */
  | {
      kind: 'voice';
      ms: Ms;
      more: number;
      busy: boolean;
      failure: string | null;
      /** A sign-in is what it waits for: opens it. */
      onSignIn: (() => void) | null;
      /** No link to the machine: the take waits for it and is recognized by itself when it is back. */
      waiting: boolean;
      onRetry: () => void;
      onDrop: () => Promise<unknown>;
    }
  /**
   * The move of the chat's machine's data into the hub stopped on objects with errors: try again, or hand it
   * to an agent on that machine.
   */
  | { kind: 'move'; line: string; codes: string; onRetry: () => Promise<unknown>; onAgent: () => void }
  /** The machine of the chat has been switched off for a while: what is written waits for it and goes by itself. */
  | { kind: 'off'; machine: string }
  /** A new chat has no machine to start on: every one of the person's is down. */
  | { kind: 'noMachines' }
  /** No agent of the machine is signed in: a chat cannot start until one is. */
  | { kind: 'signIn'; onOpen: () => void }
  | { kind: 'machine'; machine: string; onStop: () => Promise<unknown> }
  /** The key of the chat's vendor was removed: it can be added again or the chat continued in another model. */
  | { kind: 'key'; vendor: string; onOpen: () => void; onContinue: (() => void) | null }
  | {
      kind: 'limit';
      provider: Provider;
      until: Ms;
      /** The person chose to wait: messages go by themselves when the limit is back. */
      waiting: boolean;
      /** A model to switch to (e.g. «Sonnet 5.5»), null when there is none. */
      switchTo: string | null;
      onSwitch: () => Promise<unknown>;
      onUseKey: (() => Promise<unknown>) | null;
      onWait: () => void;
    };

export interface Recording {
  startedAt: Ms;
  /** Stopped: the machine is turning it into text. */
  busy: boolean;
  /** The machine is downloading its speech model (the first dictation on it): the words come once it is there. */
  preparing?: boolean;
  /** The microphone's loudness now, 0..1, read once per frame; null when the browser gave no meter. */
  level: (() => number) | null;
}
