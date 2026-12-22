// The block being noted is the page's: each page of a design keeps its own picked block and card, so a
// switch to another page hides them (with their exit) and a return brings them back where they were, the words typed
// in the card included — never the frame of one page over another page's block.
import { useCallback, useState } from 'react';
import type { INoteDraft } from '@/next/features/designly/site-notes';

export type TPageDrafts<T = INoteDraft> = Readonly<Record<string, T>>;

export const withPageDraft = <T = INoteDraft>(
  have: TPageDrafts<T>,
  page: string,
  next: T | null,
): TPageDrafts<T> => {
  const rest = Object.fromEntries(Object.entries(have).filter(([key]) => key !== page));
  return next ? { ...rest, [page]: next } : rest;
};

/** The card of the page on screen and its setter; the other pages' cards wait for their pages. */
export const usePageDraft = <T = INoteDraft>(page: string): [T | null, (next: T | null) => void] => {
  const [drafts, setDrafts] = useState<TPageDrafts<T>>({});
  const setDraft = useCallback(
    (next: T | null) => setDrafts((have) => withPageDraft(have, page, next)),
    [page],
  );
  return [drafts[page] ?? null, setDraft];
};
