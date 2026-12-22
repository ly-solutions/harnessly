// Where dictated words stand in a field. What the recognizer says is provisional until the end: every text of its takes
// the place of the one before and may change words heard long ago (a phrase heard once more as a whole). What the
// person typed, and where their caret is, stay theirs.

/** The field's text with what was said after it. */
export const join = (text: string, said: string): string => {
  const left = text.trimEnd();
  const right = said.trim();
  if (!left) return right;
  return right ? `${left} ${right}` : left;
};

/** The dictated words between the text before the caret and the text after it. */
export const place = (before: string, said: string, after: string): string => {
  const head = join(before, said);
  if (!head || !after) return head + after;
  return /^\s/.test(after) ? head + after : `${head} ${after}`;
};

/** A part of the field's text, as offsets in it. */
export interface ISpan {
  from: number;
  to: number;
}

/** The provisional words of a dictation in the text they were put into: in any other text they are the person's. */
export interface IDictated extends ISpan {
  text: string;
}

/** Where the dictated words are once they are placed after `before`; null when nothing is said. */
export const spanOf = (before: string, said: string): ISpan | null => {
  const length = said.trim().length;
  const to = join(before, said).length;
  return length === 0 ? null : { from: to - length, to };
};

const wordsOf = (text: string): string[] => text.trim().split(/\s+/).filter(Boolean);

/** A word as it is heard: a phrase heard again gets other capitals and commas. */
const bare = (word: string): string => word.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '');

/** The last words that are looked for in the new text, and how far from their old place. */
const TAIL = 3;
const DRIFT = 8;

/** 0, 1, -1, 2, -2, … up to `most`. */
const near = (most: number): number[] => [
  0,
  ...Array.from({ length: most }, (_, i) => [i + 1, -(i + 1)]).flat(),
];

/**
 * What was heard beyond the part the person took over by editing the field. The text grows from the start, and a later one
 * may write the taken part otherwise, with a word more or less: its last words are looked for near their place, and
 * where they are gone the same number of words is skipped.
 */
export const unheard = (spoken: string, taken: string): string => {
  if (!taken) return spoken;
  if (spoken.startsWith(taken) && !/^[\p{L}\p{N}]/u.test(spoken.slice(taken.length)))
    return spoken.slice(taken.length);
  const now = wordsOf(spoken);
  const heard = now.map(bare);
  const had = wordsOf(taken).map(bare);
  for (let size = Math.min(TAIL, had.length); size > 0; size -= 1) {
    const tail = had.slice(-size);
    // One word alone («и», "the") is no landmark far from its place.
    for (const drift of near(size === 1 ? 1 : DRIFT)) {
      const end = had.length + drift;
      if (end >= size && end <= heard.length && tail.every((word, i) => heard[end - size + i] === word))
        return now.slice(end).join(' ');
    }
  }
  return now.slice(had.length).join(' ');
};

/** What a dictation that broke off had put into the field: all it heard, and the part of it the person took over. */
export interface IHeard {
  shown: string;
  taken: string;
}

/** The last place of whole words in a text; -1 when they are not there, or only inside other words. */
const lastPlaceOf = (text: string, words: string): number => {
  const letter = /[\p{L}\p{N}]/u;
  const inside = (a: string | undefined, b: string | undefined) =>
    !!a && !!b && letter.test(a) && letter.test(b);
  let at = text.lastIndexOf(words);
  while (at >= 0) {
    const end = at + words.length;
    if (!inside(text[at - 1], words[0]) && !inside(words.at(-1), text[end])) return at;
    at = at === 0 ? -1 : text.lastIndexOf(words, at - 1);
  }
  return -1;
};

/**
 * The field once the recording of a broken-off dictation is recognized after all: the whole text takes the place of the
 * words heard then; where the person changed or sent those, only what comes after them is added.
 */
export const placeAgain = (field: string, said: string, heard: IHeard | undefined): string => {
  if (!heard?.shown.trim()) return join(field, said);
  const put = unheard(heard.shown, heard.taken).trim();
  const at = put ? lastPlaceOf(field, put) : -1;
  if (at < 0) return join(field, unheard(said, heard.shown));
  return field.slice(0, at) + (unheard(said, heard.taken).trim() || put) + field.slice(at + put.length);
};

/** Where a place in the field's text is after the dictation changed the text around it. */
export const keepPlace = (was: string, now: string, at: number): number => {
  const most = Math.min(was.length, now.length);
  let same = 0;
  while (same < most && was[same] === now[same]) same += 1;
  if (at <= same) return at;
  let tail = 0;
  while (tail < most - same && was[was.length - 1 - tail] === now[now.length - 1 - tail]) tail += 1;
  if (at >= was.length - tail) return at + now.length - was.length;
  return Math.min(at, now.length - tail);
};
