/** Public IDs are independent of routes, translation keys and React component names. */
export const STATES = [
  'workspace.unavailable',
  'machines.empty',
  'machines.needsTrust',
  'machines.blocked',
  'machines.offline',
] as const;
export type WorkspaceState = (typeof STATES)[number];
export interface LinkAction {
  label: string;
  href: string;
}
export interface Message {
  title?: string;
  description?: string;
  actions?: LinkAction[];
}
export const isObject = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);

export const httpsLink = (v: unknown): v is string => {
  if (typeof v !== 'string' || v.length > 2048 || !/^https:\/\/[^/]/i.test(v) || /[\s\\]/.test(v))
    return false;
  try {
    const u = new URL(v);
    return u.protocol === 'https:' && !!u.hostname && !u.username && !u.password;
  } catch {
    return false;
  }
};

const text = (value: unknown, limit: number): value is string =>
  typeof value === 'string' && value.trim().length > 0 && [...value].length <= limit;

/** Invalid optional contributions cannot take the default actions off the page. */
function read(v: unknown): Message {
  if (!isObject(v)) return {};
  const out: Message = {};
  if (text(v.title, 120)) out.title = v.title;
  if (text(v.description, 1600)) out.description = v.description;
  if (Array.isArray(v.actions)) {
    out.actions = v.actions
      .slice(0, 2)
      .flatMap((a: unknown) =>
        isObject(a) && text(a.label, 48) && httpsLink(a.href) ? [{ label: a.label, href: a.href }] : [],
      );
  }
  return out;
}

export function messageFor(config: unknown, state: WorkspaceState, locale: string): Message {
  if (!isObject(config) || config.schemaVersion !== 1 || !isObject(config.messages)) return {};
  const result = read(config.messages[state]);
  if (Array.isArray(config.rules)) {
    for (const rule of config.rules.slice(0, 32)) {
      if (isObject(rule) && rule.locale === locale && isObject(rule.messages))
        Object.assign(result, read(rule.messages[state]));
    }
  }
  return result;
}
