// «MCP servers» (Settings → Connections, under trackers and wikis): the person's remote MCP servers, whose tools agents
// in new chats get. The list: what is connected, one row each with how it stands; the catalog of known services under
// a search, in groups; one compact form for the address of a server of one's own. A press on a service opens its own
// page (service-page.tsx, the address /settings/connections/<id>) where it is explained, connected and managed: the
// list stays as it was behind it, so «back» finds the same place.
import { useCallback, useState } from 'react';
import {
  MCP_AUTH,
  type IMcpAddInput,
  type IMcpAdded,
  type IMcpAuthStart,
  type IMcpList,
  type IMcpServer,
  type IMcpSignInOptions,
  type IOwnServiceInput,
} from '@/next/features/connections/mcp-api';
import { ConnectForm, type TConnectMcp, type TProbeResult } from '@/next/features/connections/mcp-catalog';
import {
  isKeyed,
  mcpReasonText,
  needsPerson,
  openCatalog,
  takesToken,
} from '@/next/features/connections/mcp-model';
import type { ITriggerApi } from '@/next/features/connections/triggers-api';
import OwnServiceBlock from '@/next/features/connections/own-service';
import { useMcpSignIn } from '@/next/features/connections/mcp-signin';
import type { IMcpActions, ITokenAsk } from '@/next/features/connections/service-manage';
import { CatalogGroups, CatalogSearch, ServerRow } from '@/next/features/connections/service-list';
import { findService } from '@/next/features/connections/service-model';
import ServicePage from '@/next/features/connections/service-page';
import { Group } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import LoadFailed from '@/next/ui/load-failed';
import { Delayed, Skeleton } from '@/next/ui/skeleton';
import '@/next/styles/providers.css';
import '@/next/styles/connections.css';
import '@/next/styles/connections-page.css';

export type { IMcpActions } from '@/next/features/connections/service-manage';
export type TAddResult = IMcpAdded | { error: string };
export type TSignInStart = { authUrl: string } | { error: string };

export interface IMcpSectionProps extends IMcpActions {
  catalogOnly?: boolean;
  /** null while the list is on its way. */
  mcp: IMcpList | null;
  failed?: { reason: string; onRetry: () => void | Promise<unknown> } | null;
  /** The service whose page is open (the address's `item`), or null for the list. */
  item?: string | null;
  /** Opens the page of a service by its address; null goes back to the list. */
  onOpen?: (item: string | null) => void;
  onProbe: (url: string) => Promise<TProbeResult>;
  onAdd: (input: IMcpAddInput) => Promise<TAddResult>;
  /** Makes an API or a local server of the person's own from the form (the keys typed go to the safe). */
  onAddOwn?: (input: IOwnServiceInput, values: Readonly<Record<string, string>>) => Promise<TAddResult>;
  onSignIn: (id: string, options?: IMcpSignInOptions) => Promise<TSignInStart>;
  /** Reads the list again; its answer replaces the page's. */
  onRefresh: () => Promise<void>;
  /** The triggers of a connected server. */
  triggers?: (server: IMcpServer) => ITriggerApi;
  /** Reads the agents' own configs again; words of why it failed, or null. */
  onRescan?: () => Promise<string | null>;
}

/** After POST /mcp: the popup's sign-in, the token form, or nothing when the server connected at once. */
const NEXT = { signIn: 'signIn', token: 'token', none: 'none' } as const;
type TNext = (typeof NEXT)[keyof typeof NEXT];

const nextStep = (added: IMcpAdded): TNext => {
  if (added.server.auth === MCP_AUTH.oauth) {
    if (added.authStart !== null && added.authStart.oauthUnavailable) return NEXT.token;
    return needsPerson(added.server) ? NEXT.signIn : NEXT.none;
  }
  // A local server or an API has no sign-in: its keys went with the request.
  if (isKeyed(added.server)) return NEXT.none;
  const start: IMcpAuthStart | null = added.authStart;
  if (start === null) {
    // A runtime that does not say: the server's own state decides.
    if (!needsPerson(added.server)) return NEXT.none;
    return takesToken(added.server) ? NEXT.token : NEXT.signIn;
  }
  if (start.auth === MCP_AUTH.header || start.oauthUnavailable) return NEXT.token;
  if (start.auth === MCP_AUTH.oauth) return NEXT.signIn;
  return NEXT.none;
};

/** «Rescan»: the servers of Claude Code, its plugins and projects, and Codex are taken again now. */
const Rescan = ({ onRescan }: { onRescan: () => Promise<string | null> }) => {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  return (
    <div className="hx-mcp-rescan">
      <span className="hx-mcp-rescan__text">{error ?? t('next.connections.mcp.rescan.hint')}</span>
      <button
        type="button"
        className="hx-mcp-rescan__btn"
        disabled={busy}
        onClick={() => {
          setBusy(true);
          void onRescan().then((why) => {
            setBusy(false);
            setError(why);
          });
        }}
      >
        {busy ? t('next.connections.mcp.rescan.busy') : t('next.connections.mcp.rescan')}
      </button>
    </div>
  );
};

const RowsSkeleton = () => (
  <Delayed>
    <div className="hx-conn-sk">
      <Skeleton className="hx-conn-sk__row" />
      <Skeleton className="hx-conn-sk__row" />
    </div>
  </Delayed>
);

const Head = () => (
  <div className="hx-mcp__head">
    <div className="hx-mcp__title">{t('next.connections.mcp.title')}</div>
    <p className="hx-mcp__lead">{t('next.connections.mcp.lead')}</p>
  </div>
);

const noop = () => {};

const McpSection = ({
  catalogOnly = false,
  mcp,
  failed = null,
  item = null,
  onOpen = noop,
  onProbe,
  onAdd,
  onAddOwn,
  onSignIn,
  onRefresh,
  onRescan,
  triggers,
  ...actions
}: IMcpSectionProps) => {
  const servers = mcp === null ? null : mcp.servers;
  const signin = useMcpSignIn({ servers, onStart: onSignIn, onRefresh, reasonText: mcpReasonText });
  const { prepare, release, start } = signin;
  const [ask, setAsk] = useState<ITokenAsk | null>(null);
  const [query, setQuery] = useState('');

  /** Keeps the server, then signs in to it when it asks for that. Called in the click: the popup opens first. */
  const connect: TConnectMcp = useCallback(
    async (input, expectOAuth) => {
      const slot = expectOAuth ? prepare() : { win: null };
      const got = await onAdd(input);
      if ('error' in got) {
        release(slot);
        return got.error;
      }
      const next = nextStep(got);
      if (input.anotherAccountOf !== undefined) onOpen(got.server.id);
      if (next === NEXT.signIn) {
        const signInOpts: IMcpSignInOptions | undefined =
          input.oauthClient !== undefined
            ? { clientId: input.oauthClient.clientId, clientSecret: input.oauthClient.clientSecret }
            : undefined;
        void start(got.server.id, slot, signInOpts);
        return null;
      }
      release(slot);
      if (next === NEXT.token)
        setAsk({
          id: got.server.id,
          headerName: got.authStart === null ? '' : got.authStart.headerName,
          tokenUrl: got.authStart === null ? '' : got.authStart.tokenUrl,
        });
      return null;
    },
    [onAdd, onOpen, prepare, release, start],
  );

  if (mcp === null)
    return (
      <div className="hx-mcp">
        {item === null && <Head />}
        <Group>
          {failed === null && <RowsSkeleton />}
          {failed !== null && (
            <LoadFailed title={t('next.load.failed')} reason={failed.reason} onRetry={failed.onRetry} />
          )}
        </Group>
      </div>
    );

  const choices =
    item === null || mcp.servers.some((server) => server.id === item)
      ? []
      : mcp.servers.filter((server) => server.catalogId === item);
  const chooseAccount = choices.length > 1;
  const service = item === null || chooseAccount ? null : findService(item, mcp.servers, mcp.catalog);
  const open = openCatalog(mcp.catalog, mcp.servers);
  return (
    <div className="hx-mcp">
      {item !== null && service !== null && (
        <ServicePage
          key={item}
          service={service}
          actions={actions}
          signin={signin}
          onConnect={connect}
          ask={ask}
          onBack={() => onOpen(null)}
          allowAnotherAccount={catalogOnly}
          siblings={
            service.server !== null && service.server.catalogId !== ''
              ? mcp.servers.filter(
                  (other) => other.id !== service.server?.id && other.catalogId === service.server?.catalogId,
                )
              : []
          }
          onOpenAccount={(id) => onOpen(id)}
          triggers={triggers}
        />
      )}
      {item !== null && service === null && (
        <div className="hx-svc">
          <button type="button" className="hx-svc__back" onClick={() => onOpen(null)}>
            <Icon name="chevron-left" size="sm" />
            {t('next.connections.svc.back')}
          </button>
          {chooseAccount ? (
            <section className="hx-cn-block">
              <h3 className="hx-cn-block__title">{t('next.connections.svc.chooseAccount')}</h3>
              <div className="hx-cn-list">
                {choices.map((server) => (
                  <ServerRow key={server.id} server={server} onOpen={() => onOpen(server.id)} />
                ))}
              </div>
            </section>
          ) : (
            <p className="hx-mcp-none">{t('next.connections.svc.unknown')}</p>
          )}
        </div>
      )}
      <div className="hx-mcp__list" hidden={item !== null}>
        <Head />
        {onRescan && <Rescan onRescan={onRescan} />}
        {!catalogOnly && mcp.servers.length > 0 && (
          <section className="hx-cn-block">
            <h3 className="hx-cn-block__title">{t('next.connections.svc.connected')}</h3>
            <div className="hx-cn-list">
              {mcp.servers.map((server) => (
                <ServerRow key={server.id} server={server} onOpen={onOpen} />
              ))}
            </div>
          </section>
        )}
        <section className="hx-cn-block">
          <h3 className="hx-cn-block__title">{t('next.connections.svc.add')}</h3>
          {open.length > 0 && <CatalogSearch query={query} onQuery={setQuery} />}
          <CatalogGroups catalog={open} query={query} onOpen={onOpen} />
        </section>
        <OwnServiceBlock
          onAdd={
            onAddOwn ??
            (async () => ({ error: t('next.connections.mcp.reason.other', { code: 'unavailable' }) }))
          }
          onOpen={onOpen}
          mcpForm={<ConnectForm onProbe={onProbe} onConnect={connect} />}
        />
        <p className="hx-set__foot hx-mcp__foot">{t('next.connections.mcp.foot')}</p>
      </div>
    </div>
  );
};

export default McpSection;
