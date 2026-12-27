import {
  GITHUB_KEY_RE,
  githubKeyOf,
  githubRefOf,
  isTrackerHost,
  taskKeyRe as siteTaskKeyRe,
} from '@/lib/site';
import { stripControlChars } from '@/lib/terminal-safe-text';

/** A task of the tracker as a tab of the right panel: the key it is named by and what the tab shows of it. */

/** A task key of the configured tracker (RUNTIME_TASK_KEY_RE). */
export const taskKeyRe = (): RegExp => siteTaskKeyRe();

export const isTaskKey = (value: unknown): value is string =>
  typeof value === 'string' && (siteTaskKeyRe().test(value) || GITHUB_KEY_RE.test(value));

const ISSUE_PATH = /^\/(?:youtrack\/)?issue\/([A-Z][A-Z0-9]*-\d+)(?:\/|$)/;

/** The key of a link to a task of the tracker; a task of another space stays a link to the tracker. */
export const taskKeyOf = (href: string): string | null => {
  const github = githubRefOf(href);
  if (github && !github.pull) return githubKeyOf(github);
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return null;
  }
  if (url.protocol !== 'https:' || url.port || !isTrackerHost(url.hostname)) return null;
  const key = url.pathname.match(ISSUE_PATH)?.[1];
  return isTaskKey(key) ? key : null;
};

/** Untrusted text bound for the page: controls out (ESC stays visible), line ends unified, clipped to `max` with an ellipsis. */
export const cleanTaskText = (value: unknown, max: number): string => {
  if (typeof value !== 'string') return '';
  const text = stripControlChars(value.replace(/\r\n?/g, '\n'));
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
};

export interface ITaskPerson {
  name: string;
  avatar: string | null;
}

export interface ITaskChild {
  key: string;
  title: string;
  state: string | null;
  resolved: boolean;
}

export interface ITaskComment {
  author: string;
  at: number | null;
  text: string;
}

/** A field of the tracker beyond the common ones (story points, a team, a sprint), its value already in words. */
export interface ITaskField {
  name: string;
  value: string;
  /** text, user, date, number, list or link; null is text. */
  kind: string | null;
  /** An http(s) address that makes the value a link. */
  url: string | null;
}

export interface ITask {
  key: string;
  title: string;
  connectionId?: string;
  url?: string | null;
  project: string | null;
  type: string | null;
  state: string | null;
  priority: string | null;
  resolved: boolean;
  assignee: ITaskPerson | null;
  parent: { key: string; title: string } | null;
  children: ITaskChild[];
  description: string;
  comments: ITaskComment[];
  /** The tracker's other fields, in its order; a tracker that has none leaves it out. */
  fields?: ITaskField[];
  updated: number | null;
}

export type TTaskError = 'not-found' | 'no-token' | 'tracker' | 'account-required';
