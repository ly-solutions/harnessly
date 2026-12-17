// The note's card over an area of the page or a drawing on it: the same card as a picked block's, its words
// sent as the area's owner writes them. Where the area holds blocks, the card's hand changes the first of them.
import { createContext } from 'react';
import { noteLeft } from '@/next/features/designly/annotation';
import type { IStyleEdit } from '@/next/features/designly/element-style';
import type { IHandWritten } from '@/next/features/designly/hand-edit';
import type { IPicked } from '@/next/features/designly/page-bridge';
import type { IDrawSnapshot } from '@/next/features/designly/draw/send';
import type { INote } from '@/next/features/designly/site-notes';

export interface INoteArea {
  kind: 'area' | 'drawing';
  /** In the page's viewport, in its CSS pixels, as a picked block's. */
  rect: IPicked['rect'];
  /** The blocks under it; without any the card has no row of the hand. */
  blocks: readonly IPicked[];
  /** The message for the agent, with the pictures it carries. */
  message: (page: { url: string; port: number }, signal?: AbortSignal) => Promise<IDrawSnapshot>;
  /** «Leave a comment»; without it the card has no such button. */
  onComment?: (text: string) => void | Promise<void>;
}

/** What the card of an area with no block under it stands on. */
export const areaPicked = (rect: IPicked['rect']): IPicked => ({
  id: null,
  look: null,
  selector: '',
  tag: 'area',
  text: '',
  rect,
  component: null,
  html: '',
});

export const stageArea = async (
  area: INoteArea,
  card: {
    words: string;
    written: Promise<IHandWritten> | null;
    style: IStyleEdit;
    look: IPicked['look'];
    /** Words are on the way (annotation.ts). */
    voiced?: boolean;
  },
  page: { url: string; port: number },
  signal?: AbortSignal,
) => {
  const left = await noteLeft(card.words, card.written, card.style, card.look, card.voiced);
  signal?.throwIfAborted();
  if (card.written && !card.words && !card.voiced) return null;
  const snapshot = await area.message(page, signal);
  signal?.throwIfAborted();
  return {
    text: card.words,
    style: left?.style ?? card.style,
    saved: left?.saved ?? [],
    drawing: { ...snapshot, rect: area.rect, blocks: area.blocks },
  };
};

/** Reopen a pin using its captured selection and files, even after scrolling or changing the drawing. */
export const stagedArea = (note: INote): INoteArea | undefined => {
  const drawing = note.drawing;
  if (!drawing) return undefined;
  return {
    kind: drawing.context.kind,
    rect: drawing.rect,
    blocks: drawing.blocks,
    message: async () => drawing,
  };
};

export const putAreaNote = <T extends INote>(notes: readonly T[], next: T): T[] =>
  notes.some((note) => note.id === next.id)
    ? notes.map((note) =>
        note.id === next.id ? { ...next, saved: [...(note.saved ?? []), ...(next.saved ?? [])] } : note,
      )
    : [...notes, next];

/** Opens the card over an area: the view lends it to the layer that picks areas and draws. */
export const AreaCardContext = createContext<((area: INoteArea) => void) | null>(null);
