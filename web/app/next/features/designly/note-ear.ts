// A note attached while its words are still being written down from the voice: the note stands on the page at once, with
// a loader, and the words come to it later. The ear is what the recording and the note share: the recording writes into
// it, the note's list hears of every change, and a message that is sent meanwhile waits for the words by itself.
import { t } from '@/next/i18n';

export interface INoteEar {
  readonly text: string;
  /** The voice is still being written down. */
  readonly busy: boolean;
  /** Settles when the voice is written down, or will not be. */
  readonly done: Promise<void>;
  /** The machine could not recognize the recording. */
  readonly failed: boolean;
  write: (text: string) => void;
  end: (failed: boolean) => void;
  /** The list the note is in: told on every change. */
  bind: (heard: () => void) => void;
}

/** Closing the page now would lose a comment, and a message that waits for it. */
const holdPage = (event: BeforeUnloadEvent) => event.preventDefault();
let listening = 0;

export const createEar = (said: string): INoteEar => {
  let text = said;
  let busy = true;
  let failed = false;
  let tell = () => {};
  let settle = () => {};
  const done = new Promise<void>((resolve) => {
    settle = resolve;
  });
  if (listening++ === 0) window.addEventListener('beforeunload', holdPage);
  return {
    get text() {
      return text;
    },
    get busy() {
      return busy;
    },
    get failed() {
      return failed;
    },
    done,
    write: (next) => {
      if (!busy) return;
      text = next;
      tell();
    },
    end: (lost) => {
      if (!busy) return;
      busy = false;
      failed = lost;
      if (--listening === 0) window.removeEventListener('beforeunload', holdPage);
      tell();
      settle();
    },
    bind: (heard) => {
      tell = heard;
    },
  };
};

interface IHeard {
  text: string;
  ear?: INoteEar;
}

/** The list with the words the ear has by now; the note is a new object, so it is drawn anew. */
export const heardBy = <T extends IHeard>(notes: readonly T[], ear: INoteEar): T[] =>
  notes.map((note) => (note.ear === ear ? { ...note, text: ear.text } : note));

/** The notes once every voice is written down; null when none is awaited. A voice that was not recognized says so. */
export const notesHeard = <T extends IHeard>(notes: readonly T[]): Promise<T[]> | null => {
  const waiting = new Set(notes.filter((note) => note.ear?.busy));
  if (waiting.size === 0) return null;
  return Promise.all([...waiting].map((note) => note.ear?.done)).then(() =>
    notes.map((note) => {
      const { ear } = note;
      if (!ear || !waiting.has(note)) return note;
      return { ...note, text: ear.text.trim() || (ear.failed ? t('next.notes.unheard') : '') };
    }),
  );
};
