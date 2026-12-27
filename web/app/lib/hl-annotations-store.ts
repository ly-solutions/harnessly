import type { IPickedComponent, TFramework } from '@/lib/hl-preview/bridge-core';
import type { IResolvedMatch } from '@/types/server/resolve';
import type { ITextAnnotation } from '@/lib/hl-text-annotation';

/** The element as the bridge picked it; `path` is inside the target, `viewport` is the frame's at the pick. */
export interface IAnnotatedElement {
  selector: string;
  tag: string;
  text: string;
  outerHTML: string;
  component: IPickedComponent | null;
  framework: TFramework;
  path: string;
  viewport: { w: number; h: number };
}

/**
 * `file:line` arrives after the chip: none without a component or on an external site (no worktree to search),
 * failed when the runtime could not answer.
 */
export type TAnnotationResolve =
  | { status: 'none' }
  | { status: 'pending' }
  | { status: 'done'; matches: IResolvedMatch[] }
  | { status: 'failed' };

export interface INewAnnotation {
  comment: string;
  /** A dev server of the machine or an external site. */
  target: { port: number } | { origin: string };
  element: IAnnotatedElement;
}

export interface IAnnotation extends INewAnnotation {
  id: string;
  /** Number shown on the chip and in the message: 1, 2, … within the tab, from 1 again after a clear. */
  n: number;
  resolve: TAnnotationResolve;
}

/** What waits in the composer: an element picked in the preview or a fragment selected in the timeline. */
export type TComposerAnnotation = IAnnotation | ITextAnnotation;

export const isTextAnnotation = (annotation: TComposerAnnotation): annotation is ITextAnnotation =>
  'quote' in annotation;
