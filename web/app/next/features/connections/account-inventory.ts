import type { IConn } from '@/next/features/connections/api';
import type { ICliAccount } from '@/next/features/connections/cli-api';
import { MCP_AUTH, MCP_STATE, type IMcpServer } from '@/next/features/connections/mcp-api';
import { CONNECTION_STATE, HUB_AUTH, type IConnectorsList } from '@/next/features/connectors/api';

export type AccountState = 'ready' | 'signin' | 'denied' | 'unreachable' | 'disabled' | 'error' | 'unknown';
export type AccountRoute =
  'runtime' | 'agent-config' | 'holder' | 'no-path' | 'waiting' | 'hub-pending' | 'offline' | 'unknown';
export type AccountSource = 'native' | 'connector' | 'mcp' | 'cli';

export type AccountGrants =
  | { kind: 'scopes'; scopes: readonly string[] }
  | { kind: 'read-write' }
  | { kind: 'confirm' }
  | { kind: 'env-readonly' }
  | { kind: 'public' }
  | { kind: 'cli-session' }
  | { kind: 'unknown' };

export interface ConnectionAccount {
  source: AccountSource;
  id: string;
  provider: string;
  providerLabel?: string;
  name: string;
  identity: string;
  host: string;
  state: AccountState;
  route: AccountRoute;
  holder: string;
  primary?: boolean;
  capabilities: readonly string[];
  grants: AccountGrants;
  toolCount?: number;
  actions?: readonly string[];
}

const host = (raw: string): string => {
  try {
    const url = new URL(raw);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.host : '';
  } catch {
    return '';
  }
};

const stateOf = (state: string): AccountState => {
  switch (state) {
    case MCP_STATE.ok:
      return 'ready';
    case MCP_STATE.signin:
    case MCP_STATE.denied:
    case MCP_STATE.unreachable:
      return state;
    case 'error':
      return 'error';
    default:
      return 'unknown';
  }
};

// Runtime record IDs are namespaced by their source. Display names, hostnames and identity labels are not proof
// that two records have the same credentials. Do not use them to merge records or select an execution route.
export const accountKey = (account: Pick<ConnectionAccount, 'source' | 'id'>) =>
  `${account.source}:${account.id}`;

export const connectionAccounts = (
  native: readonly IConn[],
  mcp: readonly IMcpServer[],
  connectors: IConnectorsList | null,
  cli: readonly ICliAccount[] = [],
): ConnectionAccount[] => [
  ...native.map((c): ConnectionAccount => ({
    source: 'native',
    id: c.id,
    provider: c.kind,
    name: c.name,
    identity: c.me?.name || c.login,
    host: host(c.baseUrl),
    state: stateOf(c.state),
    route: 'runtime',
    holder: '',
    primary: c.primary,
    capabilities: c.capabilities,
    grants: c.env ? { kind: 'env-readonly' } : { kind: 'unknown' },
  })),
  ...mcp.map((s): ConnectionAccount => {
    let grants: AccountGrants = { kind: 'unknown' };
    if (s.scopes && s.scopes.length > 0) grants = { kind: 'scopes', scopes: s.scopes };
    else if (s.auth === MCP_AUTH.none) grants = { kind: 'public' };
    return {
      source: 'mcp',
      id: s.id,
      provider: s.catalogId || s.slug,
      name: s.name,
      identity: s.me,
      host: host(s.url),
      state: (s.agent ? s.agent.present : s.enabled) ? stateOf(s.state) : 'disabled',
      // A runtime-owned MCP server is exposed to agents through this machine's CLI proxy, not the browser.
      route: s.agent ? 'agent-config' : 'runtime',
      holder: '',
      capabilities: [],
      grants,
      toolCount: s.tools.length,
    };
  }),
  ...(connectors?.connections ?? []).map((c): ConnectionAccount => {
    const hub = c.hub?.managed ? c.hub : null;
    let route: AccountRoute = c.hubPending ? 'hub-pending' : 'runtime';
    if (hub) {
      if (hub.auth === HUB_AUTH.noPath) route = 'no-path';
      else if (hub.waiting) route = 'waiting';
      else if (!hub.machine) route = 'unknown';
      else route = hub.online ? 'holder' : 'offline';
    }
    const signin = c.next !== null || hub?.auth === HUB_AUTH.relogin || hub?.auth === HUB_AUTH.new;
    const state = signin
      ? 'signin'
      : c.hubPending || hub?.auth === HUB_AUTH.pending || hub?.auth === HUB_AUTH.noPath
        ? 'unknown'
        : c.state === CONNECTION_STATE.ok
          ? 'ready'
          : c.state === CONNECTION_STATE.error
            ? 'error'
            : 'unknown';
    const spec = connectors?.catalog.find((item) => item.id === c.connector);
    return {
      source: 'connector',
      id: c.id,
      provider: c.connector,
      providerLabel: spec?.title,
      name: c.name,
      identity: c.account,
      host: '',
      state,
      route,
      holder: hub?.machineName ?? '',
      capabilities: [],
      grants: spec?.actions?.length
        ? connectors?.confirmActions
          ? { kind: 'confirm' }
          : { kind: 'read-write' }
        : { kind: 'unknown' },
      toolCount: spec?.tools?.length,
      actions: spec?.actions,
    };
  }),
  ...cli.map((c): ConnectionAccount => ({
    source: 'cli',
    id: c.id,
    provider: c.tool,
    providerLabel: c.tool,
    name: c.name,
    identity: c.identity,
    host: c.host,
    state: stateOf(c.state),
    route: 'runtime',
    holder: '',
    capabilities: c.capabilities,
    grants: c.scopes.length > 0 ? { kind: 'scopes', scopes: c.scopes } : { kind: 'cli-session' },
  })),
];

export const accountMatches = (account: ConnectionAccount, query: string): boolean => {
  const text = query.trim().toLocaleLowerCase();
  if (!text) return true;
  return [account.name, account.provider, account.providerLabel ?? '', account.identity, account.host].some(
    (v) => v.toLocaleLowerCase().includes(text),
  );
};
