// The page of one service (Settings → Connections → a service, /settings/connections/<id>): who it is, what an agent
// can do with it, how to connect it step by step with the fields right there, links worth keeping, and for a connected
// server its state with the buttons to manage it and its tools. Nothing is kept until the person presses the button of
// the step; connecting is the same call the catalog's form always made.
import { useMemo, useRef, useState, type ReactNode } from 'react';
import { McpGlyph } from '@/next/features/connections/glyphs';
import {
  DEFAULT_HEADER,
  MCP_AUTH,
  MCP_TRANSPORT,
  type IMcpCatalogEntry,
  type IMcpServer,
} from '@/next/features/connections/mcp-api';
import {
  EnvFields,
  headerOf,
  StartingHint,
  useEnvValues,
  type TConnectMcp,
} from '@/next/features/connections/mcp-catalog';
import { envPayload, envReady, isKeyed, toolsText } from '@/next/features/connections/mcp-model';
import type { ISignIn } from '@/next/features/connections/mcp-signin';
import ServerManage, { type IMcpActions, type ITokenAsk } from '@/next/features/connections/service-manage';
import { ServerRow } from '@/next/features/connections/service-list';
import {
  aboutParts,
  canFromTools,
  canOf,
  linkHost,
  linkName,
  linksOf,
  stepsOf,
  statusOf,
  type IService,
} from '@/next/features/connections/service-model';
import { hostOf } from '@/next/features/connections/model';
import OwnDescribe from '@/next/features/connections/own-describe';
import { FormError, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import TriggerPanel from '@/next/features/connections/trigger-panel';
import type { ITriggerApi } from '@/next/features/connections/triggers-api';
import Icon from '@/next/ui/icon';
import SecretField from '@/next/ui/secret-field';
import '@/next/styles/connections-page.css';

const Section = ({ title, children, id }: { title: string; children: ReactNode; id: string }) => (
  <section className="hx-svc-sec" aria-labelledby={id}>
    <h3 className="hx-svc-sec__title" id={id}>
      {title}
    </h3>
    {children}
  </section>
);

/** «Create a token» and its like: a link that looks like a button, to a page of the service. */
const OutLink = ({ href, children }: { href: string; children: ReactNode }) => (
  <a className="hx-svc-out" href={href} target="_blank" rel="noreferrer">
    {children}
    <Icon name="external-link" size="sm" />
  </a>
);

interface ISteps {
  steps: readonly string[];
  /** The step the fields belong to: they sit under the last one. */
  children: ReactNode;
}

/** Numbered steps, and under them the fields and the button that do the last of them. */
const Steps = ({ steps, children }: ISteps) => (
  <div className="hx-svc-card">
    <ol className="hx-svc-steps">
      {steps.map((step, at) => (
        <li key={step} className="hx-svc-steps__item">
          <span className="hx-svc-steps__n" aria-hidden="true">
            {at + 1}
          </span>
          <span className="hx-svc-steps__text">{step}</span>
        </li>
      ))}
    </ol>
    <div className="hx-svc-form">{children}</div>
  </div>
);

interface IConnectProps {
  entry: IMcpCatalogEntry;
  onConnect: TConnectMcp;
  anotherAccountOf?: IMcpServer;
  authMode?: 'oauth' | 'env';
  onAuthModeChange?: (mode: 'oauth' | 'env') => void;
}

/** The fields and the one button that connect a catalog service: sign in on its page, a token, keys, or nothing. */
const ConnectFields = ({
  entry,
  onConnect,
  anotherAccountOf,
  authMode: controlledAuthMode,
  onAuthModeChange,
}: IConnectProps) => {
  const keyed = isKeyed(entry);
  const oauthProvider = entry.oauth?.provider ?? '';
  const hasManagedOAuth = oauthProvider === 'google' || oauthProvider === 'yandex';
  const [localAuthMode, setLocalAuthMode] = useState<'oauth' | 'env'>(hasManagedOAuth ? 'oauth' : 'env');
  const authMode = controlledAuthMode ?? localAuthMode;
  const setAuthMode = (next: 'oauth' | 'env') => {
    setLocalAuthMode(next);
    onAuthModeChange?.(next);
  };
  const [oauthClientId, setOauthClientId] = useState('');
  const [oauthClientSecret, setOauthClientSecret] = useState('');
  const env = useEnvValues(entry.env, true);
  const [token, setToken] = useState('');
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const alive = useRef(true);
  const auth = anotherAccountOf?.auth ?? entry.auth;
  const usingManagedOAuth = hasManagedOAuth && authMode === 'oauth';
  const needsCustomOAuthClient = usingManagedOAuth && entry.oauthManaged !== true;
  const usingKeyedEnv = keyed && !usingManagedOAuth;
  const oauth = usingManagedOAuth || (!keyed && auth === MCP_AUTH.oauth);
  const takesToken = !keyed && !usingManagedOAuth && auth === MCP_AUTH.header;
  const hasManualFallback = hasManagedOAuth && (entry.env.length > 0 || entry.auth === MCP_AUTH.header);
  const ready =
    (anotherAccountOf === undefined || usingManagedOAuth || name.trim() !== '') &&
    (usingManagedOAuth
      ? !needsCustomOAuthClient || (oauthClientId.trim() !== '' && oauthClientSecret.trim() !== '')
      : usingKeyedEnv
        ? envReady(entry.env, env.values)
        : !takesToken || token.trim() !== '');

  const connect = async () => {
    if (busy) return;
    if (!ready) {
      if (needsCustomOAuthClient && (oauthClientId.trim() === '' || oauthClientSecret.trim() === '')) {
        setError(t('next.connections.svc.oauthClientRequired'));
      }
      return;
    }
    setBusy(true);
    setError(null);
    // Called in the click, before any await: the sign-in popup opens in it.
    const pending = onConnect(
      {
        url: keyed || anotherAccountOf !== undefined ? '' : entry.url,
        name: name.trim(),
        catalogId: anotherAccountOf === undefined ? entry.id : '',
        transport: keyed || anotherAccountOf !== undefined ? null : entry.transport,
        header: takesToken
          ? headerOf(
              anotherAccountOf?.headerName || entry.headerName || DEFAULT_HEADER,
              token,
              entry.tokenPrefix,
            )
          : null,
        ...(anotherAccountOf === undefined ? {} : { anotherAccountOf: anotherAccountOf.id }),
        ...(usingKeyedEnv ? { env: envPayload(entry.env, env.values) } : {}),
        ...(hasManagedOAuth ? { authMode } : {}),
        ...(usingManagedOAuth && oauthClientId.trim() !== '' && oauthClientSecret.trim() !== ''
          ? { oauthClient: { clientId: oauthClientId.trim(), clientSecret: oauthClientSecret.trim() } }
          : {}),
      },
      oauth,
    );
    setToken('');
    const refused = await pending;
    if (!alive.current) return;
    setBusy(false);
    setError(refused);
  };

  const local = entry.transport === MCP_TRANSPORT.stdio;
  const signInLabel =
    oauthProvider === 'yandex'
      ? t('next.connections.svc.signInYandex')
      : t('next.connections.svc.signInGoogle');
  const backToOAuthLabel =
    oauthProvider === 'yandex'
      ? t('next.connections.svc.useYandexOAuth')
      : t('next.connections.svc.useGoogleOAuth');
  const customOAuthHint =
    oauthProvider === 'yandex'
      ? t('next.connections.svc.customOAuthHintYandex')
      : t('next.connections.svc.customOAuthHint');
  return (
    <>
      {anotherAccountOf !== undefined && (
        <label className="hx-conn-form__field">
          <span className="hx-conn-form__label">{t('next.connections.svc.accountName')}</span>
          <input
            className="hx-set__input"
            value={name}
            maxLength={80}
            onChange={(event) => setName(event.currentTarget.value)}
            disabled={busy}
          />
        </label>
      )}
      {needsCustomOAuthClient && (
        <div className="hx-svc-token">
          <p className="hx-svc-note">{customOAuthHint}</p>
          <p className="hx-svc-note">{t('next.connections.svc.oauthClientReuseNote')}</p>
          <label className="hx-conn-form__field">
            <span className="hx-conn-form__label">{t('next.connections.svc.oauthClientId')}</span>
            <input
              className="hx-set__input"
              value={oauthClientId}
              onChange={(event) => {
                setOauthClientId(event.currentTarget.value);
                setError(null);
              }}
              disabled={busy}
            />
          </label>
          <div className="hx-conn-form__field">
            <span className="hx-conn-form__label">{t('next.connections.svc.oauthClientSecret')}</span>
            <SecretField
              value={oauthClientSecret}
              onChange={(next) => {
                setOauthClientSecret(next);
                setError(null);
              }}
              label={t('next.connections.svc.oauthClientSecret')}
              disabled={busy}
              invalid={error !== null}
              onSubmit={() => void connect()}
            />
          </div>
        </div>
      )}
      {usingKeyedEnv && entry.env.length > 0 && (
        <>
          {entry.tokenUrl !== '' && (
            <OutLink href={entry.tokenUrl}>{t('next.connections.createToken')}</OutLink>
          )}
          <EnvFields
            fields={entry.env}
            values={env.values}
            keep={false}
            disabled={busy}
            invalid={error !== null}
            onChange={(name, value) => {
              env.set(name, value);
              setError(null);
            }}
            onSubmit={() => void connect()}
          />
        </>
      )}
      {takesToken && (
        <div className="hx-svc-token">
          {entry.tokenUrl !== '' && (
            <OutLink href={entry.tokenUrl}>{t('next.connections.createToken')}</OutLink>
          )}
          <div className="hx-conn-form__field">
            <span className="hx-conn-form__label">{t('next.connections.mcp.header.value')}</span>
            <SecretField
              value={token}
              onChange={(next) => {
                setToken(next);
                setError(null);
              }}
              label={t('next.connections.mcp.header.value')}
              placeholder={t('next.connections.svc.tokenPlaceholder')}
              disabled={busy}
              invalid={error !== null}
              onSubmit={() => void connect()}
            />
          </div>
        </div>
      )}
      {usingKeyedEnv && !local && <p className="hx-svc-note">{t('next.connections.mcp.apiNote')}</p>}
      {usingKeyedEnv && local && <p className="hx-svc-note">{t('next.connections.mcp.localNote')}</p>}
      {busy && usingKeyedEnv && <StartingHint />}
      <div className="hx-svc-form__go">
        <SetButton
          tone="primary"
          icon={oauth ? 'log-in' : undefined}
          busy={busy}
          disabled={!ready && !needsCustomOAuthClient}
          onClick={() => void connect()}
        >
          {usingManagedOAuth
            ? signInLabel
            : oauth
              ? t('next.connections.mcp.signInWith', { name: entry.name })
              : t('next.connections.connect')}
        </SetButton>
        {hasManualFallback && (
          <SetButton
            tone="ghost"
            disabled={busy}
            onClick={() => {
              setAuthMode(authMode === 'oauth' ? 'env' : 'oauth');
              setError(null);
            }}
          >
            {usingManagedOAuth ? t('next.connections.svc.useManualKeys') : backToOAuthLabel}
          </SetButton>
        )}
      </div>
      {error !== null && <FormError>{error}</FormError>}
    </>
  );
};

/** The bullets of what an agent can do. */
const CanList = ({ lines }: { lines: readonly string[] }) => (
  <ul className="hx-svc-can">
    {lines.map((line) => (
      <li key={line} className="hx-svc-can__item">
        <Icon name="check" size="sm" className="hx-svc-can__tick" />
        <span>{line}</span>
      </li>
    ))}
  </ul>
);

/** The server's tools, folded: a name and what each does. */
const ToolsFold = ({ server }: { server: IMcpServer }) => (
  <details className="hx-svc-tools">
    <summary className="hx-svc-tools__sum">
      <span>{toolsText(server.tools.length)}</span>
      <Icon name="chevron-down" size="sm" className="hx-svc-tools__chev" />
    </summary>
    <ul className="hx-mcp-tools__list" aria-label={t('next.connections.mcp.toolsOf', { name: server.name })}>
      {server.tools.map((tool) => (
        <li key={tool.name} className="hx-mcp-tools__item">
          <span className="hx-mcp-tools__name">{tool.name}</span>
          {tool.description !== '' && <span className="hx-mcp-tools__desc">{tool.description}</span>}
        </li>
      ))}
    </ul>
  </details>
);

const Links = ({ entry }: { entry: IMcpCatalogEntry }) => {
  const links = linksOf(entry);
  if (links.length === 0) return null;
  const docsCount = links.filter((link) => link.kind === 'docs').length;
  return (
    <ul className="hx-svc-links">
      {links.map((link) => (
        <li key={link.url}>
          <a className="hx-svc-link" href={link.url} target="_blank" rel="noreferrer">
            <span className="hx-svc-link__text">
              <span className="hx-svc-link__name">{linkName(link.kind, link.url, docsCount > 1)}</span>
              <span className="hx-svc-link__host">{linkHost(link.url)}</span>
            </span>
            <Icon name="external-link" size="sm" className="hx-svc-link__go" />
          </a>
        </li>
      ))}
    </ul>
  );
};

export interface IServicePageProps {
  service: IService;
  actions: IMcpActions;
  signin: ISignIn;
  onConnect: TConnectMcp;
  /** The token the server asked for when it was kept, when it did. */
  ask: ITokenAsk | null;
  onBack: () => void;
  allowAnotherAccount?: boolean;
  /** Other accounts linked to the same connector, if any. */
  siblings?: readonly IMcpServer[];
  /** Open one of the sibling accounts by its id. */
  onOpenAccount?: (id: string) => void;
  /** The triggers of a connected server: its calls bound to the machine; none — no trigger part. */
  triggers?: (server: IMcpServer) => ITriggerApi;
}

/** The trigger part of a connected server, its calls made once per server. */
const ServerTriggers = ({
  server,
  triggers,
}: {
  server: IMcpServer;
  triggers: (server: IMcpServer) => ITriggerApi;
}) => {
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the calls follow the server's id, not every list refresh
  const api = useMemo(() => triggers(server), [server.id]);
  return <TriggerPanel api={api} name={server.name} />;
};

const ServicePage = ({
  service,
  actions,
  signin,
  onConnect,
  ask,
  onBack,
  allowAnotherAccount = false,
  siblings = [],
  onOpenAccount,
  triggers,
}: IServicePageProps) => {
  const { entry, server } = service;
  const [adding, setAdding] = useState(false);
  const hasManagedOAuth = entry?.oauth?.provider === 'google' || entry?.oauth?.provider === 'yandex';
  const [authMode, setAuthMode] = useState<'oauth' | 'env'>(hasManagedOAuth ? 'oauth' : 'env');
  const canAddAccount =
    allowAnotherAccount &&
    server !== null &&
    server.enabled &&
    entry !== null &&
    // The machine adds an account of a person's own service only at an address: a local program or an API of their own
    // is made with its keys, one service each.
    (isKeyed(server)
      ? server.custom === null
      : server.auth === MCP_AUTH.header || server.auth === MCP_AUTH.oauth);
  const name = server === null ? (entry?.name ?? '') : server.name;
  const catalogId = entry === null ? '' : entry.id;
  const { line, rest: longAbout } = entry === null ? { line: '', rest: '' } : aboutParts(entry);
  const real = server !== null && server.tools.length > 0 ? canFromTools(server.tools) : [];
  const can = real.length >= 3 ? real : entry === null ? [] : canOf(entry);
  const tone = server === null ? undefined : statusOf(server).tone;
  const where = server === null ? (entry?.url ?? '') : server.url;

  return (
    <article className="hx-svc" data-state={tone}>
      <button type="button" className="hx-svc__back" onClick={onBack}>
        <Icon name="chevron-left" size="sm" />
        {t('next.connections.svc.back')}
      </button>
      <header className="hx-svc__head">
        <McpGlyph id={catalogId} name={name} letter={server?.custom?.letter ?? ''} size="lg" />
        <div className="hx-svc__titles">
          <h2 className="hx-svc__name">{name}</h2>
          {line !== '' && <p className="hx-svc__line">{line}</p>}
          {where !== '' && !where.includes('{') && server === null && (
            <p className="hx-svc__host">{hostOf(where)}</p>
          )}
        </div>
      </header>
      {longAbout !== '' && <p className="hx-svc__about">{longAbout}</p>}

      {server !== null && (
        <ServerManage
          key={server.id}
          server={server}
          oauthProvider={entry?.oauth ?? null}
          tokenUrl={entry === null ? '' : entry.tokenUrl}
          tokenPrefix={entry === null ? '' : entry.tokenPrefix}
          ask={ask !== null && ask.id === server.id ? ask : null}
          actions={actions}
          signin={signin}
          onGone={onBack}
        />
      )}

      {siblings.length > 0 && onOpenAccount !== undefined && (
        <Section id="hx-svc-siblings" title={t('next.connections.svc.otherAccounts')}>
          <div className="hx-cn-list">
            {siblings.map((other) => (
              <ServerRow key={other.id} server={other} onOpen={() => onOpenAccount(other.id)} />
            ))}
          </div>
        </Section>
      )}

      {canAddAccount && (
        <section className="hx-svc-sec">
          <SetButton tone="ghost" onClick={() => setAdding((open) => !open)}>
            {t(adding ? 'next.connections.cancel' : 'next.connections.svc.addAccount')}
          </SetButton>
          {adding && (
            <div className="hx-svc-form">
              <ConnectFields entry={entry} onConnect={onConnect} anotherAccountOf={server} />
            </div>
          )}
        </section>
      )}

      {server !== null && triggers !== undefined && server.state === 'ok' && (
        <ServerTriggers server={server} triggers={triggers} />
      )}

      {server !== null && server.custom !== null && actions.onDescribe !== undefined && (
        <OwnDescribe key={`${server.id}-${server.name}`} server={server} onSave={actions.onDescribe} />
      )}

      {can.length > 0 && (
        <Section id="hx-svc-can" title={t('next.connections.svc.can')}>
          <CanList lines={can} />
          {real.length >= 3 && server !== null && (
            <p className="hx-svc-note">{t('next.connections.svc.canReal', { n: server.tools.length })}</p>
          )}
        </Section>
      )}

      {server === null && entry !== null && (
        <Section id="hx-svc-how" title={t('next.connections.svc.how')}>
          <Steps steps={stepsOf(entry, { authMode })}>
            <ConnectFields
              entry={entry}
              onConnect={onConnect}
              authMode={authMode}
              onAuthModeChange={setAuthMode}
            />
          </Steps>
        </Section>
      )}

      {server !== null && server.tools.length > 0 && <ToolsFold server={server} />}

      {entry !== null && linksOf(entry).length > 0 && (
        <Section id="hx-svc-links" title={t('next.connections.svc.links')}>
          <Links entry={entry} />
        </Section>
      )}
    </article>
  );
};

export default ServicePage;
