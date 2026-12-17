// A sent note's chip opens the page it was made on: the chip is in the feed or the queue, far from the right pane that
// shows designs, so it asks here. The pane hears and puts the design in its Designly tab; the design's viewer, once it
// is there (now or after it mounts), takes the board it was asked for and shows that page.
export interface INotePlace {
  design: string;
  board: string;
  chat?: string | null;
}

type TListener = (place: INotePlace) => void;

const listeners = new Set<TListener>();
/** The designs' viewers: they turn to an asked board, whoever asked (a note's chip, the agent's open). */
const viewers = new Set<TListener>();
/** The board each design was last asked to show, until its viewer takes it. */
const asked = new Map<string, string>();
const address = (design: string, chat?: string | null) => JSON.stringify([design, chat ?? null]);

export const openNotePage = (place: INotePlace): void => {
  asked.set(address(place.design, place.chat), place.board);
  listeners.forEach((listen) => listen(place));
  viewers.forEach((listen) => listen(place));
};

/** A board the pane was asked to show (the agent's `open` of a board's file, a chip naming it): the design's
 *  tab itself is placed by the request; only its viewer turns to the board, now or once it mounts. */
export const askBoard = (place: INotePlace): void => {
  asked.set(address(place.design, place.chat), place.board);
  viewers.forEach((listen) => listen(place));
};

/** The design's viewer listens while it is mounted; the returned function stops it. */
export const onBoardAsked = (listen: TListener): (() => void) => {
  viewers.add(listen);
  return () => viewers.delete(listen);
};

/** The pane and the viewer listen while they are mounted; the returned function stops it. */
export const onOpenNotePage = (listen: TListener): (() => void) => {
  listeners.add(listen);
  return () => listeners.delete(listen);
};

/** The board the design was asked to show, once: null when nothing waits. */
export const takeNoteBoard = (design: string, chat?: string | null): string | null => {
  const local = address(design, chat);
  const key = asked.has(local) ? local : address(design);
  const board = asked.get(key) ?? null;
  asked.delete(key);
  return board;
};
