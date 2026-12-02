import { useState, type ReactNode } from 'react';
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

const SOURCES: readonly AccountSource[] = ['native', 'connector', 'mcp', 'cli'];

const AccountGlyph = ({ account }: { account: ConnectionAccount }) => {
  if (account.source === 'native') return <ProductGlyph kind={account.provider} size="md" />;
  if (account.source === 'cli') {
    return (
      <span className="hx-conn-glyph hx-ca-cli-glyph" data-size="md" aria-hidden="true">
        <Icon name="terminal" size="sm" />
      </span>
    );
  }
  return <McpGlyph id={account.provider} name={account.name} size="md" />;
};

const Status = ({ account }: { account: ConnectionAccount }) => {
  const blocked = account.route === 'no-path' || account.route === 'waiting' || account.route === 'offline';
  const showRoute = blocked && (account.state === 'ready' || account.state === 'unknown');
  const tone = showRoute ? 'blocked' : account.state;
  return (
    <span className="hx-ca-status" data-state={tone}>
      <span className="hx-ca-status__dot" aria-hidden="true" />
      {label(showRoute ? `route.${account.route}` : `state.${account.state}`)}
    </span>
  );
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
  if (grants.kind === 'confirm') return <>{label('grantsConfirm')}</>;
  if (grants.kind === 'env-readonly') return <>{label('grantsEnvReadOnly')}</>;
  if (grants.kind === 'public') return <>{label('grantsPublic')}</>;
  if (grants.kind === 'cli-session') return <>{label('grantsCli')}</>;
  return <>{label('grantsNote')}</>;
};

const AccountRow = ({
  account,
  open,
  onToggle,
  manage,
}: {
  account: ConnectionAccount;
  open: boolean;
  onToggle: () => void;
  manage: (account: ConnectionAccount) => ReactNode;
}) => {
  const sub = [providerOf(account), account.identity, account.host].filter(Boolean).join(' · ');
  return (
    <div className="hx-ca-item" data-open={open || undefined}>
      <button
        type="button"
        className="hx-ca-row"
        aria-expanded={open}
        aria-current={open || undefined}
        onClick={onToggle}
      >
        <AccountGlyph account={account} />
        <span className="hx-ca-row__text">
          <span className="hx-ca-row__title">
            <strong>{account.name}</strong>
            {account.primary && <span className="hx-ca-badge">{t('next.connections.primary')}</span>}
          </span>
          {sub && <small title={sub}>{sub}</small>}
        </span>
        <span className="hx-ca-row__meta">
          <Status account={account} />
          <Icon name="chevron-down" size="sm" className="hx-ca-row__chev" />
        </span>
      </button>
      <div className="hx-ca-body">
        <div className="hx-ca-body__in" inert={!open || undefined}>
          {open && (
            <div className="hx-ca-detail">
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
          )}
        </div>
      </div>
    </div>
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
  const [sourceFilter, setSourceFilter] = useState<AccountSource | 'all'>('all');
  const [picked, setPicked] = useState<string | null>(null);

  const presentSources = SOURCES.filter((src) => accounts.some((a) => a.source === src));
  const activeFilter =
    sourceFilter !== 'all' && !presentSources.includes(sourceFilter) ? 'all' : sourceFilter;
  const visible = accounts.filter(
    (account) =>
      (activeFilter === 'all' || account.source === activeFilter) && accountMatches(account, query),
  );

  return (
    <section className="hx-ca" aria-label={label('title')}>
      {!serviceOpen && (
        <header className="hx-ca-head">
          <nav className="hx-ca-switch" aria-label={label('title')}>
            <button type="button" aria-pressed={!catalogOpen} onClick={() => setCatalogOpen(false)}>
              {label('mine')}
              {accounts.length > 0 && <span className="hx-ca-count">{accounts.length}</span>}
            </button>
            <button type="button" aria-pressed={catalogOpen} onClick={() => setCatalogOpen(true)}>
              {label('catalog')}
            </button>
          </nav>
          <SetButton tone="primary" icon="sparkles" onClick={onConnect}>
            {label('connect')}
          </SetButton>
        </header>
      )}
      <div hidden={!catalogOpen && !serviceOpen}>{catalog}</div>
      <div className="hx-ca-mine" hidden={catalogOpen || serviceOpen}>
        {problems.map(({ source, reason, retry }) => (
          <LoadFailed
            key={source}
            title={t('next.connections.accounts.failed', { source: label(`source.${source}`) })}
            reason={reason}
            onRetry={retry}
          />
        ))}
        {(accounts.length > 0 || query !== '') && (
          <div className="hx-ca-toolbar">
            <label className="hx-ca-search">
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
            </label>
            {presentSources.length > 1 && (
              <div className="hx-ca-filters" role="group" aria-label={label('title')}>
                <button
                  type="button"
                  className="hx-ca-chip"
                  aria-pressed={activeFilter === 'all'}
                  onClick={() => setSourceFilter('all')}
                >
                  {label('filterAll')}
                </button>
                {presentSources.map((src) => (
                  <button
                    key={src}
                    type="button"
                    className="hx-ca-chip"
                    aria-pressed={activeFilter === src}
                    onClick={() => setSourceFilter(src)}
                  >
                    {label(`source.${src}`)}
                  </button>
                ))}
              </div>
            )}
          </div>
        )}
        <div className="hx-ca-card">
          {visible.map((account) => {
            const key = accountKey(account);
            const open = picked === key;
            return (
              <AccountRow
                key={key}
                account={account}
                open={open}
                onToggle={() => setPicked(open ? null : key)}
                manage={manage}
              />
            );
          })}
          {pending && (
            <Delayed>
              <Skeleton className="hx-conn-sk__row" />
            </Delayed>
          )}
          {!pending && visible.length === 0 && (accounts.length > 0 || problems.length === 0) && (
            <div className="hx-ca-empty">
              <p>{label(accounts.length > 0 ? 'noMatches' : 'empty')}</p>
              {accounts.length === 0 && (
                <SetButton tone="ghost" onClick={() => setCatalogOpen(true)}>
                  {label('catalog')}
                </SetButton>
              )}
            </div>
          )}
        </div>
        {waiting}
      </div>
    </section>
  );
};

export default AccountScreen;
