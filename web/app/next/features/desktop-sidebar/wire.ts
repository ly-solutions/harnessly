// The Sidebar's props across the wire between a server's page and Harnessly Desktop's shared sidebar (sidebar.props,
// desktop.sidebarCall): plain data goes as it is, every function becomes a reference by its place in the props
// ({ $fn: 'actions.onPin' }, 'more.settings.onSelect': an array of items with ids is addressed by id), and the
// arguments of a call come back as plain data (a DOM element as its box on screen). Pure functions, for both sides.

/** The key of a function's reference in the published props. */
export const FN = '$fn';
export interface IFnRef {
  [FN]: string;
}

export const isFnRef = (value: unknown): value is IFnRef =>
  typeof value === 'object' &&
  value !== null &&
  !Array.isArray(value) &&
  typeof (value as Record<string, unknown>)[FN] === 'string';

/** An element's box, for an argument that was a DOM element (an anchor of a popup). */
export const EL = '$el';
export interface IElBox {
  x: number;
  y: number;
  w: number;
  h: number;
}
/** An argument that was an event: its type alone. */
export const EVENT = '$event';

/** Top-level props that never go out: React's own (`ref`). */
const SKIPPED = new Set(['ref']);
/** How deep the props are walked: deeper data is no part of a sidebar. */
const MAX_DEPTH = 24;

/** A segment of a path: a dot or a percent inside it is escaped, so the path splits back on dots. */
export const segment = (raw: string | number): string =>
  String(raw).replace(/%/g, '%25').replace(/\./g, '%2E');
const unsegment = (seg: string): string => seg.replace(/%2E/g, '.').replace(/%25/g, '%');

const isPlainObject = (value: unknown): value is Record<string, unknown> => {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false;
  const proto: unknown = Object.getPrototypeOf(value);
  return proto === Object.prototype || proto === null;
};

/** A React element (a ReactNode in the props): it cannot cross, its owner sends its data some other way. */
const isElement = (value: unknown): boolean =>
  typeof value === 'object' && value !== null && '$$typeof' in value;

/** The ids of an array whose every item is an object with a string id, all different; null otherwise. */
const idsOf = (list: readonly unknown[]): string[] | null => {
  const ids: string[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    const id = isPlainObject(item) ? item.id : undefined;
    if (typeof id !== 'string' || id === '' || seen.has(id)) return null;
    seen.add(id);
    ids.push(id);
  }
  return ids;
};

type TFn = (...args: unknown[]) => unknown;

export interface ISerialized {
  /** The props as plain data, functions replaced by references. */
  data: Record<string, unknown>;
  /** Every function by its path. */
  fns: Map<string, TFn>;
}

/**
 * The props as plain JSON data: a function becomes { $fn: path }, a React element, a DOM node or any other object that
 * is not plain data is left out (undefined), a number that is not finite becomes null.
 */
export const serializeProps = (props: Record<string, unknown>): ISerialized => {
  const fns = new Map<string, TFn>();
  const walk = (value: unknown, path: string, depth: number): unknown => {
    if (typeof value === 'function') {
      fns.set(path, value as TFn);
      return { [FN]: path };
    }
    if (value === null || typeof value === 'string' || typeof value === 'boolean') return value;
    if (typeof value === 'number') return Number.isFinite(value) ? value : null;
    if (depth > MAX_DEPTH || isElement(value)) return undefined;
    const at = (seg: string | number) => (path === '' ? segment(seg) : `${path}.${segment(seg)}`);
    if (Array.isArray(value)) {
      const ids = idsOf(value);
      return value.map((item, i) => {
        const out = walk(item, at(ids ? ids[i] : i), depth + 1);
        return out === undefined ? null : out;
      });
    }
    if (!isPlainObject(value)) return undefined;
    const out: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(value)) {
      if (depth === 0 && SKIPPED.has(key)) continue;
      const v = walk(item, at(key), depth + 1);
      if (v !== undefined) out[key] = v;
    }
    return out;
  };
  return { data: walk(props, '', 0) as Record<string, unknown>, fns };
};

/** What stands at a path of `serializeProps` in these props (the latest ones: a call reaches the function of now). */
export const resolvePath = (root: unknown, path: string): unknown => {
  if (path === '') return undefined;
  let node: unknown = root;
  for (const raw of path.split('.')) {
    const seg = unsegment(raw);
    if (Array.isArray(node)) {
      const ids = idsOf(node);
      if (ids) node = node[ids.indexOf(seg)];
      else node = /^\d+$/.test(seg) ? node[Number(seg)] : undefined;
    } else if (typeof node === 'object' && node !== null && Object.hasOwn(node, seg)) {
      node = (node as Record<string, unknown>)[seg];
    } else return undefined;
    if (node === undefined) return undefined;
  }
  return node;
};

/** The function at a path, or null. */
export const resolveFn = (root: unknown, path: string): TFn | null => {
  const found = resolvePath(root, path);
  return typeof found === 'function' ? (found as TFn) : null;
};

const isDomElement = (value: unknown): value is Element =>
  typeof Element !== 'undefined' && value instanceof Element;
const isEvent = (value: unknown): value is Event => typeof Event !== 'undefined' && value instanceof Event;
/** React's synthetic event: it carries the native one. */
const isSyntheticEvent = (value: unknown): value is { nativeEvent: Event; type: string } =>
  typeof value === 'object' && value !== null && 'nativeEvent' in value && isEvent(value.nativeEvent);

/**
 * An argument of a call as plain data: a DOM element as its box ({ $el }), an event as its type ({ $event }), a
 * function as null; the rest as JSON has it.
 */
export const plainArg = (value: unknown, depth = 0): unknown => {
  if (value === undefined || typeof value === 'function') return null;
  if (value === null || typeof value === 'string' || typeof value === 'boolean') return value;
  if (typeof value === 'number') return Number.isFinite(value) ? value : null;
  if (depth > MAX_DEPTH) return null;
  if (isDomElement(value)) {
    const r = value.getBoundingClientRect();
    return { [EL]: { x: r.left, y: r.top, w: r.width, h: r.height } };
  }
  if (isEvent(value) || isSyntheticEvent(value)) return { [EVENT]: value.type };
  if (Array.isArray(value)) return value.map((item) => plainArg(item, depth + 1));
  if (!isPlainObject(value)) return null;
  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value)) {
    if (item !== undefined) out[key] = plainArg(item, depth + 1);
  }
  return out;
};

export const plainArgs = (args: readonly unknown[]): unknown[] => args.map((arg) => plainArg(arg));

/** The box of an argument that was an element, or null. */
export const elBoxOf = (value: unknown): IElBox | null => {
  if (!isPlainObject(value) || !isPlainObject(value[EL])) return null;
  const box = value[EL];
  const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);
  return { x: num(box.x), y: num(box.y), w: num(box.w), h: num(box.h) };
};

/**
 * The calls that change data and show nothing in the page: the desktop leaves the page where it is. Every other call
 * (open a chat, a new chat, the search, a menu's page, a dialog) brings the page to the front first.
 */
const QUIET = new Set([
  'actions.onRename',
  'actions.onRetitle',
  'actions.onPin',
  'actions.onMove',
  'actions.onDelete',
  'actions.onPlaceFavorite',
  'actions.onCreateGroup',
  'actions.onRenameGroup',
  'actions.onDeleteGroup',
  'actions.onMoveGroup',
  'actions.onDeleteProject',
  'actions.onCopyLink',
  'actions.onStopTerminal',
  'onNav',
  'onRetryLoad',
  'gpt.onRename',
  'gpt.onDelete',
  'apps.onPrepare',
  'theme.onToggle',
]);

/** The page should come to the front for this call. Meta calls ($pref…) say it themselves. */
export const wantsFocus = (path: string): boolean => !QUIET.has(path);

/** The sidebar's own calls beside the props' functions. */
export const META = {
  /** A synced choice the sidebar changed (the list's layout, the inbox's marks): [key, value]. */
  pref: '$pref',
  /** A link of the sidebar (the hub's): [href]. */
  href: '$href',
  /** The look editor of a folder or a chat: [scope]. */
  look: '$look',
} as const;
