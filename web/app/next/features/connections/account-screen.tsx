// Redesigned «Подключения» screen 1-to-1 with Sinopia board #139 (lk / cp):
// Segmented switch «Мои (N) | Каталог» + «Подключить в чате», clean search input,
// compact 3-column grouped tiles with status dots (no bloated red pills), and a dedicated
// detail page when a connection tile is clicked.
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  accountKey,
  accountMatches,
  type AccountGrants,
  type AccountSource,
  type ConnectionAccount,
} from '@/next/features/connections/account-inventory';
import ProductGlyph, { McpGlyph } from '@/next/features/connections/glyphs';
import { kindName } from '@/next/features/connections/model';
import { SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import LoadFailed from '@/next/ui/load-failed';
import { Delayed, Skeleton } from '@/next/ui/skeleton';

export interface AccountLoadProblem {
  source: AccountSource;
  reason: string;
  retry: () => void;
}

interface IAccountScreenProps {
  accounts: readonly ConnectionAccount[];
  pending: boolean;
  problems: readonly AccountLoadProblem[];
  hasStart: boolean;
  serviceOpen: boolean;
  onConnect: () => void;
  catalog: ReactNode;
  waiting: ReactNode;
  manage: (account: ConnectionAccount) => ReactNode;
}

const label = (key: string) => t(`next.connections.accounts.${key}`);

const AccountGlyph = ({ account, size = 'sm' }: { account: ConnectionAccount; size?: 'sm' | 'md' }) => {
  if (account.source === 'native') return <ProductGlyph kind={account.provider} size={size} />;
  if (account.source === 'cli') {
    return (
      <span className="hx-conn-glyph hx-ca-cli-glyph" data-size={size} aria-hidden="true">
        <Icon name="terminal" size="sm" />
      </span>
    );
  }
  return <McpGlyph id={account.provider} name={account.name} size={size} />;
};

const statusToneOf = (account: ConnectionAccount): 'ok' | 'warn' | 'err' | 'off' => {
  const blocked =
    account.route === 'hub-pending' ||
    account.route === 'no-path' ||
    account.route === 'waiting' ||
    account.route === 'offline';
  if (account.state === 'disabled') return 'off';
  if (account.state === 'denied' || account.state === 'unreachable' || account.state === 'error')
    return 'err';
  if (account.state === 'signin' || blocked) return 'warn';
  if (account.state === 'ready') return 'ok';
  return 'off';
};

const statusTextOf = (account: ConnectionAccount): string => {
  const blocked =
    account.route === 'hub-pending' ||
    account.route === 'no-path' ||
    account.route === 'waiting' ||
    account.route === 'offline';
  const showRoute = blocked && (account.state === 'ready' || account.state === 'unknown');
  return label(showRoute ? `route.${account.route}` : `state.${account.state}`);
};

const capabilityLabel = (capability: string): string => {
  const key = `capability.${capability}`;
  const text = label(key);
  return text === `next.connections.accounts.${key}` ? capability : text;
};

const providerOf = (account: ConnectionAccount) => {
  if (account.source === 'native') return kindName(account.provider);
  if (account.providerLabel) return account.providerLabel;
  return label(`source.${account.source}`);
};

const groupOf = (account: ConnectionAccount): string => {
  const raw = `${account.provider} ${account.name} ${account.host}`.toLowerCase();
  if (
    account.source === 'native' ||
    /youtrack|gitlab|github|jira|linear|bitbucket|sentry|docs|confluence|notion/.test(raw)
  ) {
    return 'Задачи и код';
  }
  if (/telegram|slack|mail|gmail|cal|crm|twenty|hubspot|discord|whatsapp|wallet/.test(raw)) {
    return 'Общение и сервисы';
  }
  if (/posthog|grafana|lake|trino|logs|elastic|postgres|clickhouse|metabase|analytics/.test(raw)) {
    return 'Данные и аналитика';
  }
  if (/radar|k8s|kube|docker|cloud|vercel|ssh|server/.test(raw)) {
    return 'Инфраструктура';
  }
  if (account.source === 'cli') return 'CLI на машине';
  return 'MCP и API';
};

const GROUP_ORDER = [
  'Задачи и код',
  'Общение и сервисы',
  'Данные и аналитика',
  'Инфраструктура',
  'MCP и API',
  'CLI на машине',
] as const;

const Grants = ({ grants }: { grants: AccountGrants }) => {
  if (grants.kind === 'scopes') {
    return (
      <span className="hx-ca-scopes">
        {grants.scopes.map((scope) => (
          <code key={scope} className="hx-ca-scope">
            {scope}
          </code>
        ))}
      </span>
    );
  }
  if (grants.kind === 'read-write') return <>{label('grantsReadWrite')}</>;
  if (grants.kind === 'confirm') return <>{label('grantsConfirm')}</>;
  if (grants.kind === 'env-readonly') return <>{label('grantsEnvReadOnly')}</>;
  if (grants.kind === 'public') return <>{label('grantsPublic')}</>;
  if (grants.kind === 'cli-session') return <>{label('grantsCli')}</>;
  return <>{label('grantsNote')}</>;
};

const AccountDetailView = ({
  account,
  onBack,
  manage,
}: {
  account: ConnectionAccount;
  onBack: () => void;
  manage: (account: ConnectionAccount) => ReactNode;
}) => {
  const tone = statusToneOf(account);
  const sub = [providerOf(account), account.identity, account.host].filter(Boolean).join(' · ');
  return (
    <article className="hx-lk__cp" data-tone={tone}>
      <button type="button" className="hx-set__subback" onClick={onBack}>
        <Icon name="chevron-left" size="sm" />
        <span>{label('mine')}</span>
      </button>
      <header className="hx-lk__cp-head">
        <span className="hx-lk__cp-lg">
          <AccountGlyph account={account} size="md" />
        </span>
        <div className="hx-lk__cp-titles">
          <h2 className="hx-lk__cp-name">
            {account.name}
            {account.primary && <span className="hx-ca-badge">{t('next.connections.primary')}</span>}
          </h2>
          {sub && <p className="hx-lk__cp-sub">{sub}</p>}
        </div>
        <span className="hx-set__st" data-tone={tone}>
          <i />
          {statusTextOf(account)}
        </span>
      </header>
      <div className="hx-set__card hx-lk__cp-card">
        <dl className="hx-ca-facts">
          <div>
            <dt>{label('identity')}</dt>
            <dd>{account.identity || label('notReported')}</dd>
          </div>
          <div>
            <dt>{label('route')}</dt>
            <dd>{[label(`route.${account.route}`), account.holder].filter(Boolean).join(' · ')}</dd>
          </div>
          <div>
            <dt>{label('capabilities')}</dt>
            <dd>
              {account.capabilities.length > 0
                ? account.capabilities.map(capabilityLabel).join(', ')
                : account.toolCount
                  ? t('next.connections.accounts.tools', { count: account.toolCount })
                  : !account.actions?.length && label('notReported')}
              {!!account.actions?.length && (
                <ul className="hx-ca-actions">
                  {account.actions.map((action, index) => (
                    <li key={`${index}:${action}`}>{action}</li>
                  ))}
                </ul>
              )}
            </dd>
          </div>
          <div>
            <dt>{label('grants')}</dt>
            <dd>
              <Grants grants={account.grants} />
            </dd>
          </div>
        </dl>
        <div className="hx-ca-manage">{manage(account)}</div>
      </div>
    </article>
  );
};

const AccountScreen = ({
  accounts,
  pending,
  problems,
  hasStart,
  serviceOpen,
  onConnect,
  catalog,
  waiting,
  manage,
}: IAccountScreenProps) => {
  const [catalogOpen, setCatalogOpen] = useState(hasStart);
  const [query, setQuery] = useState('');
  const [picked, setPicked] = useState<string | null>(null);
  const [lastPicked, setLastPicked] = useState<string | null>(null);
  const wasServiceOpen = useRef(serviceOpen);

  useEffect(() => {
    if (wasServiceOpen.current && !serviceOpen) {
      setPicked(null);
    }
    wasServiceOpen.current = serviceOpen;
  }, [serviceOpen]);

  const openAccount = (key: string) => {
    setPicked(key);
    setLastPicked(key);
  };

  const visible = useMemo(
    () => accounts.filter((account) => accountMatches(account, query)),
    [accounts, query],
  );

  const groups = useMemo(() => {
    const byName = new Map<string, ConnectionAccount[]>();
    for (const acc of visible) {
      const g = groupOf(acc);
      const list = byName.get(g) ?? [];
      list.push(acc);
      byName.set(g, list);
    }
    const ordered: { title: string; items: ConnectionAccount[] }[] = [];
    for (const title of GROUP_ORDER) {
      const items = byName.get(title);
      if (items && items.length > 0) ordered.push({ title, items });
    }
    for (const [title, items] of byName) {
      if (!GROUP_ORDER.includes(title as (typeof GROUP_ORDER)[number]) && items.length > 0) {
        ordered.push({ title, items });
      }
    }
    return ordered;
  }, [visible]);

  const pickedAccount = picked ? (accounts.find((a) => accountKey(a) === picked) ?? null) : null;

  if (!catalogOpen && !serviceOpen && pickedAccount) {
    return (
      <section className="hx-lk" aria-label={label('title')}>
        {problems.map(({ source, reason, retry }) => (
          <LoadFailed
            key={source}
            title={t('next.connections.accounts.failed', { source: label(`source.${source}`) })}
            reason={reason}
            onRetry={retry}
          />
        ))}
        <AccountDetailView account={pickedAccount} onBack={() => setPicked(null)} manage={manage} />
      </section>
    );
  }

  return (
    <section className="hx-lk" aria-label={label('title')}>
      {!serviceOpen && (
        <header className="hx-lk__top">
          <nav className="hx-lk__tabs" aria-label={label('title')}>
            <button
              type="button"
              data-on={!catalogOpen || undefined}
              aria-pressed={!catalogOpen}
              onClick={() => setCatalogOpen(false)}
            >
              {label('mine')}
              {accounts.length > 0 && <em className="hx-lk__n">{accounts.length}</em>}
            </button>
            <button
              type="button"
              data-on={catalogOpen || undefined}
              aria-pressed={catalogOpen}
              onClick={() => setCatalogOpen(true)}
            >
              {label('catalog')}
            </button>
          </nav>
          <SetButton tone="primary" icon="sparkles" onClick={onConnect}>
            {label('connect')}
          </SetButton>
        </header>
      )}

      <div hidden={!catalogOpen && !serviceOpen}>{catalog}</div>

      <div className="hx-lk__mine" hidden={catalogOpen || serviceOpen}>
        {problems.map(({ source, reason, retry }) => (
          <LoadFailed
            key={source}
            title={t('next.connections.accounts.failed', { source: label(`source.${source}`) })}
            reason={reason}
            onRetry={retry}
          />
        ))}

        {(accounts.length > 0 || query !== '') && (
          <label className="hx-lk__srch">
            <Icon name="search" size="sm" />
            <input
              type="search"
              aria-label={label('search')}
              placeholder={label('search')}
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setPicked(null);
              }}
            />
            {query && (
              <button
                type="button"
                className="hx-lk__srch-x"
                aria-label="Очистить"
                onClick={() => setQuery('')}
              >
                <Icon name="x" size="sm" />
              </button>
            )}
          </label>
        )}

        {groups.map((g) => (
          <div key={g.title} className="hx-lk__cat">
            <div className="hx-set__cat-t">{g.title}</div>
            <div className="hx-lk__grid">
              {g.items.map((account) => {
                const key = accountKey(account);
                const tone = statusToneOf(account);
                const sub = account.host || account.identity || providerOf(account);
                return (
                  <button
                    key={key}
                    type="button"
                    className="hx-lk__tile"
                    aria-current={lastPicked === key ? 'true' : undefined}
                    title={`${account.name} · ${statusTextOf(account)}`}
                    onClick={() => openAccount(key)}
                  >
                    <span className="hx-lk__lg">
                      <AccountGlyph account={account} size="sm" />
                    </span>
                    <span className="hx-lk__t">
                      <span className="hx-lk__l1">
                        <span className="hx-lk__nm">{account.name}</span>
                        <i className="hx-lk__dot" data-tone={tone} aria-hidden="true" />
                        <span className="hx-lk__sr">{statusTextOf(account)}</span>
                      </span>
                      <span className="hx-lk__sub">{sub}</span>
                    </span>
                    <Icon name="arrow-right" size="sm" className="hx-lk__go" />
                  </button>
                );
              })}
            </div>
          </div>
        ))}

        {pending && accounts.length === 0 && (
          <Delayed>
            <Skeleton className="hx-conn-sk__row" />
          </Delayed>
        )}

        {!pending && visible.length === 0 && (accounts.length > 0 || problems.length === 0) && (
          <div className="hx-lk__empty">
            <span>{label(accounts.length > 0 ? 'noMatches' : 'empty')}</span>
            <button type="button" className="hx-set__rs-reset" onClick={() => setCatalogOpen(true)}>
              {label('catalog')}
            </button>
          </div>
        )}

        {waiting}
      </div>
    </section>
  );
};

export default AccountScreen;
