// Harnessly Desktop's shared sidebar draws the real Sidebar from what every server's page published of its own
// (sidebar.props): the lists of all servers in one (chats, projects, favorites; their ids made `<server>~<id>`), the
// rest (the menu, the person, the machine, the apps…) from the server in front, and every function a call to the page
// it came from. A call that names an id of the lists goes to that id's server, with the server's own id; anything else
// goes to the server in front.
import type { IAsk } from '@/next/features/asks/api';
import type { ISidebarProps } from '@/next/features/sidebar/sidebar';
import type {
  IChatActions,
  ISidebarChat,
  ISidebarFavorites,
  ISidebarProject,
  IMachineChoice,
} from '@/next/features/sidebar/types';
import { SERVER_STATE, type IDesktopServer, type IDesktopState } from './model';
import { isFnRef, plainArgs, resolvePath, wantsFocus } from './wire';

/** Between a server's id and an id of its own in the merged lists. */
export const NS = '~';
export const nsId = (server: string, id: string): string => `${server}${NS}${id}`;

/** A call of a function of a server's page (desktop.call op sidebar.call). */
export type TSidebarCall = (
  server: string,
  path: string,
  args: unknown[],
  focus: boolean,
) => Promise<unknown>;

/** The choices a server's page mirrors to the sidebar ($prefs of its props) and takes back from it ($pref). */
export const PREF = { folders: 'hx-folders', inbox: 'hx-inbox' } as const;
export const MIRRORED_PREFS: readonly string[] = Object.values(PREF);

export interface IPeopleShared {
  asks: readonly IAsk[];
  now: number;
  onOpen: (id: string) => void;
}

/** The props of the Sidebar the shared sidebar draws, but the page's own (now, the rail, the drawer). */
export type TMergedProps = Omit<
  ISidebarProps,
  'now' | 'onToggleRail' | 'onCloseDrawer' | 'people' | 'ref' | 'machineReveal'
>;

export interface IMergedSidebar {
  /** The server the menu, the person and the rest are drawn from: the one in front, else the first with props. */
  primary: string | null;
  props: TMergedProps;
  /** «People» of the server in front, drawn by the page from its data. */
  people: IPeopleShared | null;
  machineReveal: number | null;
  /** The look of the page of the server in front, as published (skin.ts parses it). */
  skin: unknown;
  /** The mirrored choices as this page keeps them: the layout of the server in front, the inbox's marks of all. */
  prefs: Record<string, string | null>;
  /** The machines of the server in front a new chat can start on, and the one it starts on. */
  machines: IMachinesShared | null;
}

export interface IMachinesShared {
  list: readonly IMachineChoice[];
  current: string | null;
  onPick: (id: string) => void;
}

type TFn = (...args: unknown[]) => unknown;

const obj = (v: unknown): Record<string, unknown> | null =>
  v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
const str = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null);
const arr = (v: unknown): unknown[] | null => (Array.isArray(v) ? v : null);

/** The inbox's marks ([id, mark][]) as stored by a page; [] for anything else. */
const inboxRows = (raw: string | null | undefined): [string, number][] => {
  if (!raw) return [];
  try {
    const rows: unknown = JSON.parse(raw);
    return Array.isArray(rows)
      ? rows.filter(
          (row): row is [string, number] =>
            Array.isArray(row) && typeof row[0] === 'string' && Number.isSafeInteger(row[1]),
        )
      : [];
  } catch {
    return [];
  }
};

/** The inbox's marks of all servers, by the merged ids; null when no server has any record. */
export const mergeInbox = (values: readonly { server: string; value: string | null }[]): string | null => {
  if (values.every((v) => v.value === null)) return null;
  return JSON.stringify(
    values.flatMap(({ server, value }) => inboxRows(value).map(([id, mark]) => [nsId(server, id), mark])),
  );
};

/** The marks of one server out of the merged record, by its own ids. */
export const inboxOf = (merged: string | null, server: string): string =>
  JSON.stringify(
    inboxRows(merged).flatMap(([id, mark]) =>
      id.startsWith(server + NS) ? [[id.slice(server.length + NS.length), mark]] : [],
    ),
  );

const prefsOf = (server: IDesktopServer): Record<string, unknown> => obj(server.props?.$prefs) ?? {};

/** The props it will need, with a value for each a page of another version may lack. */
const DEFAULTS: TMergedProps = {
  brand: '',
  chats: null,
  projects: null,
  loadError: null,
  currentId: null,
  view: 'chat',
  person: null,
  machine: null,
  otherMachines: [],
  unread: false,
  notificationsOpen: false,
  searchOpen: false,
  more: [],
  profile: [],
  actions: {},
  onOpen: () => undefined,
  onNewChat: () => undefined,
  onSearch: () => undefined,
  onNotifications: () => undefined,
};

/** The props that are lists of all servers or carry their ids; the rest comes from the primary server alone. */
const LISTS = new Set([
  'chats',
  'projects',
  'favorites',
  'actions',
  'onOpen',
  'currentId',
  'people',
  'machineReveal',
  'now',
  'scopeOf',
  '$skin',
  '$prefs',
  '$machines',
]);

/** What an id of the merged lists stands for. */
interface IOwned {
  server: string;
  id: string;
}

/**
 * The merger keeps what it made between two states: a function keeps its identity (the rows' memo compares the
 * actions), a chat that did not change keeps its object.
 */
export const createMerger = (call: TSidebarCall) => {
  /** Every merged id of the lists, to route and strip the arguments of a call. */
  let known = new Map<string, IOwned>();
  let servers = new Map<string, IDesktopServer>();
  let primary: string | null = null;
  let active: string | null = null;
  const fns = new Map<string, TFn>();
  const chatCache = new Map<string, { key: string; chat: ISidebarChat }>();

  /** The server of an id of the lists: a chat's menus offer its own server's projects and groups. */
  const scopeOf = (id: string): string | null => known.get(id)?.server ?? null;

  /** A value equal to the last one under its name keeps the last one's identity. */
  const steady = new Map<string, { json: string; value: unknown }>();
  const keep = <T>(name: string, value: T): T => {
    const json = JSON.stringify(value) ?? 'undefined';
    const last = steady.get(name);
    if (last?.json === json) return last.value as T;
    steady.set(name, { json, value });
    return value;
  };

  const cached = (key: string, make: () => TFn): TFn => {
    let fn = fns.get(key);
    if (!fn) {
      fn = make();
      fns.set(key, fn);
    }
    return fn;
  };

  /** An argument with the server's merged ids made its own ids again. */
  const strip = (server: string, value: unknown): unknown => {
    if (typeof value === 'string') {
      const owned = known.get(value);
      return owned && owned.server === server ? owned.id : value;
    }
    if (Array.isArray(value)) return value.map((item) => strip(server, item));
    const o = obj(value);
    if (!o) return value;
    const out: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(o)) out[key] = strip(server, item);
    return out;
  };

  /** The server the merged ids among the arguments name (a string argument or an object's id); 'many' for more. */
  const ownerOf = (args: readonly unknown[]): string | null | 'many' => {
    const found = new Set<string>();
    for (const arg of args) {
      const id = typeof arg === 'string' ? arg : str(obj(arg)?.id);
      const owned = id === null ? undefined : known.get(id);
      if (owned) found.add(owned.server);
    }
    if (found.size > 1) return 'many';
    return found.size === 1 ? [...found][0] : null;
  };

  /** A function of one server's props, by its path there. */
  const fnOf = (server: string, path: string): TFn =>
    cached(
      `${server}\u0000${path}`,
      () =>
        (...args: unknown[]) =>
          call(server, path, strip(server, plainArgs(args)) as unknown[], wantsFocus(path)),
    );

  /** A function of the lists: it goes to the server whose ids its arguments carry, else to the primary one. */
  const routedFn = (path: string): TFn =>
    cached(`*\u0000${path}`, () => (...args: unknown[]) => {
      const plain = plainArgs(args);
      const owner = ownerOf(plain);
      if (owner === 'many') return Promise.reject(new Error('The servers differ'));
      const server = owner ?? primary;
      // A chat goes into the field of the chat on screen: only one of the same server can.
      if (path === 'actions.onAttachChat' && server !== active) return undefined;
      const ref = server === null ? undefined : resolvePath(servers.get(server)?.props, path);
      if (server === null || !isFnRef(ref)) return Promise.reject(new Error('Not on this server'));
      return call(server, ref.$fn, strip(server, plain) as unknown[], wantsFocus(path));
    });

  /** Published data back to values: each { $fn } a function of the server it came from. */
  const revive = (server: string, value: unknown): unknown => {
    if (isFnRef(value)) return fnOf(server, value.$fn);
    if (Array.isArray(value)) return value.map((item) => revive(server, item));
    const o = obj(value);
    if (!o) return value;
    const out: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(o)) out[key] = revive(server, item);
    return out;
  };

  const chatOf = (server: IDesktopServer, raw: unknown, label: string | null): ISidebarChat | null => {
    const c = obj(raw);
    const id = str(c?.id);
    if (!c || !id) return null;
    const merged = nsId(server.id, id);
    const away = server.state !== SERVER_STATE.online;
    const key = `${JSON.stringify(c)}\u0000${label ?? ''}\u0000${away}`;
    const kept = chatCache.get(merged);
    if (kept?.key === key) return kept.chat;
    const launch = obj(c.launch);
    const chat = {
      ...(c as unknown as ISidebarChat),
      id: merged,
      projectId: str(c.projectId) ? nsId(server.id, c.projectId as string) : null,
      parentId: str(c.parentId) ? nsId(server.id, c.parentId as string) : undefined,
      launch:
        launch && str(launch.id)
          ? {
              ...(launch as unknown as NonNullable<ISidebarChat['launch']>),
              id: nsId(server.id, launch.id as string),
            }
          : undefined,
      ...(label
        ? { machine: str(c.machine) ? `${label} · ${c.machine as string}` : label, hub: server.name }
        : {}),
      // A server out of reach: its chats are drawn as a chat whose agent does not run, and nothing stops there.
      ...(away ? { terminal: false, canStopTerminal: false } : {}),
    } satisfies ISidebarChat;
    chatCache.set(merged, { key, chat });
    return chat;
  };

  const merge = (state: IDesktopState, labels: (server: IDesktopServer) => string = (s) => s.name) => {
    servers = new Map(state.servers.map((s) => [s.id, s]));
    active = state.active.server;
    const withProps = state.servers.filter((s) => s.props !== null);
    const first = withProps.find((s) => s.id === active) ?? withProps[0] ?? null;
    primary = first?.id ?? null;
    const many = state.servers.length > 1;
    const nextKnown = new Map<string, IOwned>();
    const own = (server: string, id: string) => {
      const merged = nsId(server, id);
      nextKnown.set(merged, { server, id });
      return merged;
    };

    // The chats of all servers.
    let chats: ISidebarChat[] | null = null;
    const seen = new Set<string>();
    for (const server of withProps) {
      const list = arr(server.props?.chats);
      if (!list) continue;
      chats ??= [];
      const label = many ? labels(server) : null;
      for (const raw of list) {
        const chat = chatOf(server, raw, label);
        if (!chat) continue;
        own(server.id, str(obj(raw)?.id) as string);
        seen.add(chat.id);
        chats.push(chat);
      }
    }
    for (const id of chatCache.keys()) if (!seen.has(id)) chatCache.delete(id);
    if (chats === null && state.servers.length === 0) chats = [];

    // Their projects; a name two servers share says whose it is.
    let projects: ISidebarProject[] | null = null;
    const names = new Map<string, number>();
    const rawProjects = withProps.map((server) => ({
      server,
      list: (arr(server.props?.projects) ?? []).map(obj).filter((p) => p !== null && str(p.id) !== null),
      has: arr(server.props?.projects) !== null,
    }));
    for (const { list } of rawProjects)
      for (const p of list) {
        const name = String(p?.name ?? '');
        names.set(name, (names.get(name) ?? 0) + 1);
      }
    for (const { server, list, has } of rawProjects) {
      if (!has) continue;
      projects ??= [];
      for (const p of list) {
        if (!p) continue;
        const name = String(p.name ?? '');
        projects.push({
          ...(p as unknown as ISidebarProject),
          id: own(server.id, p.id as string),
          name: many && (names.get(name) ?? 0) > 1 ? `${name} · ${labels(server)}` : name,
        });
      }
    }
    if (projects === null && state.servers.length === 0) projects = [];

    // The favorites: the groups of every server one after another, then the loose chats of all. While a server's layout
    // has not come (null) and none other has one, the sidebar waits for it; no server with any: the sidebar's default.
    const groups: ISidebarFavorites['groups'][number][] = [];
    const loose: string[] = [];
    let anyFavorites = false;
    for (const server of withProps) {
      const fav = obj(server.props?.favorites);
      if (!fav) continue;
      anyFavorites = true;
      const ids = (v: unknown) =>
        (arr(v) ?? []).flatMap((id) => (str(id) ? [nsId(server.id, id as string)] : []));
      for (const g of arr(fav.groups) ?? []) {
        const group = obj(g);
        const id = str(group?.id);
        if (group && id)
          groups.push({ id: own(server.id, id), name: String(group.name ?? ''), chats: ids(group.chats) });
      }
      loose.push(...ids(fav.loose));
    }
    let favorites: ISidebarFavorites | null | undefined;
    if (anyFavorites) favorites = { groups, loose };
    else if (withProps.some((s) => s.props?.favorites === null)) favorites = null;

    known = nextKnown;

    // The actions of the lists: every one any server has, each to the server its arguments name.
    const actionKeys = new Set<string>();
    for (const server of withProps)
      for (const [key, value] of Object.entries(obj(server.props?.actions) ?? {}))
        if (isFnRef(value)) actionKeys.add(key);
    const actionList = [...actionKeys].sort();
    const actions = keep(
      'actions:' + actionList.join(),
      Object.fromEntries(actionList.map((key) => [key, routedFn(`actions.${key}`)])),
    );

    // Everything else from the primary server.
    const rest: Record<string, unknown> = {};
    if (first?.props)
      for (const [key, value] of Object.entries(first.props))
        if (!LISTS.has(key)) rest[key] = revive(first.id, value);

    const props: TMergedProps = {
      ...DEFAULTS,
      ...(rest as Partial<TMergedProps>),
      chats,
      projects: keep('projects', projects),
      favorites: keep('favorites', favorites),
      actions: actions as IChatActions,
      onOpen: routedFn('onOpen') as TMergedProps['onOpen'],
      currentId: active && state.active.chat ? nsId(active, state.active.chat) : null,
      scopeOf,
    };

    const people = first ? obj(revive(first.id, first.props?.people)) : null;
    const rawMachines = first ? obj(revive(first.id, first.props?.$machines)) : null;
    const machineList = arr(rawMachines?.list)?.filter(
      (m): m is IMachineChoice => !!obj(m) && typeof (m as IMachineChoice).id === 'string',
    );
    const reveal = first?.props?.machineReveal;
    return {
      primary,
      props,
      people:
        people && Array.isArray(people.asks) && typeof people.onOpen === 'function'
          ? {
              asks: people.asks as IAsk[],
              now: typeof people.now === 'number' ? people.now : Date.now(),
              onOpen: people.onOpen as IPeopleShared['onOpen'],
            }
          : null,
      machineReveal: typeof reveal === 'number' ? reveal : null,
      skin: first?.props?.$skin ?? null,
      machines:
        rawMachines && machineList && typeof rawMachines.onPick === 'function'
          ? {
              list: keep('machines', machineList),
              current: str(rawMachines.current),
              onPick: rawMachines.onPick as IMachinesShared['onPick'],
            }
          : null,
      prefs: {
        [PREF.folders]: first ? (str(prefsOf(first)[PREF.folders]) ?? null) : null,
        [PREF.inbox]: mergeInbox(
          withProps.map((s) => ({ server: s.id, value: str(prefsOf(s)[PREF.inbox]) })),
        ),
      },
    } satisfies IMergedSidebar;
  };

  /** The function the merged props call for a path of the primary server (the sidebar's own calls: $href…). */
  const callPrimary = (path: string, args: unknown[], focus: boolean): Promise<unknown> =>
    primary === null ? Promise.resolve(undefined) : call(primary, path, args, focus);

  /** The server an id of the merged lists belongs to, with its own id. */
  const ownerOfId = (id: string): IOwned | null => known.get(id) ?? null;

  return { merge, callPrimary, ownerOfId };
};
