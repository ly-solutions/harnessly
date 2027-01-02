// Settings → «Приложение» of Harnessly Desktop: what the desktop says of itself (its `desktop.state` event and the
// answer to `desktop.call` op `state`), read into a shape the section can trust, and the small rules of its forms.
import { t } from '@/next/i18n';

export type TDesktopServerType = 'remote' | 'local' | 'ssh';
export type TDesktopServerState = 'online' | 'connecting' | 'offline' | 'auth' | 'incompatible';
export type TSidebarMode = 'shared' | 'own';
export type TAgentBrowser = 'local' | 'remote';

export interface IDesktopProxy {
  url: string;
  bypass: string;
  username: string;
  hasPassword: boolean;
}

export interface IDesktopServer {
  id: string;
  name: string;
  type: TDesktopServerType;
  url?: string;
  host?: string;
  state: TDesktopServerState;
  error?: string;
  proxy: IDesktopProxy | null;
}

const controlPermissions = ['accessibility', 'screen', 'input'] as const;
type TControlPermission = (typeof controlPermissions)[number];

export interface IDesktopComputer {
  /** This build carries the executor (Cua Driver). */
  available: boolean;
  enabled: boolean;
  running: boolean;
  separate: boolean;
  recovering: boolean;
  missing: TControlPermission[];
  error: string | null;
}

// The helper reports numeric flags. An absent snapshot is still being checked.
const missingPermissions = (v: unknown) =>
  isRecord(v) ? controlPermissions.filter((key) => v[key] === 0 || v[key] === false) : [];

const readComputer = (v: unknown): IDesktopComputer | null =>
  isRecord(v)
    ? {
        available: v.available === true,
        enabled: v.enabled === true,
        running: v.running === true,
        separate: v.separate === true,
        recovering: v.recovering === true,
        missing: missingPermissions(v.permissions),
        error: typeof v.error === 'string' && v.error ? v.error : null,
      }
    : null;

export interface IDesktopState {
  mode: TSidebarMode;
  browser: TAgentBrowser;
  controlOptions: boolean;
  /** Control of this computer by the agents (Cua Driver): null when the desktop does not say (an older one). */
  computer: IDesktopComputer | null;
  active: { server: string | null };
  servers: IDesktopServer[];
}

/** A proxy as the person types it; an empty password keeps the saved one. */
export interface IProxyDraft {
  url: string;
  username: string;
  password: string;
  bypass: string;
}

export const EMPTY_PROXY: IProxyDraft = { url: '', username: '', password: '', bypass: '' };

/** The port of the runtime's ssh server, when the person leaves it empty. */
export const DEFAULT_SSH_PORT = 18022;

const TYPES: readonly TDesktopServerType[] = ['remote', 'local', 'ssh'];
const STATES: readonly TDesktopServerState[] = ['online', 'connecting', 'offline', 'auth', 'incompatible'];

const isRecord = (v: unknown): v is Record<string, unknown> =>
  !!v && typeof v === 'object' && !Array.isArray(v);
const str = (v: unknown): string | undefined => (typeof v === 'string' ? v : undefined);

const readProxy = (v: unknown): IDesktopProxy | null => {
  if (!isRecord(v) || !str(v.url)) return null;
  return {
    url: str(v.url) ?? '',
    bypass: str(v.bypass) ?? '',
    username: str(v.username) ?? '',
    hasPassword: v.hasPassword === true,
  };
};

const readServer = (v: unknown): IDesktopServer | null => {
  if (!isRecord(v)) return null;
  const id = str(v.id);
  if (!id) return null;
  const type = TYPES.find((x) => x === v.type) ?? 'remote';
  const state = STATES.find((x) => x === v.state) ?? 'offline';
  const url = str(v.url);
  const host = str(v.host);
  const error = str(v.error);
  return {
    id,
    name: str(v.name) || id,
    type,
    ...(url ? { url } : {}),
    ...(host ? { host } : {}),
    state,
    ...(error ? { error } : {}),
    proxy: readProxy(v.proxy),
  };
};

/** The desktop's state, or null when it is not one. Servers without an id are left out. */
export const readDesktopState = (v: unknown): IDesktopState | null => {
  if (!isRecord(v)) return null;
  const active = isRecord(v.active) ? v.active : {};
  return {
    mode: v.mode === 'own' ? 'own' : 'shared',
    browser: v.browser === 'remote' ? 'remote' : 'local',
    controlOptions: v.controlOptions === true,
    computer: readComputer(v.computer),
    active: { server: str(active.server) ?? null },
    servers: (Array.isArray(v.servers) ? v.servers : [])
      .map(readServer)
      .filter((s): s is IDesktopServer => s !== null),
  };
};

/** Electron's wrapping of an error thrown in the main process. */
const IPC_PREFIX = /^Error invoking remote method (?:'[^']*'|\S+):\s*(?:\w*Error:\s*)?/;

/** The message of a refused call, as the person should read it. */
export const errorText = (e: unknown): string => {
  const raw = e instanceof Error ? e.message : typeof e === 'string' ? e : '';
  return raw.replace(IPC_PREFIX, '').trim() || t('next.settings.desktop.failed');
};

/** An address the person typed, with https:// when it has no scheme. */
export const withScheme = (url: string): string => {
  const v = url.trim();
  if (!v) return '';
  return /^[a-z][a-z0-9+.-]*:\/\//i.test(v) ? v : `https://${v}`;
};

/** The host of an address, or the address itself when it is not one. */
export const hostOf = (url: string): string => {
  try {
    return new URL(withScheme(url)).hostname || url.trim();
  } catch {
    return url.trim();
  }
};

/** Where a server is: its address, this computer, or the ssh host. */
export const serverWhere = (s: IDesktopServer): string => {
  if (s.type === 'local') return t('next.settings.desktop.thisComputer');
  if (s.type === 'ssh') return t('next.settings.desktop.sshAt', { host: s.host ?? '' });
  return s.url ?? '';
};

export const STATE_TONE: Record<TDesktopServerState, 'ok' | 'warn' | 'err' | undefined> = {
  online: 'ok',
  connecting: undefined,
  auth: 'warn',
  offline: 'err',
  incompatible: 'err',
};

/** The name a new server gets when the person gives none. */
export const defaultName = (type: TDesktopServerType, url: string, host: string): string => {
  if (type === 'local') return t('next.settings.desktop.thisComputer');
  if (type === 'ssh') return host.trim();
  return hostOf(url);
};

/** The proxy of a call: trimmed, the password as typed (empty keeps the saved one). */
export const proxyArgs = (p: IProxyDraft): IProxyDraft => ({
  url: p.url.trim(),
  username: p.username.trim(),
  password: p.password,
  bypass: p.bypass.trim(),
});

export interface IAddDraft {
  type: TDesktopServerType;
  url: string;
  host: string;
  user: string;
  port: string;
  name: string;
  proxy: IProxyDraft;
}

/** The args of `server.add`; null while the form misses what the type needs. */
export const addArgs = (d: IAddDraft): Record<string, unknown> | null => {
  const url = d.type === 'remote' ? withScheme(d.url) : '';
  const host = d.type === 'ssh' ? d.host.trim() : '';
  if (d.type === 'remote' && !url) return null;
  if (d.type === 'ssh' && !host) return null;
  const portText = d.port.trim();
  const port = portText ? Number(portText) : DEFAULT_SSH_PORT;
  if (d.type === 'ssh' && (!Number.isInteger(port) || port < 1 || port > 65535)) return null;
  const proxy = d.type === 'remote' && d.proxy.url.trim() ? proxyArgs(d.proxy) : undefined;
  return {
    type: d.type,
    url,
    host,
    user: d.type === 'ssh' ? d.user.trim() : '',
    port: d.type === 'ssh' ? port : 0,
    name: d.name.trim() || defaultName(d.type, url, host),
    ...(proxy ? { proxy } : {}),
  };
};
