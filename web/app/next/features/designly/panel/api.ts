// A site board's comments and shared settings over the runtime (`<platform>/design/site/*`,
// cmd/runtime/routes_design_site.go; the hub saves the writes as edits of the project): read as they come, a
// refusal is a thrown RuntimeError.
import { platformPath } from '@/next/core/net/machine';
import { postJson, runtimeJson } from '@/next/core/net/runtime-json';
import { readOrSnapshot } from '@/next/features/designly/snapshot-read';
import type { TTweakValue } from '@/next/features/designly/page-bridge';
import type { MachineId } from '@/next/protocol/v2';
import type { IShape } from '@/next/features/designly/draw/types';

type TPath = `/${string}`;
const site = (path: string): TPath => platformPath(`/design/site${path}` as TPath);
const jsonInit = (method: 'PUT' | 'PATCH', body: unknown): RequestInit => ({
  method,
  headers: { 'Content-Type': 'application/json' },
  body: JSON.stringify(body),
});

/** The emojis a comment may get (internal/design/site_comments.go SiteReactions). */
export const REACTIONS = ['👍', '❤️', '🎉', '👀', '✅', '🤔'] as const;

export interface IPerson {
  name: string;
  email: string;
}

export interface IReaction {
  e: string;
  n: number;
  mine: boolean;
  names: string[];
}

export interface ISiteComment {
  id: string;
  board: string;
  /** The thread's first comment for a reply; '' for the first one. */
  parent: string;
  /** Where on the page, in percents of its width and height. */
  x: number;
  y: number;
  /** The data-block it points at; '' a point only. */
  block: string;
  label: string;
  text: string;
  by: IPerson;
  byAgent: boolean;
  /** True for a comment left through a public guest link (stored by the gateway, no team replies). */
  guest?: boolean;
  at: string;
  resolved: boolean;
  mentions: IPerson[];
  agent: boolean;
  reactions: IReaction[];
  /** What the person drew over the board with the thread's first comment; null none. */
  drawing: IShape[] | null;
}

/** A thread: its first comment and the replies under it, oldest first. */
export interface IThread {
  root: ISiteComment;
  replies: ISiteComment[];
}

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);
const str = (v: unknown) => (typeof v === 'string' ? v : '');
const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);
const personOf = (v: unknown): IPerson =>
  isRecord(v) ? { name: str(v.name), email: str(v.email) } : { name: '', email: '' };

export const readSiteComment = (v: unknown): ISiteComment | null => {
  if (!isRecord(v) || typeof v.id !== 'string' || v.id === '') return null;
  return {
    id: v.id,
    board: str(v.board),
    parent: str(v.parent),
    x: num(v.x),
    y: num(v.y),
    block: str(v.block),
    label: str(v.label),
    text: str(v.text),
    by: personOf(v.by),
    byAgent: v.byAgent === true,
    at: str(v.at),
    resolved: v.resolved === true,
    mentions: Array.isArray(v.mentions) ? v.mentions.map(personOf) : [],
    agent: v.agent === true,
    reactions: Array.isArray(v.reactions)
      ? v.reactions.filter(isRecord).map((r) => ({
          e: str(r.e),
          n: num(r.n),
          mine: r.mine === true,
          names: Array.isArray(r.names) ? r.names.map(str) : [],
        }))
      : [],
    drawing: readDrawing(v.drawing),
  };
};

const SHAPE_KINDS = new Set<string>(['pen', 'marker', 'arrow', 'rect', 'label']);

/** A comment's drawing as the runtime keeps it (internal/design/site_drawing.go). */
const readDrawing = (v: unknown): IShape[] | null => {
  if (!isRecord(v) || !Array.isArray(v.shapes)) return null;
  const out: IShape[] = [];
  v.shapes.forEach((s, i) => {
    if (!isRecord(s) || !SHAPE_KINDS.has(str(s.kind)) || !Array.isArray(s.pts)) return;
    const pts = s.pts
      .filter((p): p is [number, number] => Array.isArray(p) && p.length === 2 && p.every(Number.isFinite))
      .map(([x, y]) => [x, y] as const);
    if (pts.length === 0) return;
    out.push({
      id: `c${i}`,
      kind: str(s.kind) as IShape['kind'],
      color: /^#[0-9a-f]{6}$/i.test(str(s.color)) ? str(s.color) : '#e5484d',
      w: num(s.w) || 3,
      pts,
      ...(typeof s.text === 'string' ? { text: s.text } : {}),
    });
  });
  return out.length > 0 ? out : null;
};

/** The comments put together into threads, the newest thread first; a reply whose thread is gone is dropped. */
export const threadsOf = (comments: readonly ISiteComment[]): IThread[] => {
  const byId = new Map<string, IThread>();
  for (const c of comments) if (c.parent === '') byId.set(c.id, { root: c, replies: [] });
  for (const c of comments) if (c.parent !== '') byId.get(c.parent)?.replies.push(c);
  return [...byId.values()].sort((a, b) => (a.root.at < b.root.at ? 1 : a.root.at > b.root.at ? -1 : 0));
};

export const fetchSiteComments = async (
  m: MachineId,
  artifact: string,
  signal?: AbortSignal,
  card?: string,
): Promise<ISiteComment[]> => (await readSiteComments(m, artifact, { signal, card })).list;

/** How long a waiting read of the comments is given: the runtime answers by 25 s. */
export const COMMENTS_WAIT_MS = 35_000;

/** The comments and the name of the list (`sig`); with `since` (the name of the list the page has) the runtime waits
 *  for a change before it answers, so a new comment shows in a moment. */
export const readSiteComments = async (
  m: MachineId,
  artifact: string,
  o: { signal?: AbortSignal; card?: string; since?: string },
): Promise<{ list: ISiteComment[]; guestResolved?: string[]; sig: string }> => {
  const qs =
    `artifact=${encodeURIComponent(artifact)}` +
    (o.card ? `&card=${encodeURIComponent(o.card)}` : '') +
    (o.since ? `&since=${encodeURIComponent(o.since)}` : '');
  const path = site(`/comments?${qs}`);
  const init = { signal: o.signal, cache: 'no-store' as const };
  // A waiting read goes to the machine alone and may take as long as the runtime waits; the snapshot is for a plain one.
  const answer = o.since
    ? await runtimeJson<unknown>(m, path, init, COMMENTS_WAIT_MS)
    : await readOrSnapshot<unknown>(m, path, init);
  const list = isRecord(answer) && Array.isArray(answer.comments) ? answer.comments : [];
  const guestResolved =
    isRecord(answer) && Array.isArray(answer.guestResolved)
      ? answer.guestResolved.filter((id): id is string => typeof id === 'string')
      : [];
  return {
    list: list.map(readSiteComment).filter((c): c is ISiteComment => c !== null),
    guestResolved,
    sig: isRecord(answer) && typeof answer.sig === 'string' ? answer.sig : '',
  };
};

export interface ICommentDraft {
  board: string;
  x: number;
  y: number;
  block: string;
  label: string;
  text: string;
  parent: string;
  mentions: IPerson[];
  agent: boolean;
  /** The shapes drawn with it (a thread's first comment). */
  drawing?: readonly IShape[];
}

const must = (v: ISiteComment | null): ISiteComment => {
  if (v === null) throw new Error('bad answer');
  return v;
};

export const addSiteComment = async (m: MachineId, artifact: string, draft: ICommentDraft, card?: string) => {
  const { drawing, ...rest } = draft;
  const shapes = drawing?.map((sh) => ({
    kind: sh.kind,
    color: sh.color,
    w: sh.w,
    pts: sh.pts,
    text: sh.text,
  }));
  return must(
    readSiteComment(
      await runtimeJson(
        m,
        site('/comments'),
        postJson({
          artifact,
          ...(card ? { card } : {}),
          ...rest,
          ...(shapes && shapes.length > 0 ? { drawing: { shapes } } : {}),
        }),
      ),
    ),
  );
};

export const resolveSiteComment = async (
  m: MachineId,
  artifact: string,
  id: string,
  resolved: boolean,
  card?: string,
) =>
  must(
    readSiteComment(
      await runtimeJson(
        m,
        site('/comments'),
        jsonInit('PATCH', { artifact, ...(card ? { card } : {}), id, resolved }),
      ),
    ),
  );

/** Marks a guest comment (`g-<id>`) resolved or open on any design (site or deck). */
export const resolveGuestSiteComment = async (
  m: MachineId,
  artifact: string,
  id: string,
  resolved: boolean,
  card?: string,
): Promise<boolean> => {
  const answer = await runtimeJson<unknown>(
    m,
    site('/comments'),
    jsonInit('PATCH', { artifact, ...(card ? { card } : {}), id, resolved }),
  );
  if (!isRecord(answer) || typeof answer.resolved !== 'boolean') throw new Error('bad answer');
  return answer.resolved;
};

export const reactSiteComment = async (
  m: MachineId,
  artifact: string,
  id: string,
  react: string,
  card?: string,
) =>
  must(
    readSiteComment(
      await runtimeJson(
        m,
        site('/comments'),
        jsonInit('PATCH', { artifact, ...(card ? { card } : {}), id, react }),
      ),
    ),
  );

/** The comment that calls @harnessly goes to the agent of the chat: the person's own machine is asked. While it is off
 *  the hub keeps the comment and hands it on when the machine is back: true then, the comment waits. */
export const tellAgent = async (
  m: MachineId,
  artifact: string,
  id: string,
  chat: string,
): Promise<boolean> => {
  const got = await runtimeJson<unknown>(m, site('/comments/agent'), postJson({ artifact, id, chat }));
  return typeof got === 'object' && got !== null && (got as { queued?: unknown }).queued === true;
};

// ---- the boards' shared settings

/** By board path, the settings picked (name → value). */
export type TSiteProps = Record<string, Record<string, TTweakValue>>;

const readProps = (v: unknown): TSiteProps => {
  const out: TSiteProps = {};
  if (!isRecord(v) || !isRecord(v.boards)) return out;
  for (const [board, values] of Object.entries(v.boards)) {
    if (!isRecord(values)) continue;
    const clean: Record<string, TTweakValue> = {};
    for (const [k, x] of Object.entries(values))
      if (typeof x === 'string' || typeof x === 'number' || typeof x === 'boolean') clean[k] = x;
    out[board] = clean;
  }
  return out;
};

export const fetchSiteProps = async (m: MachineId, artifact: string, signal?: AbortSignal) =>
  readProps(
    await readOrSnapshot(m, site(`/props?artifact=${encodeURIComponent(artifact)}`), {
      signal,
      cache: 'no-store',
    }),
  );

/** What «Макет» → «Страницы» does with a page (internal/design/site_pages.go): the same commands as the agents'
 *  `design page create/rename/remove`, a duplicate being a variant of the page. A page is named by its file. */
export type TPageAction =
  | { action: 'device'; page: string; device: string }
  | { action: 'design-device'; device: string }
  | { action: 'create'; title: string }
  | { action: 'duplicate'; page: string }
  | { action: 'rename'; page: string; title: string }
  | { action: 'remove'; page: string }
  | { action: 'reorder'; pages: readonly string[] };

/** The device every page of the design opens in unless the page names its own ('' when none). */
export const fetchDesignDevice = async (
  m: MachineId,
  artifact: string,
  signal?: AbortSignal,
): Promise<string> => {
  const got = await runtimeJson<unknown>(m, site(`/pages?artifact=${encodeURIComponent(artifact)}`), {
    signal,
    cache: 'no-store',
  });
  return isRecord(got) && typeof got.defaultDevice === 'string' ? got.defaultDevice : '';
};

/** Does it; the answer is the page's file. */
export const changeSitePages = async (m: MachineId, artifact: string, act: TPageAction): Promise<string> => {
  const answer = await runtimeJson<unknown>(m, site('/pages'), postJson({ artifact, ...act }));
  const page = isRecord(answer) && isRecord(answer.page) ? answer.page : null;
  return page !== null && typeof page.file === 'string' ? page.file : '';
};
