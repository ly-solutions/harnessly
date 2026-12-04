// Designly access over the cluster's gateway (<base><platform api>/design/access/*), the same base the docs ask
// (`gatewayPath`). Standalone there is no gateway: the project's access then reads as `null` and the screens stay
// quiet. Every change waits for the gateway and answers with the project's fresh state.
import { gatewayPath, platformPath } from '@/next/core/net/machine';
import { postJson, runtimeJson } from '@/next/core/net/runtime-json';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';
import type { IVideoLinkView } from '@/next/features/designly/video/share-view';

export const ROLE = {
  owner: 'owner',
  manage: 'manage',
  edit: 'edit',
  comment: 'comment',
  view: 'view',
} as const;
export type TRole = (typeof ROLE)[keyof typeof ROLE];

/** What a person may do with an object: the hub's one table «role × action» (resaccess/can.go). */
export type TAction = 'view' | 'comment' | 'edit' | 'share' | 'general' | 'transfer';
export type TCan = Partial<Record<TAction, boolean>>;

const EDITS = new Set<string>([ROLE.owner, ROLE.manage, ROLE.edit]);

/** The buttons ask the hub's table; a hub without `can` yet is answered by the role and «may share». */
export const mayDo = (
  a: { role: string | null; canManage: boolean; can?: TCan },
  action: TAction,
): boolean => {
  const said = a.can?.[action];
  if (said !== undefined) return said;
  if (action === 'share' || action === 'general') return a.canManage;
  if (action === 'edit') return a.role !== null && EDITS.has(a.role);
  return a.role !== null;
};
export type TGrantRole = Exclude<TRole, 'owner'>;
export type TInviteRole = 'view' | 'comment' | 'edit';
export type TTeamLevel = 'none' | 'view' | 'comment' | 'edit';
export type TRequestLevel = 'comment' | 'edit';

export const TTL = { hour: '1h', day: '1d', week: '7d', month: '30d' } as const;
/** What the gateway takes for a term: a step, an ISO moment, or null for ever. */
export type TTtlValue = (typeof TTL)[keyof typeof TTL] | string | null;

export interface IPerson {
  email: string;
  role: TGrantRole;
  grantedBy: string;
  grantedAt: string;
  expiresAt: string | null;
  viaInvite: string | null;
}

export interface IInvite {
  teamId?: string;
  id: string;
  title: string;
  role: TInviteRole;
  roleTtl: string | null;
  expiresAt: string;
  maxUses: number | null;
  uses: number;
  revokedAt: string | null;
}

export interface IAccessRequest {
  id: string;
  email: string;
  level: TRequestLevel;
  message: string;
  status: 'open' | 'allowed' | 'denied';
  createdAt: string;
}

/** `GET /:project`; the last three only come to a person who manages. */
export interface IProjectAccess {
  ownerWorkMachine?: string;
  teamInvites?: boolean;
  role: TRole | null;
  /** Empty for a stranger: they get the name to ask by, not the address. */
  owner: string | null;
  ownerName: string;
  team: TTeamLevel;
  canManage: boolean;
  /** The hub's table for this person (absent from an older hub): read it through mayDo. */
  can?: TCan;
  editorsCanShare: boolean;
  request: IAccessRequest | null;
  people?: IPerson[];
  invites?: IInvite[];
  requests?: IAccessRequest[];
}

export interface ILogEntry {
  id: number;
  actor: string;
  action: string;
  subject: string;
  at: string;
}

export interface IInviteMade {
  id: string;
  token: string;
  url: string;
  expiresAt: string;
}

export type TGuestRights = 'view' | 'comment';

/** Which design a guest link shows: the one as its owner has it now, or the one it was made (or last updated) at. */
export const GUEST_VERSION = { latest: 'latest', pinned: 'pinned' } as const;
export type TGuestVersion = (typeof GUEST_VERSION)[keyof typeof GUEST_VERSION];

/** A link that opens the design without signing in (`…/shares`); `comments` is how many guests wrote under it. */
export interface IGuestLink {
  id: string;
  title: string;
  rights: TGuestRights;
  expiresAt: string | null;
  revokedAt: string | null;
  opens: number;
  createdAt: string;
  url: string;
  comments: number;
  /** An older gateway, and every link made before the setting, has none: it shows the latest version. */
  version?: TGuestVersion;
  /** The pages (board paths) the guest may open; null or absent is all of them. */
  pages?: string[] | null;
  /** What the link carries as it was made, where the gateway hands it back (a deck's flags are read from it). */
  view?: Record<string, unknown> | null;
}

/** How the owner looks at the design, for a guest link to open the same way (the contract is in access/guest-view.ts). */
export interface IGuestView {
  v: 1;
  device: string;
  rotated: boolean;
  width: number | null;
  height: number | null;
  chrome: boolean;
  browser: string | null;
  fit: string | null;
  zoom: number | null;
  panX: number | null;
  panY: number | null;
  locked: boolean;
  page: string | null;
}

/** A deck link's `view`: how it opens and the flags its files and counting are gated by (deck/deck-link-view.ts). */
export interface IGuestDeckView {
  v: 1;
  deck: 'slides' | 'full' | 'video';
  pdf: boolean;
  video: boolean;
  stats: boolean;
}

export interface IGuestLinkInput {
  title: string;
  rights: TGuestRights;
  ttl: TTtlValue;
  /** The owner's remembered look (a design), the deck's or the video's flags; absent when there is none. */
  view?: IGuestView | IGuestDeckView | IVideoLinkView;
  version?: TGuestVersion;
  /** Board paths; null is all of the pages. */
  pages?: string[] | null;
}

/** What a change of a link may carry: `refresh` moves a pinned link to the design as it is now. */
export interface IGuestLinkChange extends Partial<IGuestLinkInput> {
  refresh?: true;
}

export interface IPersonHit {
  id: string;
  name: string;
}

/** The gateway's refusal in its own words, with its code (`forbidden`, `gone`, `conflict`, `rate_limited`...). */
export class AccessError extends Error {
  constructor(
    message: string,
    readonly code: string,
    readonly status: number,
  ) {
    super(message);
  }
}

export const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

const TIMEOUT_MS = 15_000;
const BASE = '/design/access';

export const send = async (
  method: string,
  path: `/${string}`,
  body?: unknown,
  signal?: AbortSignal,
  timeoutMs = TIMEOUT_MS,
): Promise<unknown> => {
  const ctl = new AbortController();
  signal?.addEventListener('abort', () => ctl.abort());
  const timer = setTimeout(() => ctl.abort(), timeoutMs);
  let res: Response;
  try {
    res = await fetch(gatewayPath(path), {
      method,
      credentials: 'same-origin',
      cache: 'no-store',
      signal: ctl.signal,
      ...(body === undefined
        ? {}
        : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
    });
  } catch (failure) {
    if (signal?.aborted) throw failure;
    throw new AccessError(
      ctl.signal.aborted ? t('next.access.failure.timeout') : t('next.access.failure.network'),
      'network',
      0,
    );
  } finally {
    clearTimeout(timer);
  }
  const answer: unknown = await res.json().catch(() => null);
  if (res.ok) return answer;
  const said =
    typeof answer === 'object' && answer !== null ? (answer as { error?: unknown; code?: unknown }) : {};
  throw new AccessError(
    typeof said.error === 'string' && said.error ? said.error : t('next.failure.http'),
    typeof said.code === 'string' ? said.code : 'unknown',
    res.status,
  );
};

/** The resource the dialog is about, as one string: a design is its project id, a catalog document is `doc:<slug>`
 *  The gateway's routes differ by kind, the rules and the screens are the same. */
export const DOC_PREFIX = 'doc:';
export const docRef = (slug: string): string => `${DOC_PREFIX}${slug}`;
export const isDocRef = (project: string): boolean => project.startsWith(DOC_PREFIX);

const at = (project: string, card?: string) =>
  (isDocRef(project)
    ? `/docs/${encodeURIComponent(project.slice(DOC_PREFIX.length))}/acl`
    : `${BASE}/${encodeURIComponent(project)}${card ? `?card=${encodeURIComponent(card)}` : ''}`) as `/${string}`;

const isAccess = (v: unknown): v is IProjectAccess =>
  typeof v === 'object' && v !== null && 'team' in v && 'canManage' in v;

/** The project's access, or null where there is no gateway (standalone, an old gateway, no answer): nothing is shown then. */
export const fetchAccess = async (
  project: string,
  signal?: AbortSignal,
  card?: string,
): Promise<IProjectAccess | null> => {
  try {
    const answer = await send('GET', at(project, card), undefined, signal);
    return isAccess(answer) ? answer : null;
  } catch (failure) {
    if (signal?.aborted) throw failure;
    return null;
  }
};

const fresh = async (call: Promise<unknown>): Promise<IProjectAccess> => {
  const answer = await call;
  if (!isAccess(answer)) throw new AccessError(t('next.failure.http'), 'unknown', 0);
  return answer;
};

export const putTeam = (project: string, level: TTeamLevel) =>
  fresh(send('PUT', `${at(project)}/team`, { level }));

export const putPerson = (project: string, email: string, role: TGrantRole, ttl: TTtlValue) =>
  fresh(send('PUT', `${at(project)}/people/${encodeURIComponent(email)}`, { role, ttl }));

export const removePerson = (project: string, email: string) =>
  fresh(send('DELETE', `${at(project)}/people/${encodeURIComponent(email)}`));

/** A request for a role; the answer is the project's state with the request in it. */
export const askAccess = (project: string, level: TRequestLevel, message: string) =>
  fresh(send('POST', `${at(project)}/requests`, { level, message }));

export const decideRequest = (
  project: string,
  id: string,
  decision: { decision: 'deny' } | { decision: 'allow'; role: TGrantRole; ttl: TTtlValue },
) => fresh(send('POST', `${at(project)}/requests/${encodeURIComponent(id)}`, decision));

export interface IInviteInput {
  teamId?: string;
  title: string;
  role: TInviteRole;
  roleTtl: TTtlValue;
  ttl: TTtlValue;
  maxUses: number | null;
}

export const createInvite = async (project: string, input: IInviteInput): Promise<IInviteMade> => {
  const answer = (await send('POST', `${at(project)}/invites`, input)) as IInviteMade;
  if (typeof answer?.url !== 'string') throw new AccessError(t('next.failure.http'), 'unknown', 0);
  return answer;
};

export const revokeInvite = (project: string, id: string) =>
  fresh(send('DELETE', `${at(project)}/invites/${encodeURIComponent(id)}`));

/** A link of a document has no address after it was made (the gateway keeps only a hash of it), so `url` may be absent
 *  there; it is then empty and the row offers no copy. */
const isGuestLink = (v: unknown): v is IGuestLink =>
  typeof v === 'object' && v !== null && 'id' in v && 'rights' in v;

const withUrl = (link: IGuestLink): IGuestLink =>
  typeof link.url === 'string' ? link : { ...link, url: '' };

const guestLink = (answer: unknown): IGuestLink => {
  if (!isGuestLink(answer)) throw new AccessError(t('next.failure.http'), 'unknown', 0);
  return answer;
};

/** The links without sign-in, or null where the gateway has none (an old one, no answer): the block stays away then. */
export const fetchGuestLinks = async (
  project: string,
  signal?: AbortSignal,
): Promise<IGuestLink[] | null> => {
  try {
    const answer = await send('GET', `${at(project)}/shares`, undefined, signal);
    // A document's gateway answers {shares: [...]}, a design's a bare list.
    const list =
      typeof answer === 'object' && answer !== null && 'shares' in answer
        ? (answer as { shares: unknown }).shares
        : answer;
    return Array.isArray(list) ? list.filter(isGuestLink).map(withUrl) : null;
  } catch (failure) {
    if (signal?.aborted) throw failure;
    return null;
  }
};

/** The picked element's bounding box in board CSS px, as stored in a guest comment's anchor. */
export interface IGuestCommentRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** A comment a guest left under one of the project's links, as the owner's route lists it. `x` and `y` are 0..1 of the
 *  board, null for a comment on a block without a point. */
export interface IGuestCommentOwned {
  id: number;
  linkId: string;
  linkTitle: string;
  /** The board's path. */
  board: string;
  x: number | null;
  y: number | null;
  text: string;
  name: string;
  at: string;
  /** What the guest picked: the block's label ('' when there was none). */
  label: string;
  /** CSS selector of the picked component ('' when absent or legacy whole-body fallback). */
  selector?: string;
  /** HTML tag of the picked component ('' when absent). */
  tag?: string;
  /** Bounding box of the picked component in board CSS px; null when absent. */
  rect?: IGuestCommentRect | null;
  /** The anchor's page state as the guest page sent it (a video's moment); any shape, checked by its reader. */
  state?: unknown;
}

const fraction = (v: unknown): number | null => (typeof v === 'number' && v >= 0 && v <= 1 ? v : null);
const finiteNum = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);

const guestRectOf = (v: unknown): IGuestCommentRect | null => {
  if (typeof v !== 'object' || v === null) return null;
  const r = v as Record<string, unknown>;
  const x = finiteNum(r.x);
  const y = finiteNum(r.y);
  const width = finiteNum(r.width);
  const height = finiteNum(r.height);
  if (x === null || y === null || width === null || height === null || width < 0 || height < 0) return null;
  return { x, y, width, height };
};

const guestSelectorOf = (v: unknown): string => {
  if (typeof v !== 'string') return '';
  const trimmed = v.trim();
  const lower = trimmed.toLowerCase();
  // Legacy deck guest comments hardcoded `selector: 'body'` with no real picked element.
  if (trimmed === '' || lower === 'body' || lower === 'html') return '';
  return trimmed;
};

const guestCommentOf = (v: unknown): IGuestCommentOwned | null => {
  if (typeof v !== 'object' || v === null) return null;
  const c = v as Record<string, unknown>;
  if (typeof c.id !== 'number' || typeof c.board !== 'string' || typeof c.text !== 'string') return null;
  const anchor =
    typeof c.anchor === 'object' && c.anchor !== null ? (c.anchor as Record<string, unknown>) : {};
  return {
    id: c.id,
    linkId: typeof c.linkId === 'string' ? c.linkId : '',
    linkTitle: typeof c.linkTitle === 'string' ? c.linkTitle : '',
    board: c.board,
    x: fraction(c.x),
    y: fraction(c.y),
    text: c.text,
    name: typeof c.name === 'string' ? c.name : '',
    at: typeof c.at === 'string' ? c.at : '',
    label: typeof anchor.label === 'string' ? anchor.label : '',
    selector: guestSelectorOf(anchor.selector),
    tag: typeof anchor.tag === 'string' ? anchor.tag : '',
    rect: guestRectOf(anchor.rect),
    state: anchor.state,
  };
};

/** What guests left under any link of the project (newest first), or null where the gateway has none (standalone, an
 *  old one, no answer): the deck then lists only the team's comments. */
export const fetchGuestComments = async (
  project: string,
  signal?: AbortSignal,
  card?: string,
): Promise<IGuestCommentOwned[] | null> => {
  try {
    const suffix = card && !isDocRef(project) ? `?card=${encodeURIComponent(card)}` : '';
    const answer = await send('GET', `${at(project)}/guest-comments${suffix}`, undefined, signal);
    return Array.isArray(answer) ? answer.flatMap((item) => guestCommentOf(item) ?? []) : null;
  } catch (failure) {
    if (signal?.aborted) throw failure;
    return null;
  }
};

export const createGuestLink = async (project: string, input: IGuestLinkInput): Promise<IGuestLink> =>
  guestLink(await send('POST', `${at(project)}/shares`, input));

/** A change of a link keeps its address; the answer is the link as it is now. */
export const changeGuestLink = async (
  project: string,
  id: string,
  change: IGuestLinkChange,
): Promise<IGuestLink> =>
  guestLink(await send('PATCH', `${at(project)}/shares/${encodeURIComponent(id)}`, change));

export const revokeGuestLink = async (project: string, id: string): Promise<void> => {
  await send('DELETE', `${at(project)}/shares/${encodeURIComponent(id)}`);
};

/** Takes a link: the project it opens. 410 is a link that ran out, was revoked or is spent. */
export const acceptInvite = async (
  token: string,
): Promise<{ project: string; role: TRole; until: string | null; cardKey?: string }> =>
  (await send('POST', `${BASE}/invites/${encodeURIComponent(token)}/accept`, {})) as {
    project: string;
    role: TRole;
    until: string | null;
    /** A project of another space (tenant): its card in the library, opened by it. */
    cardKey?: string;
  };

export const revokeAll = (project: string) => fresh(send('POST', `${at(project)}/revoke-all`, {}));

export const transferOwner = (project: string, email: string) =>
  fresh(send('POST', `${at(project)}/owner`, { email }));

export const setEditorsCanShare = (project: string, value: boolean) =>
  fresh(send('PUT', `${at(project)}/settings`, { editorsCanShare: value }));

export const fetchLog = async (project: string, signal?: AbortSignal): Promise<ILogEntry[]> => {
  const answer = (await send('GET', `${at(project)}/log`, undefined, signal)) as { log?: ILogEntry[] };
  return Array.isArray(answer?.log) ? answer.log : [];
};

/** People by name or address, the search the documents use for «@». */
export const searchPeople = async (query: string, signal?: AbortSignal): Promise<IPersonHit[]> => {
  const answer = (await send('GET', `/docs/people?q=${encodeURIComponent(query)}`, undefined, signal)) as {
    people?: IPersonHit[];
  };
  return Array.isArray(answer?.people) ? answer.people : [];
};

/** The runtime takes a project nobody owns for the person (404: not here, 409: it has an owner). */
export const claimOwnership = (machine: MachineId, project: string) =>
  runtimeJson<unknown>(machine, platformPath('/design/library/claim'), postJson({ project }));

/** True when the person holds this role or a stronger one. */
const ORDER: readonly TRole[] = ['view', 'comment', 'edit', 'manage', 'owner'];
export const atLeast = (role: TRole | null, need: TRole): boolean =>
  role !== null && ORDER.indexOf(role) >= ORDER.indexOf(need);

/** Nobody owns the project: the gateway names no owner and no name to ask by. */
export const isUnowned = (a: IProjectAccess): boolean => !a.owner && !a.ownerName;

/** The term as the gateway takes it: «до даты» is the end of that day. */
export const endOfDay = (date: string): string => {
  const [y, m, d] = date.split('-').map(Number);
  return new Date(y ?? 1970, (m ?? 1) - 1, d ?? 1, 23, 59, 59).toISOString();
};
