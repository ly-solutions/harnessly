// Harnessly Desktop's shared sidebar, in plain functions: the state the desktop sends read defensively, and the chats a
// server's page publishes for the desktop's own lists (sidebar.publish; the sidebar itself is drawn from sidebar.props).
import type { NativeMethods } from '@/next/lib/native/schema.gen';
import {
  CHAT_STATUS,
  type ISidebarChat,
  type ISidebarProject,
  type TChatStatus,
} from '@/next/features/sidebar/types';

export type TPublish = NativeMethods['sidebar.publish']['params'];

export const SERVER_STATE = {
  online: 'online',
  connecting: 'connecting',
  offline: 'offline',
  auth: 'auth',
  incompatible: 'incompatible',
} as const;
export type TServerState = (typeof SERVER_STATE)[keyof typeof SERVER_STATE];

export interface IDesktopServer {
  id: string;
  name: string;
  type: 'remote' | 'local' | 'ssh';
  state: TServerState;
  error: string | null;
  /** What its page last sent of its sidebar (sidebar.props), kept while it is away; null until it sent any. */
  props: Record<string, unknown> | null;
}

export interface IDesktopState {
  mode: 'shared' | 'own';
  /** null on shells whose control button only opens the command bar. */
  handsFree: boolean | null;
  theme: 'light' | 'dark' | null;
  active: { server: string | null; chat: string | null };
  servers: IDesktopServer[];
  /** The width of the sidebar's column the desktop lays out, in px (null: an older desktop, the stylesheet's). */
  sidebarWidth: number | null;
}

export const EMPTY_STATE: IDesktopState = {
  mode: 'shared',
  handsFree: null,
  theme: null,
  active: { server: null, chat: null },
  servers: [],
  sidebarWidth: null,
};

const STATES = new Set<string>(Object.values(SERVER_STATE));

const obj = (v: unknown): Record<string, unknown> =>
  v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
const str = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null);
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);

const serverOf = (raw: unknown): IDesktopServer | null => {
  const s = obj(raw);
  const id = str(s.id);
  if (!id) return null;
  return {
    id,
    name: str(s.name) ?? id,
    type: s.type === 'local' || s.type === 'ssh' ? s.type : 'remote',
    state:
      typeof s.state === 'string' && STATES.has(s.state) ? (s.state as TServerState) : SERVER_STATE.offline,
    error: str(s.error),
    props: s.props && typeof s.props === 'object' && !Array.isArray(s.props) ? obj(s.props) : null,
  };
};

/** The desktop's state as the sidebar reads it; anything missing or malformed takes its empty value. */
export const parseDesktopState = (raw: unknown): IDesktopState => {
  const s = obj(raw);
  const active = obj(s.active);
  return {
    mode: s.mode === 'own' ? 'own' : 'shared',
    handsFree: typeof s.handsFree === 'boolean' ? s.handsFree : null,
    theme: s.theme === 'light' || s.theme === 'dark' ? s.theme : null,
    active: { server: str(active.server), chat: str(active.chat) },
    servers: list(s.servers)
      .map(serverOf)
      .filter((v): v is IDesktopServer => v !== null),
    sidebarWidth:
      typeof s.sidebarWidth === 'number' && Number.isFinite(s.sidebarWidth) && s.sidebarWidth > 0
        ? Math.round(s.sidebarWidth)
        : null,
  };
};

/** A finished turn the person has not looked at: the sidebar shows these statuses only until the chat is read. */
const UNREAD: ReadonlySet<TChatStatus> = new Set([CHAT_STATUS.done, CHAT_STATUS.failed, CHAT_STATUS.stopped]);

/** What a server's page sends the desktop of its chats (sidebar.publish). */
export const publishOf = (
  chats: readonly ISidebarChat[],
  projects: readonly ISidebarProject[] | null,
  current: string | null,
): TPublish => ({
  chats: chats.map((c) => ({
    id: c.id,
    title: c.title,
    status: c.status,
    pinned: c.pinned,
    unread: UNREAD.has(c.status),
    projectId: c.projectId,
    parentId: c.parentId ?? null,
    lastActivityAt: c.lastActivityAt,
    machine: c.machine ?? null,
  })),
  projects: (projects ?? []).map((p) => ({ id: p.id, name: p.name })),
  current,
});

/**
 * Calls `fn` with the latest arguments at most once per `ms`: the first call goes at once, the calls inside the window
 * are folded into one at its end (trailing). `cancel` drops a pending call.
 */
export const throttle = <A extends unknown[]>(
  fn: (...args: A) => void,
  ms: number,
): ((...args: A) => void) & { cancel: () => void } => {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let pending: A | null = null;
  const tick = () => {
    if (pending) {
      const args = pending;
      pending = null;
      fn(...args);
      timer = setTimeout(tick, ms);
    } else timer = null;
  };
  const call = (...args: A) => {
    if (timer === null) {
      fn(...args);
      timer = setTimeout(tick, ms);
    } else pending = args;
  };
  call.cancel = () => {
    if (timer !== null) clearTimeout(timer);
    timer = null;
    pending = null;
  };
  return call;
};
