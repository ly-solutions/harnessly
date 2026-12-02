// The space's bottom kept free for the field over it: as much as the island's field really takes —
// its box, the gap under it and a little air — so the board's and the document's own tools stay in sight. The field
// grows with its words, chips and attachments; the stage reads the size again each time it changes.
import { useLayoutEffect, type RefObject } from 'react';

/** The CSS property the stage's body reads (app-main.css). */
export const SPACE_FIELD_VAR = '--hx-space-field';
/** Air between the field and the tools under it. */
export const SPACE_FIELD_AIR = 12;

/** The bottom the space keeps free: the field's box, the island's distance from the stage's bottom, and the air. */
export const spaceFieldInset = (boxHeight: number, bottom: number): number =>
  Math.ceil(Math.max(0, boxHeight) + Math.max(0, bottom) + SPACE_FIELD_AIR);

/**
 * Sets the stage's free bottom from the island's field while the island stands over a space. The status line over the
 * field comes and goes and is not counted: the canvas does not jump with every step of the agent.
 */
export const useSpaceFieldInset = (root: RefObject<HTMLElement | null>, on: boolean): void => {
  useLayoutEffect(() => {
    const island = root.current;
    const box = island?.querySelector<HTMLElement>('.hx-island__box');
    const stage = island?.closest<HTMLElement>('.hx-appstage');
    if (!on || !island || !box || !stage) return;
    const measure = () => {
      const bottom = Number.parseFloat(window.getComputedStyle(island).bottom) || 0;
      stage.style.setProperty(SPACE_FIELD_VAR, `${spaceFieldInset(box.offsetHeight, bottom)}px`);
    };
    measure();
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure);
    observer?.observe(box);
    return () => {
      observer?.disconnect();
      stage.style.removeProperty(SPACE_FIELD_VAR);
    };
  }, [root, on]);
};
