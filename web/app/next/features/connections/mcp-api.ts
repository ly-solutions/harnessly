// The person's MCP servers (internal/mcpconn, the runtime's <platform>/mcp routes) as the page reads and changes them:
// a catalog entry or a pasted address is probed, kept, and signed in to — in a popup of the service's own sign-in, with a
// typed header, or not at all. A typed credential goes one way only: the page sends it and never gets one back.
import {
  list,
  obj,
  optStr,
  orRefusal,
  str,
  type TConnAnswer,
  type TConnOutcome,
} from '@/next/features/connections/api';
import { getPage, sendBody, sendJson, sendPage } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;
/** A probe, a connect and a check reach the server itself (and its sign-in discovery): they get more time. */
const PROBE_TIMEOUT_MS = 30_000;
/** The first start of a local server downloads it (npx, uvx): the machine may take up to ~150 s to answer. */
const START_TIMEOUT_MS = 170_000;

/** The reasons the runtime refuses with ({error}); anything else is shown by its code. */
export const MCP_REASONS = [
  'denied',
  'unreachable',
  'not-found',
  'account-required',
  'bad-request',
  'signin-required',
  'oauth-failed',
  'stays-here',
] as const;

export const MCP_AUTH = { oauth: 'oauth', header: 'header', env: 'env', none: 'none' } as const;
export type TMcpAuth = (typeof MCP_AUTH)[keyof typeof MCP_AUTH];

/** The catalog's groups in the order the page shows them (mcpconn.Kinds). */
export const MCP_KINDS = [
  'mail',
  'calendar',
  'chat',
  'social',
  'meetings',
  'tasks',
  'docs',
  'files',
  'design',
  'media',
  'search',
  'research',
  'seo',
  'code',
  'cloud',
  'database',
  'monitoring',
  'support',
  'crm',
  'payments',
  'finance',
  'sites',
  'utility',
] as const;
export type TMcpKind = (typeof MCP_KINDS)[number];

/** «stdio» is a local server the runtime starts (npx, uvx); «api» is a plain HTTP API agents reach through the hub. */
export const MCP_TRANSPORT = { http: 'http', sse: 'sse', stdio: 'stdio', api: 'api' } as const;
export type TMcpTransport = (typeof MCP_TRANSPORT)[keyof typeof MCP_TRANSPORT];

/** How the server answered last. */
export const MCP_STATE = {
  ok: 'ok',
  signin: 'signin',
  denied: 'denied',
  unreachable: 'unreachable',
} as const;

/** The header a typed credential goes in when nothing says otherwise. */
export const DEFAULT_HEADER = 'Authorization';

export interface IMcpTool {
  name: string;
  description: string;
}

/** One key a local server or an API takes: what to ask the person for (never a value). */
export interface IMcpEnvField {
  name: string;
  label: string;
  /** Typed in a masked field. */
  secret: boolean;
  optional: boolean;
  hint: string;
  /** What the field holds when left alone; empty when there is none. */
  default: string;
}

/** What the person (or an agent for them) wrote about a service of their own (mcpconn.CustomMeta). */
export interface IMcpCustom {
  category: TMcpKind;
  /** The one character of its mark. */
  letter: string;
  about: string;
  aboutRu: string;
  can: readonly string[];
  canRu: readonly string[];
  steps: readonly string[];
  stepsRu: readonly string[];
  links: readonly IMcpLink[];
  /** Managed OAuth 2.0 provider (e.g. Google OAuth) when supported as primary sign-in alongside Env fallback. */
  oauth?: IMcpOAuthProvider | null;
  /** True when the runtime has deployment-managed OAuth client credentials configured. */
  oauthManaged?: boolean;
}

export interface IMcpServer {
  id: string;
  name: string;
  slug: string;
  url: string;
  transport: TMcpTransport;
  auth: TMcpAuth;
  headerName: string;
  catalogId: string;
  enabled: boolean;
  /** «ok», «signin», «denied», «unreachable». */
  state: string;
  /** Who or what it signs in as; empty when the server does not say. */
  me: string;
  /** OAuth scopes granted by the last sign-in, when the server reported them. */
  scopes?: readonly string[];
  tools: readonly IMcpTool[];
  /** Signs in with OAuth but lets no new app register: it takes a typed token here. */
  oauthUnavailable: boolean;
  /** The keys a local server or an API takes (specs only); empty for the others. */
  env: readonly IMcpEnvField[];
  /** Why a local server does not start, in short English («uvx is not installed on this machine»); empty when fine. */
  problem: string;
  guide: string;
  /** Set for a service of the person's own (catalogId is custom-<slug>): its description, which the page may change. */
  custom: IMcpCustom | null;
  /** Set for a server taken from an agent's own config. */
  agent: IMcpAgent | null;
  /** The person's other machines have it too: a removal takes it there as well. */
  shared?: boolean;
}

/** Where an agent's own config has the server, and whether it still does. */
export interface IMcpAgent {
  /** «plugin example-infra», «project /path», «codex», «claude user». */
  from: readonly string[];
  /** The agent has it in its config now and reaches it directly. */
  present: boolean;
  /** The keys it waits for: the safe's names the person puts them under. */
  missing: readonly string[];
}

const readAgent = (v: unknown): IMcpAgent | null => {
  if (typeof v !== 'object' || v === null) return null;
  const o = v as Record<string, unknown>;
  const strs = (x: unknown) => (Array.isArray(x) ? x.filter((s): s is string => typeof s === 'string') : []);
  const missing = Array.isArray(o.missing)
    ? o.missing
        .map((m) => (typeof m === 'object' && m !== null ? (m as { secret?: unknown }).secret : null))
        .filter((s): s is string => typeof s === 'string')
    : [];
  return { from: strs(o.from), present: o.present === true, missing };
};

export interface IMcpSyncResult {
  /** How many servers became connections. */
  added: number;
}

export interface IMcpOAuthProvider {
  provider: string;
  scopes: readonly string[];
  extraScopes: readonly string[];
}

export interface IMcpOAuthClient {
  clientId: string;
  clientSecret: string;
}

export interface IMcpSignInOptions {
  extraScopes?: boolean;
  clientId?: string;
  clientSecret?: string;
}

export interface IMcpCatalogEntry {
  id: string;
  name: string;
  /** Its group on the page. */
  kind: TMcpKind;
  url: string;
  transport: TMcpTransport;
  /** The sign-in the entry expects; connecting probes anyway, so a wrong hint corrects itself. */
  auth: TMcpAuth;
  headerName: string;
  /** Goes before a bare token in Authorization instead of «Bearer » («OAuth » for Yandex 360); empty for Bearer. */
  tokenPrefix: string;
  tokenUrl: string;
  docsUrl: string;
  blurb: string;
  blurbRu: string;
  /** The keys a local server or an API takes; empty for the others. */
  env: readonly IMcpEnvField[];
  /** «npx» or «uvx» for a local server, else empty. */
  runtime: string;
  /** A line on where to get the keys, when the entry has one. */
  guide: string;
  /** The service's own page (internal/mcpconn/service_pages.go): a longer description, what an agent can do, the
   * steps to connect and official links. Each is empty when the catalog has nothing for the service. */
  about: string;
  aboutRu: string;
  can: readonly string[];
  canRu: readonly string[];
  steps: readonly string[];
  stepsRu: readonly string[];
  links: readonly IMcpLink[];
  /** Managed OAuth 2.0 provider (e.g. Google OAuth) when supported as primary sign-in alongside Env fallback. */
  oauth?: IMcpOAuthProvider | null;
  /** True when the runtime has deployment-managed OAuth client credentials configured. */
  oauthManaged?: boolean;
}

export const MCP_LINK = {
  docs: 'docs',
  setup: 'setup',
  token: 'token',
  pricing: 'pricing',
  home: 'home',
} as const;
export type TMcpLink = (typeof MCP_LINK)[keyof typeof MCP_LINK];

/** One official page about a service. */
export interface IMcpLink {
  kind: TMcpLink;
  url: string;
}

export interface IMcpProbe {
  url: string;
  transport: TMcpTransport;
  auth: TMcpAuth;
  name: string;
  /** Signs in with OAuth but lets no new app register: it takes a typed token here. */
  oauthUnavailable: boolean;
  headerName: string;
}

export interface IMcpList {
  servers: readonly IMcpServer[];
  catalog: readonly IMcpCatalogEntry[];
}

const auth = (v: unknown): TMcpAuth => {
  if (v === MCP_AUTH.oauth || v === MCP_AUTH.header || v === MCP_AUTH.env || v === MCP_AUTH.none) return v;
  throw new Error('connections: mcp auth');
};
const kind = (v: unknown): TMcpKind => {
  const found = MCP_KINDS.find((item) => item === v);
  if (found === undefined) throw new Error('connections: mcp catalog kind');
  return found;
};
/** An omitted transport is streamable HTTP. */
const transport = (v: unknown): TMcpTransport => {
  if (v === undefined || v === null || v === MCP_TRANSPORT.http) return MCP_TRANSPORT.http;
  if (v === MCP_TRANSPORT.sse || v === MCP_TRANSPORT.stdio || v === MCP_TRANSPORT.api) return v;
  throw new Error('connections: mcp transport');
};

const readEnvField = (v: unknown): IMcpEnvField => {
  const o = obj(v, 'mcp env field');
  const name = str(o.name, 'env.name');
  const label = optStr(o.label, 'env.label');
  return {
    name,
    label: label === '' ? name : label,
    secret: o.secret === true,
    optional: o.optional === true,
    hint: optStr(o.hint, 'env.hint'),
    default: optStr(o.default, 'env.default'),
  };
};

/** The keys, tolerant of a runtime that does not send them. */
const readEnv = (v: unknown): readonly IMcpEnvField[] =>
  v === undefined || v === null ? [] : list(v, 'env', readEnvField);

const readTool = (v: unknown): IMcpTool => {
  const o = obj(v, 'mcp tool');
  return { name: str(o.name, 'tool.name'), description: optStr(o.description, 'tool.description') };
};

const strings = (v: unknown, what: string): readonly string[] =>
  v === undefined || v === null ? [] : list(v, what, (item) => str(item, what));

const readLink = (v: unknown): IMcpLink => {
  const o = obj(v, 'mcp link');
  const kindOf = Object.values(MCP_LINK).find((item) => item === o.kind);
  if (kindOf === undefined) throw new Error('connections: mcp link kind');
  return { kind: kindOf, url: str(o.url, 'link.url') };
};

const readCustom = (v: unknown): IMcpCustom | null => {
  if (v === undefined || v === null) return null;
  const o = obj(v, 'mcp custom');
  return {
    category: MCP_KINDS.find((item) => item === o.category) ?? 'utility',
    letter: optStr(o.letter, 'custom.letter'),
    about: optStr(o.about, 'custom.about'),
    aboutRu: optStr(o.aboutRu, 'custom.aboutRu'),
    can: strings(o.can, 'custom.can'),
    canRu: strings(o.canRu, 'custom.canRu'),
    steps: strings(o.steps, 'custom.steps'),
    stepsRu: strings(o.stepsRu, 'custom.stepsRu'),
    links: o.links === undefined || o.links === null ? [] : list(o.links, 'custom.links', readLink),
  };
};

export const readMcpServer = (v: unknown): IMcpServer => {
  const o = obj(v, 'mcp server');
  return {
    id: str(o.id, 'id'),
    name: str(o.name, 'name'),
    slug: str(o.slug, 'slug'),
    url: str(o.url, 'url'),
    transport: transport(o.transport),
    auth: auth(o.auth),
    headerName: optStr(o.headerName, 'headerName'),
    catalogId: optStr(o.catalogId, 'catalogId'),
    enabled: o.enabled === true,
    state: str(o.state, 'state'),
    me: optStr(o.me, 'me'),
    scopes: strings(o.scopes, 'scopes'),
    tools: list(o.tools, 'tools', readTool),
    oauthUnavailable: o.oauthUnavailable === true,
    env: readEnv(o.env),
    problem: optStr(o.problem, 'problem'),
    guide: optStr(o.guide, 'guide'),
    custom: readCustom(o.custom),
    agent: readAgent(o.agent),
  };
};

const readOAuthProvider = (v: unknown): IMcpOAuthProvider | null => {
  if (v === undefined || v === null) return null;
  const o = obj(v, 'mcp oauth provider');
  const provider = optStr(o.provider, 'oauth.provider');
  if (provider === '') return null;
  return {
    provider,
    scopes: strings(o.scopes, 'oauth.scopes'),
    extraScopes: strings(o.extraScopes, 'oauth.extraScopes'),
  };
};

export const readMcpCatalogEntry = (v: unknown): IMcpCatalogEntry => {
  const o = obj(v, 'mcp catalog entry');
  return {
    id: str(o.id, 'id'),
    name: str(o.name, 'name'),
    kind: kind(o.kind),
    // A local server has no address: its url is empty.
    url: optStr(o.url, 'url'),
    transport: transport(o.transport),
    auth: auth(o.auth),
    headerName: optStr(o.headerName, 'headerName'),
    tokenPrefix: optStr(o.tokenPrefix, 'tokenPrefix'),
    tokenUrl: optStr(o.tokenUrl, 'tokenUrl'),
    docsUrl: optStr(o.docsUrl, 'docsUrl'),
    blurb: optStr(o.blurb, 'blurb'),
    blurbRu: optStr(o.blurbRu, 'blurbRu'),
    env: readEnv(o.env),
    runtime: optStr(o.runtime, 'runtime'),
    guide: optStr(o.guide, 'guide'),
    about: optStr(o.about, 'about'),
    aboutRu: optStr(o.aboutRu, 'aboutRu'),
    can: strings(o.can, 'can'),
    canRu: strings(o.canRu, 'canRu'),
    steps: strings(o.steps, 'steps'),
    stepsRu: strings(o.stepsRu, 'stepsRu'),
    links: o.links === undefined || o.links === null ? [] : list(o.links, 'links', readLink),
    oauth: readOAuthProvider(o.oauth),
    oauthManaged: o.oauthManaged === true,
  };
};

export const readMcpProbe = (v: unknown): IMcpProbe => {
  const o = obj(v, 'mcp probe');
  return {
    url: str(o.url, 'url'),
    transport: transport(o.transport),
    auth: auth(o.auth),
    name: optStr(o.name, 'name'),
    oauthUnavailable: o.oauthUnavailable === true,
    headerName: optStr(o.headerName, 'headerName'),
  };
};

/** What a kept server still needs from the person: a sign-in in its popup, or a token. */
export interface IMcpAuthStart {
  auth: TMcpAuth;
  headerName: string;
  oauthUnavailable: boolean;
  tokenUrl: string;
}

export interface IMcpAdded {
  server: IMcpServer;
  /** null when the server connected at once. */
  authStart: IMcpAuthStart | null;
}

export const readAuthStart = (v: unknown): IMcpAuthStart => {
  const o = obj(v, 'mcp authStart');
  return {
    auth: auth(o.auth),
    headerName: optStr(o.headerName, 'authStart.headerName'),
    oauthUnavailable: o.oauthUnavailable === true,
    tokenUrl: optStr(o.tokenUrl, 'authStart.tokenUrl'),
  };
};

const readServers = (o: Record<string, unknown>): readonly IMcpServer[] => {
  const shared: readonly unknown[] = Array.isArray(o.shared) ? o.shared : [];
  return list(o.servers, 'servers', readMcpServer).map((server) =>
    shared.includes(server.id) ? { ...server, shared: true } : server,
  );
};
const readList = orRefusal((o): IMcpList => ({
  servers: readServers(o),
  catalog: list(o.catalog, 'catalog', readMcpCatalogEntry),
}));
const readServersOnly = orRefusal(readServers);
const readProbed = orRefusal((o) => readMcpProbe(o.probe));
const readOne = orRefusal((o) => readMcpServer(o.server));
const readAdded = orRefusal((o): IMcpAdded => ({
  server: readMcpServer(o.server),
  authStart: o.authStart === undefined || o.authStart === null ? null : readAuthStart(o.authStart),
}));
const readSignIn = orRefusal((o) => str(o.authUrl, 'authUrl'));
/** DELETE answers 204: nothing to read but a refusal. */
const readRemoved = (v: unknown): TConnAnswer<true> =>
  v === null ? true : orRefusal(() => true as const)(v);

const path = (machine: MachineId, rest: `/${string}`) => runtimePath(platformPath(rest), machine);
const one = (id: string, rest = ''): `/${string}` => `/mcp/${encodeURIComponent(id)}${rest}`;

const catalogCache = new Map<string, readonly IMcpCatalogEntry[]>();

/** Clears the cached static MCP catalog (all machines when omitted). */
export const clearMcpCatalogCache = (machine?: MachineId) => {
  if (machine === undefined) catalogCache.clear();
  else catalogCache.delete(machine);
};

export interface ILoadMcpOptions {
  /** Reuse the cached catalog and ask the runtime for servers only (`?catalog=0`). */
  serversOnly?: boolean;
}

export const loadMcp = async (
  machine: MachineId,
  options?: ILoadMcpOptions,
): Promise<TConnOutcome<IMcpList>> => {
  const cached = catalogCache.get(machine);
  if (cached !== undefined && options?.serversOnly) {
    const res = await getPage(path(machine, '/mcp?catalog=0'), readServersOnly, TIMEOUT_MS);
    if (!('ok' in res)) return res;
    if ('refused' in res.value) return { ok: true, value: res.value };
    return { ok: true, value: { servers: res.value, catalog: cached } };
  }
  const res = await getPage(path(machine, '/mcp'), readList, TIMEOUT_MS);
  if ('ok' in res && !('refused' in res.value)) {
    catalogCache.set(machine, res.value.catalog);
  }
  return res;
};

/** What a pasted address is: its transport and how it signs in. */
export const probeMcp = (machine: MachineId, url: string): Promise<TConnOutcome<IMcpProbe>> =>
  sendBody('POST', path(machine, '/mcp/probe'), { url }, readProbed, PROBE_TIMEOUT_MS);

export interface IMcpHeader {
  name: string;
  value: string;
}

export interface IMcpAddInput {
  url: string;
  name: string;
  catalogId: string;
  transport: TMcpTransport | null;
  header: IMcpHeader | null;
  /** Start a separate sign-in at this exact account's existing endpoint. */
  anotherAccountOf?: string;
  /** The keys of a local server or an API by variable name; null for the others. */
  env?: Readonly<Record<string, string>> | null;
  /** Choose "oauth" (Google OAuth) or "env" (manual keys / API key) when a catalog entry supports both. */
  authMode?: 'oauth' | 'env';
  /** Custom OAuth client credentials for self-hosted setups without a deployment-managed client. */
  oauthClient?: IMcpOAuthClient;
}

/** A local server or an API (no sign-in of its own, only keys). */
export const isKeyedTransport = (transport: TMcpTransport): boolean =>
  transport === MCP_TRANSPORT.stdio || transport === MCP_TRANSPORT.api;

const startsServer = (input: IMcpAddInput): boolean =>
  (input.env !== undefined && input.env !== null) ||
  (input.transport !== null && isKeyedTransport(input.transport));

/** Keeps the server; one that signs in with OAuth is kept in state «signin» until the person does. */
export const addMcp = async (machine: MachineId, input: IMcpAddInput): Promise<TConnOutcome<IMcpAdded>> => {
  const res = await sendBody(
    'POST',
    path(machine, '/mcp'),
    {
      // A local server has no address: the machine knows it by its catalog id.
      ...(input.url === '' ? {} : { url: input.url }),
      ...(input.name === '' ? {} : { name: input.name }),
      ...(input.catalogId === '' ? {} : { catalogId: input.catalogId }),
      ...(input.transport === null ? {} : { transport: input.transport }),
      ...(input.header === null ? {} : { header: input.header }),
      ...(input.anotherAccountOf === undefined ? {} : { anotherAccountOf: input.anotherAccountOf }),
      ...(input.env === undefined || input.env === null ? {} : { env: input.env }),
      ...(input.authMode === undefined ? {} : { authMode: input.authMode }),
      ...(input.oauthClient === undefined ? {} : { oauthClient: input.oauthClient }),
    },
    readAdded,
    // A local server is downloaded and started before the machine answers.
    startsServer(input) ? START_TIMEOUT_MS : PROBE_TIMEOUT_MS,
  );
  if ('ok' in res && !('refused' in res.value)) catalogCache.delete(machine);
  return res;
};

/**
 * Where the service's own sign-in is. The runtime builds its callback on the page's origin; the callback's page leads
 * back to `returnTo` (a path of this page) when it has no opener to tell.
 */
export const startMcpSignIn = (
  machine: MachineId,
  id: string,
  origin: string,
  returnTo: string,
  options?: IMcpSignInOptions,
): Promise<TConnOutcome<string>> =>
  sendBody(
    'POST',
    path(machine, one(id, '/signin')),
    {
      origin,
      returnTo,
      ...(options?.extraScopes ? { extraScopes: true } : {}),
      ...(options?.clientId ? { clientId: options.clientId } : {}),
      ...(options?.clientSecret ? { clientSecret: options.clientSecret } : {}),
    },
    readSignIn,
    TIMEOUT_MS,
  );

export const setMcpHeader = (
  machine: MachineId,
  id: string,
  header: IMcpHeader,
): Promise<TConnOutcome<IMcpServer>> =>
  sendBody('PUT', path(machine, one(id, '/header')), header, readOne, PROBE_TIMEOUT_MS);

/** New keys for a local server or an API; a key left empty stays as it is. */
export const setMcpEnv = (
  machine: MachineId,
  id: string,
  env: Readonly<Record<string, string>>,
): Promise<TConnOutcome<IMcpServer>> =>
  sendBody('PUT', path(machine, one(id, '/env')), { env }, readOne, START_TIMEOUT_MS);

/** Asks the server again (initialize and tools/list through its sign-in): its state and tools as they are now. */
export const checkMcp = (machine: MachineId, id: string): Promise<TConnOutcome<IMcpServer>> =>
  sendPage('POST', path(machine, one(id, '/check')), readOne, PROBE_TIMEOUT_MS);

export const renameMcp = (machine: MachineId, id: string, name: string): Promise<TConnOutcome<IMcpServer>> =>
  sendJson(path(machine, one(id)), { name }, readOne, TIMEOUT_MS);

export const enableMcp = (
  machine: MachineId,
  id: string,
  enabled: boolean,
): Promise<TConnOutcome<IMcpServer>> => sendJson(path(machine, one(id)), { enabled }, readOne, TIMEOUT_MS);

export const removeMcp = (machine: MachineId, id: string): Promise<TConnOutcome<true>> =>
  sendPage('DELETE', path(machine, one(id)), readRemoved, TIMEOUT_MS);

/** A service of the person's own, as the form sends it (mcpconn.CustomInput). */
export interface IOwnServiceInput {
  kind: 'mcp' | 'api' | 'local';
  name: string;
  url?: string;
  headerName?: string;
  keys?: readonly { name: string; label?: string; optional?: boolean }[];
  apiHeaders?: Readonly<Record<string, string>>;
  checkPath?: string;
  command?: readonly string[];
  category?: TMcpKind;
}

/** Makes a service of the person's own from the form: the keys typed go to the safe and come back nowhere. */
export const addOwnService = (
  machine: MachineId,
  input: IOwnServiceInput,
  values: Readonly<Record<string, string>>,
): Promise<TConnOutcome<IMcpAdded>> =>
  sendBody('POST', path(machine, '/mcp/custom'), { input, values }, readAdded, START_TIMEOUT_MS);

/** What the page may rewrite of a service of its own: the name and the description. */
export interface IOwnDescription {
  name: string;
  category: TMcpKind;
  about: string;
  aboutRu: string;
  can: readonly string[];
  canRu: readonly string[];
  steps: readonly string[];
  stepsRu: readonly string[];
  letter: string;
}

export const describeOwnService = (
  machine: MachineId,
  id: string,
  d: IOwnDescription,
): Promise<TConnOutcome<IMcpServer>> => {
  const { name, ...custom } = d;
  return sendJson(path(machine, one(id)), { name, custom }, readOne, TIMEOUT_MS);
};

/** Reads the agents' own configs again now (Claude Code, its plugins and projects, Codex) and makes their servers
 * connections; the list is read again after it. */
export const syncMcp = (machine: MachineId): Promise<TConnOutcome<IMcpSyncResult>> =>
  sendBody(
    'POST',
    path(machine, '/mcp/sync'),
    {},
    (v): IMcpSyncResult => ({
      added: typeof (v as { new?: unknown } | null)?.new === 'number' ? (v as { new: number }).new : 0,
    }),
    PROBE_TIMEOUT_MS,
  );
