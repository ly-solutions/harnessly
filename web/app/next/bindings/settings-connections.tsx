// Settings → Connections on the machine the person has open: the list read when the page opens, every change taken
// only from the machine's answer (a refused one leaves the list as it was). Its MCP servers are a part of their own
// under it, read on their own: a machine without them still shows its trackers and wikis.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { connectionAccounts } from '@/next/features/connections/account-inventory';
import AccountScreen, { type AccountLoadProblem } from '@/next/features/connections/account-screen';
import {
  checkCliConnection,
  loadCliConnections,
  loginCliConnection,
  type ICliAccount,
  type TCliOutcome,
} from '@/next/features/connections/cli-api';
import CliManage from '@/next/features/connections/cli-manage';
import UnifiedCatalog from '@/next/features/connections/unified-catalog';
import ExtSyncLine from '@/next/features/settings/ext-providers-sync';
import type { IExtSync } from '@/next/features/settings/ext-providers-api';
import {
  loadPersonSync,
  syncConnectionsNow,
  syncOutcome,
  turnConnectionsSync,
} from '@/next/features/settings/person-sync-api';
import { SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import { draftText, NEW_CHAT, setDraftText } from '@/next/stores/drafts';
import { pageText } from '@/next/bindings/outcome';
import {
  checkConnection,
  connectLink,
  detectLink,
  isConnRefusal,
  loadConnections,
  makePrimary,
  removeConnection,
  renameConnection,
  type IConn,
  type TConnOutcome,
} from '@/next/features/connections/api';
import ConnectionsSection from '@/next/features/connections/connections-section';
import {
  checkConnector,
  connectConnector,
  discoverConnector,
  hubStepOf,
  isConnectorRefusal,
  loadConnectors,
  mergeConnectorHub,
  moveConnectorHub,
  setConnectorHub,
  signinConnectorHub,
  reissueConnector,
  loadConnectorRules,
  setConnectorRule,
  removeConnector,
  type IConnectorConn,
  type IConnectorHubInput,
  type IConnectorRuleInput,
  type IConnectorsList,
  type TConnectorOutcome,
} from '@/next/features/connectors/api';
import ConnectorsSection from '@/next/features/connectors/connectors-section';
import DevTracePanel from '@/next/features/devmode/trace-panel';
import {
  addMcp,
  addOwnService,
  describeOwnService,
  checkMcp,
  enableMcp,
  loadMcp,
  probeMcp,
  removeMcp,
  renameMcp,
  setMcpEnv,
  setMcpHeader,
  startMcpSignIn,
  syncMcp,
  type IMcpList,
  type IMcpServer,
  type IMcpSignInOptions,
} from '@/next/features/connections/mcp-api';
import { triggerApi } from '@/next/features/connections/triggers-api';
import { appConfig } from '@/platform/config';
import { mcpReasonText, needsPerson, withServer } from '@/next/features/connections/mcp-model';
import McpSection, { type TSignInStart } from '@/next/features/connections/mcp-section';
import { reasonText, withConn, withPrimary } from '@/next/features/connections/model';
import type { MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';

type TLoad = { k: 'loading' } | { k: 'failed'; text: string } | { k: 'ready'; conns: readonly IConn[] };

/** An answer as the words of why it was not taken, or the value. */
const outcome = <T,>(res: TConnOutcome<T>): { value: T } | { error: string } => {
  if (!('ok' in res)) return { error: pageText(res) };
  if (isConnRefusal(res.value)) return { error: reasonText(res.value.refused) };
  return { value: res.value };
};

type TMcpLoad =
  | { k: 'loading' }
  | { k: 'failed'; text: string }
  /** A machine whose runtime has no MCP routes yet: the part is not shown. */
  | { k: 'absent' }
  | { k: 'ready'; mcp: IMcpList };

/** An answer of the MCP routes as the words of why it was not taken, or the value. */
const mcpOutcome = <T,>(res: TConnOutcome<T>): { value: T } | { error: string } => {
  if (!('ok' in res)) return { error: pageText(res) };
  if (isConnRefusal(res.value)) return { error: mcpReasonText(res.value.refused) };
  return { value: res.value };
};

/** The part of the page under trackers and wikis: the machine's MCP servers and the catalog. */
const useMcpSettings = (machine: MachineId, item: string | null, hubConfigured: boolean | undefined) => {
  const [state, setState] = useState<TMcpLoad>({ k: 'loading' });
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let live = true;
    void loadMcp(machine).then((res) => {
      if (!live) return;
      if ('r' in res && res.r === 'failed' && res.code === 'http' && res.status === 404) {
        setState((cur) => (cur.k === 'ready' ? cur : { k: 'absent' }));
        return;
      }
      const got = mcpOutcome(res);
      if ('value' in got) setState({ k: 'ready', mcp: got.value });
      else setState((cur) => (cur.k === 'ready' ? cur : { k: 'failed', text: got.error }));
    });
    return () => {
      live = false;
    };
  }, [machine, attempt]);

  const retry = useCallback(() => {
    setState({ k: 'loading' });
    setAttempt((n) => n + 1);
  }, []);

  /** Reads the list again in place: a failed read keeps what the page shows. */
  const refresh = useCallback(async () => {
    const got = mcpOutcome(await loadMcp(machine, { serversOnly: true }));
    if ('value' in got) setState({ k: 'ready', mcp: got.value });
  }, [machine]);

  const servers = state.k === 'ready' ? state.mcp.servers : null;
  const waitsForPerson = servers !== null && servers.some(needsPerson);
  // A sign-in finished in a window the page lost track of (a new tab, a cut opener) shows when the person is back.
  useEffect(() => {
    if (!waitsForPerson) return;
    const onFocus = () => void refresh();
    window.addEventListener('focus', onFocus);
    return () => window.removeEventListener('focus', onFocus);
  }, [waitsForPerson, refresh]);

  /** Takes the machine's answer into the list. */
  const change = (next: (servers: readonly IMcpServer[]) => readonly IMcpServer[]) =>
    setState((cur) =>
      cur.k === 'ready' ? { k: 'ready', mcp: { ...cur.mcp, servers: next(cur.mcp.servers) } } : cur,
    );

  /** One server's change: the answer replaces its row. */
  const replaced = async (res: Promise<TConnOutcome<IMcpServer>>): Promise<string | null> => {
    const got = mcpOutcome(await res);
    if ('error' in got) return got.error;
    change((all) => withServer(all, got.value));
    return null;
  };

  const signIn = useCallback(
    async (id: string, options?: IMcpSignInOptions): Promise<TSignInStart> => {
      const got = mcpOutcome(
        await startMcpSignIn(
          machine,
          id,
          window.location.origin,
          `${window.location.pathname}${window.location.search}`,
          options,
        ),
      );
      return 'error' in got ? { error: got.error } : { authUrl: got.value };
    },
    [machine],
  );

  const render = (catalogOnly = false) =>
    state.k === 'absent' ? null : (
      <McpSection
        catalogOnly={catalogOnly}
        mcp={state.k === 'ready' ? state.mcp : null}
        failed={state.k === 'failed' ? { reason: state.text, onRetry: retry } : null}
        item={item}
        onOpen={(next) =>
          goTo(
            next === null
              ? { kind: ROUTE.settings, section: 'connections' }
              : { kind: ROUTE.settings, section: 'connections', item: next },
          )
        }
        onProbe={async (url) => {
          const got = mcpOutcome(await probeMcp(machine, url));
          return 'error' in got ? { error: got.error } : { probe: got.value };
        }}
        onAdd={async (input) => {
          const got = mcpOutcome(await addMcp(machine, input));
          if ('error' in got) return { error: got.error };
          change((all) => withServer(all, got.value.server));
          return got.value;
        }}
        onAddOwn={async (input, values) => {
          const got = mcpOutcome(await addOwnService(machine, input, values));
          if ('error' in got) return { error: got.error };
          change((all) => withServer(all, got.value.server));
          return got.value;
        }}
        onSignIn={signIn}
        onRefresh={refresh}
        triggers={(server) => {
          const config = appConfig();
          return triggerApi(
            machine,
            server.id,
            config.hubLink,
            config.features['unified-connections'],
            hubConfigured,
          );
        }}
        onRescan={async () => {
          const got = mcpOutcome(await syncMcp(machine));
          if ('error' in got) return got.error;
          await refresh();
          return null;
        }}
        onDescribe={(id, description) => replaced(describeOwnService(machine, id, description))}
        onHeader={(id, header) => replaced(setMcpHeader(machine, id, header))}
        onEnv={(id, env) => replaced(setMcpEnv(machine, id, env))}
        onCheck={(id) => replaced(checkMcp(machine, id))}
        onRename={(id, name) => replaced(renameMcp(machine, id, name))}
        onEnable={(id, enabled) => replaced(enableMcp(machine, id, enabled))}
        onRemove={async (id) => {
          const got = mcpOutcome(await removeMcp(machine, id));
          if ('error' in got) return got.error;
          change((all) => all.filter((server) => server.id !== id));
          return null;
        }}
      />
    );
  return { state, retry, render };
};

/** How often the connectors are read again while a pairing step is open. */
const STEP_POLL_MS = 3_000;

type TConnectorsLoad =
  | { k: 'loading' }
  | { k: 'failed'; text: string }
  /** A machine whose runtime has no connector routes yet: the part is not shown. */
  | { k: 'absent' }
  | { k: 'ready'; list: IConnectorsList };

/** An answer of the connector routes as the words of why it was not taken, or the value. */
const connectorOutcome = <T,>(res: TConnectorOutcome<T>): { value: T } | { error: string } => {
  if (!('ok' in res)) return { error: pageText(res) };
  if (isConnectorRefusal(res.value)) return { error: res.value.message || reasonText(res.value.refused) };
  return { value: res.value };
};

const withConnector = (all: readonly IConnectorConn[], conn: IConnectorConn): readonly IConnectorConn[] =>
  all.some((c) => c.id === conn.id) ? all.map((c) => (c.id === conn.id ? conn : c)) : [...all, conn];

/** The part of the page with the person's mail, calendars, feeds: the connections and the catalog. */
const useConnectorSettings = (machine: MachineId) => {
  const [state, setState] = useState<TConnectorsLoad>({ k: 'loading' });
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let live = true;
    void loadConnectors(machine).then((res) => {
      if (!live) return;
      if ('r' in res && res.r === 'failed' && res.code === 'http' && res.status === 404) {
        setState((cur) => (cur.k === 'ready' ? cur : { k: 'absent' }));
        return;
      }
      const got = connectorOutcome(res);
      if ('value' in got) setState({ k: 'ready', list: got.value });
      else setState((cur) => (cur.k === 'ready' ? cur : { k: 'failed', text: got.error }));
    });
    return () => {
      live = false;
    };
  }, [machine, attempt]);

  const retry = useCallback(() => {
    setState({ k: 'loading' });
    setAttempt((n) => n + 1);
  }, []);

  // Pairing and hub transfers can finish while this page is open. Do not overlap slow offline
  // requests, or erase one-time webhook details from the create response on a background refresh.
  const stepOpen = state.k === 'ready' && state.list.connections.some((c) => c.next !== null);
  const hubPending = state.k === 'ready' && state.list.connections.some((c) => c.hubPending);
  const pollMs = stepOpen ? STEP_POLL_MS : hubPending ? 15_000 : 0;
  useEffect(() => {
    if (!pollMs) return undefined;
    let live = true;
    let timer: number;
    const poll = async () => {
      const got = connectorOutcome(await loadConnectors(machine));
      if (!live) return;
      if ('value' in got)
        setState((cur) => {
          if (cur.k !== 'ready') return cur;
          const shown = new Map(
            cur.list.connections.filter((c) => c.shown.length).map((c) => [c.id, c.shown]),
          );
          const connections = got.value.connections.map((c) => ({ ...c, shown: shown.get(c.id) ?? c.shown }));
          return { k: 'ready', list: { ...got.value, connections } };
        });
      timer = window.setTimeout(() => void poll(), pollMs);
    };
    timer = window.setTimeout(() => void poll(), pollMs);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [machine, pollMs]);

  const change = (next: (conns: readonly IConnectorConn[]) => readonly IConnectorConn[]) =>
    setState((cur) =>
      cur.k === 'ready'
        ? { k: 'ready', list: { ...cur.list, connections: next(cur.list.connections) } }
        : cur,
    );

  const loadRules = useCallback(
    async (id: string) => {
      const got = connectorOutcome(await loadConnectorRules(machine, id));
      return 'error' in got ? got.error : got.value;
    },
    [machine],
  );
  const setRule = useCallback(
    async (id: string, input: IConnectorRuleInput) => {
      const got = connectorOutcome(await setConnectorRule(machine, id, input));
      return 'error' in got ? got.error : got.value;
    },
    [machine],
  );

  const replaced = async (res: Promise<TConnectorOutcome<IConnectorConn>>): Promise<string | null> => {
    const got = connectorOutcome(await res);
    if ('error' in got) return got.error;
    change((all) => withConnector(all, got.value));
    return null;
  };

  // The hub's switch: the connection comes back with its `hub`; a refusal that asks the person something goes up as is.
  const setHub = async (id: string, input: IConnectorHubInput) => {
    const res = await setConnectorHub(machine, id, input);
    if ('ok' in res && isConnectorRefusal(res.value)) {
      const step = hubStepOf(res.value);
      if (step !== null) return step;
    }
    const got = connectorOutcome(res);
    if ('error' in got) return got.error;
    change((all) => withConnector(all, got.value));
    return null;
  };
  const mergeHub = async (id: string, connection: string) => {
    const got = connectorOutcome(await mergeConnectorHub(machine, id, connection));
    if ('error' in got) return got.error;
    const list = connectorOutcome(await loadConnectors(machine));
    if ('value' in list) setState({ k: 'ready', list: list.value });
    return null;
  };
  const moveHub = async (connection: string) => {
    const got = connectorOutcome(await moveConnectorHub(machine, connection));
    if ('error' in got) return got.error;
    const list = connectorOutcome(await loadConnectors(machine));
    if ('value' in list) setState({ k: 'ready', list: list.value });
    return null;
  };
  const signinHub = async (id: string) => {
    const got = connectorOutcome(await signinConnectorHub(machine, id));
    return 'error' in got ? got.error : { url: got.value };
  };

  const traceConns = useMemo(
    () => (state.k === 'ready' ? state.list.connections.map((c) => ({ id: c.id, name: c.name })) : []),
    [state],
  );

  const render = (mode?: 'catalog' | 'account' | 'waiting', accountId?: string, only?: string) =>
    state.k === 'absent' ? null : (
      <>
        <ConnectorsSection
          mode={mode}
          only={only}
          accountId={accountId}
          ruled={state.k === 'ready' ? state.list.ruled : undefined}
          hubConfigured={state.k === 'ready' && state.list.hubConfigured}
          hubAvailable={state.k === 'ready' && state.list.hubAvailable}
          onHub={setHub}
          onHubMerge={mergeHub}
          onHubSignin={signinHub}
          hubWaiting={state.k === 'ready' ? state.list.hubWaiting : undefined}
          onHubMove={moveHub}
          onRules={loadRules}
          onSetRule={setRule}
          catalog={state.k === 'ready' ? state.list.catalog : null}
          connections={state.k === 'ready' ? state.list.connections : null}
          failed={state.k === 'failed' ? { reason: state.text, onRetry: retry } : null}
          onConnect={(input) => replaced(connectConnector(machine, input))}
          onDiscover={async (input) => {
            const got = connectorOutcome(await discoverConnector(machine, input));
            return 'error' in got ? got.error : got.value;
          }}
          onCheck={(id) => replaced(checkConnector(machine, id))}
          onReissue={(id) => replaced(reissueConnector(machine, id))}
          onRemove={async (id) => {
            const got = connectorOutcome(await removeConnector(machine, id));
            if ('error' in got) return got.error;
            change((all) => all.filter((c) => c.id !== id));
            return null;
          }}
        />
        {(mode === undefined || mode === 'catalog') && <DevTracePanel machine={machine} conns={traceConns} />}
      </>
    );
  return { state, retry, render };
};

/**
 * A service's page opens from the top, and the list it came from is found where it was left: the page keeps the scroll
 * position of the list while a service is open (the list stays mounted, only hidden) and puts it back on return.
 */
const useListScroll = (item: string | null) => {
  const root = useRef<HTMLDivElement>(null);
  const left = useRef<number | null>(null);
  useLayoutEffect(() => {
    const scroller = root.current?.closest('.hx-set__page');
    if (!(scroller instanceof HTMLElement)) return;
    if (item !== null) {
      left.current ??= scroller.scrollTop;
      scroller.scrollTo({ top: 0 });
    } else if (left.current !== null) {
      scroller.scrollTo({ top: left.current });
      left.current = null;
    }
  }, [item]);
  return root;
};

interface IConnectionsPageProps {
  machine: MachineId;
  start?: string;
  /** The service whose page is open (the address's `item`); null: the list. */
  item?: string | null;
}

export const ConnectionsPage = (props: IConnectionsPageProps) => (
  <ConnectionsSettings
    key={props.machine}
    {...props}
    unified={appConfig().features['unified-connections'] === true}
  />
);

type TCliLoad =
  | { k: 'loading' }
  | { k: 'absent' }
  | { k: 'failed'; text: string }
  | { k: 'ready'; accounts: readonly ICliAccount[] };

const cliOutcome = <T,>(res: TCliOutcome<T>): { value: T } | { error: string } => {
  if (!('ok' in res)) return { error: pageText(res) };
  if (isConnRefusal(res.value)) return { error: reasonText(res.value.refused) };
  return { value: res.value };
};

const useCliSettings = (machine: MachineId, enabled: boolean) => {
  const [state, setState] = useState<TCliLoad>({ k: enabled ? 'loading' : 'absent' });
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (!enabled) return;
    let live = true;
    void loadCliConnections(machine).then((res) => {
      if (!live) return;
      // An older runtime has no such list.
      if ('r' in res && res.r === 'failed' && res.code === 'http' && res.status === 404) {
        setState((cur) => (cur.k === 'ready' ? cur : { k: 'absent' }));
        return;
      }
      const got = cliOutcome(res);
      if ('value' in got) setState({ k: 'ready', accounts: got.value });
      else setState((cur) => (cur.k === 'ready' ? cur : { k: 'failed', text: got.error }));
    });
    return () => {
      live = false;
    };
  }, [machine, enabled, attempt]);

  const retry = () => {
    setState({ k: 'loading' });
    setAttempt((n) => n + 1);
  };

  const replace = (acc: ICliAccount) =>
    setState((cur) =>
      cur.k === 'ready'
        ? { k: 'ready', accounts: cur.accounts.map((item) => (item.id === acc.id ? acc : item)) }
        : cur,
    );

  const check = async (id: string): Promise<string | null> => {
    const got = cliOutcome(await checkCliConnection(machine, id));
    if ('error' in got) return got.error;
    replace(got.value);
    return null;
  };

  const login = async (id: string, input: { host: string; token: string }): Promise<string | null> => {
    const got = cliOutcome(await loginCliConnection(machine, id, input));
    if ('error' in got) return got.error;
    replace(got.value);
    return null;
  };

  return { state: enabled ? state : ({ k: 'absent' } as const), retry, check, login };
};

const ConnectionsSettings = ({
  machine,
  start,
  item = null,
  unified,
}: IConnectionsPageProps & { unified: boolean }) => {
  const root = useListScroll(item);
  const connectors = useConnectorSettings(machine);
  const mcp = useMcpSettings(
    machine,
    item,
    connectors.state.k === 'ready' ? connectors.state.list.hubConfigured : undefined,
  );
  const cli = useCliSettings(machine, unified);
  const [state, setState] = useState<TLoad>({ k: 'loading' });
  const [attempt, setAttempt] = useState(0);
  // How the list follows the person; none from a machine without a hub's safe and from a runtime of before.
  const [sync, setSync] = useState<{ machine: MachineId; value: IExtSync } | null>(null);
  useEffect(() => {
    let live = true;
    void loadPersonSync(machine).then((got) => {
      if (live) setSync(got?.connections ? { machine, value: got.connections } : null);
    });
    return () => {
      live = false;
    };
  }, [machine]);

  useEffect(() => {
    let live = true;
    void loadConnections(machine).then((res) => {
      if (!live) return;
      const got = outcome(res);
      if ('value' in got) setState({ k: 'ready', conns: got.value });
      else setState((cur) => (cur.k === 'ready' ? cur : { k: 'failed', text: got.error }));
    });
    return () => {
      live = false;
    };
  }, [machine, attempt]);

  const retry = useCallback(() => {
    setState({ k: 'loading' });
    setAttempt((n) => n + 1);
  }, []);

  /** Takes the machine's answer into the list. */
  const change = (next: (conns: readonly IConn[]) => readonly IConn[]) =>
    setState((cur) => (cur.k === 'ready' ? { k: 'ready', conns: next(cur.conns) } : cur));

  /** One connection's change: the answer replaces its row. */
  const replaced = async (res: Promise<TConnOutcome<IConn>>): Promise<string | null> => {
    const got = outcome(await res);
    if ('error' in got) return got.error;
    change((conns) => withConn(conns, got.value));
    return null;
  };

  /** Shows the sync as the machine answered, then reads the list: a round may have changed it. */
  const tookSync = async (res: ReturnType<typeof syncConnectionsNow>): Promise<string | null> => {
    const got = syncOutcome(await res);
    if ('error' in got) return got.error;
    setSync({ machine, value: got.sync });
    setAttempt((n) => n + 1);
    return null;
  };
  const syncLine =
    item === null && sync?.machine === machine ? (
      <ExtSyncLine
        title={t('next.connections.sync.title')}
        sync={sync.value}
        onSync={(on) => tookSync(turnConnectionsSync(machine, on))}
        onSyncNow={() => tookSync(syncConnectionsNow(machine))}
      />
    ) : null;

  const native = (showRows = true, accountId?: string, initialStart = start) => (
    <ConnectionsSection
      showRows={showRows}
      accountId={accountId}
      connections={state.k === 'ready' ? state.conns : null}
      failed={state.k === 'failed' ? { reason: state.text, onRetry: retry } : null}
      start={initialStart}
      onDetect={async (url) => {
        const got = outcome(await detectLink(machine, url));
        return 'error' in got ? { error: got.error } : { detection: got.value };
      }}
      onConnect={(input) => replaced(connectLink(machine, input))}
      onCheck={(id) => replaced(checkConnection(machine, id))}
      onRename={(id, name) => replaced(renameConnection(machine, id, name))}
      onPrimary={async (id) => {
        const got = outcome(await makePrimary(machine, id));
        if ('error' in got) return got.error;
        change((conns) => withPrimary(conns, got.value));
        return null;
      }}
      onRemove={async (id) => {
        const got = outcome(await removeConnection(machine, id));
        if ('error' in got) return got.error;
        change((conns) => conns.filter((conn) => conn.id !== id));
        return null;
      }}
    />
  );

  if (!unified) {
    return (
      <div className="hx-cn" ref={root} data-service={item !== null || undefined}>
        <div className="hx-cn__lists" hidden={item !== null}>
          {syncLine}
          {native()}
          {connectors.render()}
        </div>
        {mcp.render()}
      </div>
    );
  }

  const cliAccounts = cli.state.k === 'ready' ? cli.state.accounts : [];
  const accounts = connectionAccounts(
    state.k === 'ready' ? state.conns : [],
    mcp.state.k === 'ready' ? mcp.state.mcp.servers : [],
    connectors.state.k === 'ready' ? connectors.state.list : null,
    cliAccounts,
  );
  const problems: AccountLoadProblem[] = [];
  if (state.k === 'failed') problems.push({ source: 'native', reason: state.text, retry });
  if (mcp.state.k === 'failed') problems.push({ source: 'mcp', reason: mcp.state.text, retry: mcp.retry });
  if (connectors.state.k === 'failed') {
    problems.push({ source: 'connector', reason: connectors.state.text, retry: connectors.retry });
  }
  if (cli.state.k === 'failed') problems.push({ source: 'cli', reason: cli.state.text, retry: cli.retry });
  return (
    <div className="hx-cn" ref={root} data-service={item !== null || undefined}>
      {syncLine}
      <AccountScreen
        accounts={accounts}
        pending={[state, mcp.state, connectors.state, cli.state].some((load) => load.k === 'loading')}
        problems={problems}
        hasStart={start !== undefined}
        serviceOpen={item !== null}
        onConnect={() => {
          const text = t('next.connections.accounts.draft');
          const current = draftText(NEW_CHAT);
          if (!current.includes(text)) setDraftText(NEW_CHAT, [current, text].filter(Boolean).join('\n\n'));
          goTo({ kind: ROUTE.home });
        }}
        catalog={
          item !== null ? (
            mcp.render(true)
          ) : (
            <UnifiedCatalog
              nativeConns={state.k === 'ready' ? state.conns : []}
              mcpServers={mcp.state.k === 'ready' ? mcp.state.mcp.servers : []}
              mcpCatalog={mcp.state.k === 'ready' ? mcp.state.mcp.catalog : []}
              connectorSpecs={connectors.state.k === 'ready' ? connectors.state.list.catalog : []}
              connectorConns={connectors.state.k === 'ready' ? connectors.state.list.connections : []}
              initialUrl={start}
              onOpenMcp={(id) => goTo({ kind: ROUTE.settings, section: 'connections', item: id })}
              renderNativeConnect={(url) => native(false, undefined, url)}
              renderConnectorCatalog={(id) => connectors.render('catalog', undefined, id)}
              renderMcpCustom={() => mcp.render(true)}
            />
          )
        }
        waiting={connectors.render('waiting')}
        manage={(account) => {
          if (account.source === 'native') return native(true, account.id);
          if (account.source === 'connector') return connectors.render('account', account.id);
          if (account.source === 'cli') {
            const found = cliAccounts.find((c) => c.id === account.id);
            return found ? <CliManage account={found} onCheck={cli.check} onLogin={cli.login} /> : null;
          }
          return (
            <SetButton
              tone="ghost"
              onClick={() => goTo({ kind: ROUTE.settings, section: 'connections', item: account.id })}
            >
              {t('next.connections.accounts.manage')}
            </SetButton>
          );
        }}
      />
    </div>
  );
};
