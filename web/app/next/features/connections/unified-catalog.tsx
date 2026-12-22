import { useMemo, useState, type ReactNode } from 'react';
import type { IConn } from '@/next/features/connections/api';
import ProductGlyph, { McpGlyph } from '@/next/features/connections/glyphs';
import type { IMcpCatalogEntry, IMcpServer, TMcpKind } from '@/next/features/connections/mcp-api';
import type { IConnectorConn, IConnectorSpec, TConnectorKind } from '@/next/features/connectors/api';
import { SetButton } from '@/next/features/settings/rows';
import { locale, t } from '@/next/i18n';
import Icon from '@/next/ui/icon';

type CatalogCategory = 'all' | 'tasks' | 'comm' | 'docs' | 'tools';

interface CatalogItem {
  key: string;
  source: 'native' | 'connector' | 'mcp';
  id: string;
  name: string;
  summary: string;
  category: Exclude<CatalogCategory, 'all'>;
  connected: boolean;
  /** Native kind or MCP id for glyph. */
  glyph: string;
}

const NATIVE_CATALOG: readonly {
  id: string;
  name: string;
  summaryEn: string;
  summaryRu: string;
  category: Exclude<CatalogCategory, 'all'>;
}[] = [
  {
    id: 'youtrack',
    name: 'YouTrack',
    summaryEn: 'Issues and agile boards',
    summaryRu: 'Задачи и доски',
    category: 'tasks',
  },
  {
    id: 'jira',
    name: 'Jira',
    summaryEn: 'Cloud and Server issues',
    summaryRu: 'Задачи Cloud и Server',
    category: 'tasks',
  },
  {
    id: 'linear',
    name: 'Linear',
    summaryEn: 'Issues and cycles',
    summaryRu: 'Задачи и циклы',
    category: 'tasks',
  },
  {
    id: 'gitlab',
    name: 'GitLab',
    summaryEn: 'Issues, merge requests and code',
    summaryRu: 'Задачи, MR и код',
    category: 'tasks',
  },
  {
    id: 'github',
    name: 'GitHub',
    summaryEn: 'Issues, pull requests and code',
    summaryRu: 'Задачи, PR и код',
    category: 'tasks',
  },
  {
    id: 'confluence',
    name: 'Confluence',
    summaryEn: 'Wiki pages and spaces',
    summaryRu: 'Страницы вики и пространства',
    category: 'docs',
  },
  {
    id: 'notion',
    name: 'Notion',
    summaryEn: 'Pages and knowledge base',
    summaryRu: 'Страницы и база знаний',
    category: 'docs',
  },
  {
    id: 'outline',
    name: 'Outline',
    summaryEn: 'Team wiki pages',
    summaryRu: 'Командная вики',
    category: 'docs',
  },
];

const connectorCategory = (kind: TConnectorKind): Exclude<CatalogCategory, 'all'> => {
  if (kind === 'mail' || kind === 'calendar' || kind === 'chat') return 'comm';
  if (kind === 'files' || kind === 'feed') return 'docs';
  return 'tools';
};

const mcpCategory = (kind: TMcpKind): Exclude<CatalogCategory, 'all'> => {
  if (kind === 'tasks' || kind === 'code') return 'tasks';
  if (kind === 'mail' || kind === 'calendar' || kind === 'chat' || kind === 'social' || kind === 'meetings') {
    return 'comm';
  }
  if (kind === 'docs' || kind === 'files' || kind === 'design' || kind === 'media') return 'docs';
  return 'tools';
};

const label = (key: string) => t(`next.connections.accounts.${key}`);

const looksLikeUrl = (value: string): boolean => /^https?:\/\/\S+/i.test(value.trim());

export interface IUnifiedCatalogProps {
  nativeConns: readonly IConn[];
  mcpServers: readonly IMcpServer[];
  mcpCatalog: readonly IMcpCatalogEntry[];
  connectorSpecs: readonly IConnectorSpec[];
  connectorConns: readonly IConnectorConn[];
  initialUrl?: string;
  onOpenMcp: (id: string) => void;
  renderNativeConnect: (initialUrl?: string) => ReactNode;
  /** The form of one connector, with what is connected of it. */
  renderConnectorCatalog: (connector: string) => ReactNode;
  renderMcpCustom: () => ReactNode;
}

export const UnifiedCatalog = ({
  nativeConns,
  mcpServers,
  mcpCatalog,
  connectorSpecs,
  connectorConns,
  initialUrl,
  onOpenMcp,
  renderNativeConnect,
  renderConnectorCatalog,
  renderMcpCustom,
}: IUnifiedCatalogProps) => {
  const [query, setQuery] = useState(initialUrl ?? '');
  const [category, setCategory] = useState<CatalogCategory>('all');
  const [focused, setFocused] = useState<'link' | 'custom' | { connector: string } | null>(
    initialUrl ? 'link' : null,
  );

  const isRu = locale() === 'ru';

  const items = useMemo<CatalogItem[]>(() => {
    const out: CatalogItem[] = [];
    for (const item of NATIVE_CATALOG) {
      out.push({
        key: `native:${item.id}`,
        source: 'native',
        id: item.id,
        name: item.name,
        summary: isRu ? item.summaryRu : item.summaryEn,
        category: item.category,
        connected: nativeConns.some((c) => c.kind === item.id),
        glyph: item.id,
      });
    }
    for (const spec of connectorSpecs) {
      out.push({
        key: `connector:${spec.id}`,
        source: 'connector',
        id: spec.id,
        name: spec.title,
        summary: spec.summary,
        category: connectorCategory(spec.kind),
        connected: connectorConns.some((c) => c.connector === spec.id),
        glyph: spec.id,
      });
    }
    for (const entry of mcpCatalog) {
      out.push({
        key: `mcp:${entry.id}`,
        source: 'mcp',
        id: entry.id,
        name: entry.name,
        summary: (isRu && entry.blurbRu) || entry.blurb,
        category: mcpCategory(entry.kind),
        connected: mcpServers.some((s) => s.catalogId === entry.id),
        glyph: entry.id,
      });
    }
    return out;
  }, [connectorConns, connectorSpecs, isRu, mcpCatalog, mcpServers, nativeConns]);

  const trimmed = query.trim().toLocaleLowerCase();
  const isUrl = looksLikeUrl(query);
  const home = !trimmed && category === 'all';
  const visible = useMemo(
    () =>
      items.filter((item) => {
        if (category !== 'all' && item.category !== category) return false;
        if (!trimmed || isUrl) return true;
        return (
          item.name.toLocaleLowerCase().includes(trimmed) ||
          item.summary.toLocaleLowerCase().includes(trimmed) ||
          item.id.toLocaleLowerCase().includes(trimmed)
        );
      }),
    [items, category, trimmed, isUrl],
  );

  if (focused === 'link') {
    return (
      <div className="hx-ca-focus">
        <button type="button" className="hx-ca-back" onClick={() => setFocused(null)}>
          <Icon name="chevron-left" size="sm" />
          {label('catalog')}
        </button>
        {renderNativeConnect(looksLikeUrl(query) ? query.trim() : undefined)}
      </div>
    );
  }

  if (focused !== null && typeof focused === 'object') {
    return (
      <div className="hx-ca-focus">
        <button type="button" className="hx-ca-back" onClick={() => setFocused(null)}>
          <Icon name="chevron-left" size="sm" />
          {label('catalog')}
        </button>
        {renderConnectorCatalog(focused.connector)}
      </div>
    );
  }

  if (focused === 'custom') {
    return (
      <div className="hx-ca-focus">
        <button type="button" className="hx-ca-back" onClick={() => setFocused(null)}>
          <Icon name="chevron-left" size="sm" />
          {label('catalog')}
        </button>
        {renderMcpCustom()}
      </div>
    );
  }

  const openItem = (item: CatalogItem) => {
    if (item.source === 'native') setFocused('link');
    else if (item.source === 'connector') setFocused({ connector: item.id });
    else onOpenMcp(item.id);
  };

  const popular = items.slice(0, 9);
  const catMeta: readonly { id: Exclude<CatalogCategory, 'all'>; icon: string }[] = [
    { id: 'tasks', icon: 'square-kanban' },
    { id: 'docs', icon: 'files' },
    { id: 'comm', icon: 'messages-square' },
    { id: 'tools', icon: 'server' },
  ];

  return (
    <div className="hx-lk__cat-wrap">
      <label className="hx-lk__srch">
        <Icon name="search" size="sm" />
        <input
          type="search"
          aria-label={label('catalogSearch')}
          placeholder={label('catalogSearch')}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        {query && (
          <button type="button" className="hx-lk__srch-x" aria-label="Очистить" onClick={() => setQuery('')}>
            <Icon name="x" size="sm" />
          </button>
        )}
      </label>

      {isUrl && (
        <div className="hx-lk__found">
          <span className="hx-lk__lg">
            <Icon name="link" size="sm" />
          </span>
          <div className="hx-lk__found-t">
            <b>{query.trim()}</b>
            <span>Подключить сервис по ссылке</span>
          </div>
          <SetButton tone="primary" onClick={() => setFocused('link')}>
            {label('catalogByLink')}
          </SetButton>
        </div>
      )}

      {home ? (
        <>
          <div className="hx-lk__cat">
            <div className="hx-set__cat-t">Популярное</div>
            <div className="hx-lk__grid">
              {popular.map((item) => (
                <button key={item.key} type="button" className="hx-lk__tile" onClick={() => openItem(item)}>
                  <span className="hx-lk__lg">
                    {item.source === 'native' ? (
                      <ProductGlyph kind={item.glyph} size="sm" />
                    ) : (
                      <McpGlyph id={item.glyph} name={item.name} size="sm" />
                    )}
                  </span>
                  <span className="hx-lk__t">
                    <span className="hx-lk__l1">
                      <span className="hx-lk__nm">{item.name}</span>
                      {item.connected && <i className="hx-lk__dot" data-tone="ok" />}
                    </span>
                    <span className="hx-lk__sub">{item.summary}</span>
                  </span>
                  <Icon name="arrow-right" size="sm" className="hx-lk__go" />
                </button>
              ))}
            </div>
          </div>

          <div className="hx-lk__cat">
            <div className="hx-set__cat-t">Категории</div>
            <div className="hx-lk__catl">
              {catMeta.map((c) => {
                const inCat = items.filter((i) => i.category === c.id);
                if (inCat.length === 0) return null;
                const examples = inCat
                  .slice(0, 4)
                  .map((i) => i.name)
                  .join(', ');
                return (
                  <button key={c.id} type="button" className="hx-lk__catr" onClick={() => setCategory(c.id)}>
                    <span className="hx-lk__lg">
                      <Icon name={c.icon} size="sm" />
                    </span>
                    <span className="hx-lk__catr-t">
                      <b>{label(`catalogCat.${c.id}`)}</b>
                      <span>{examples}</span>
                    </span>
                    <em>{inCat.length}</em>
                    <Icon name="arrow-right" size="sm" className="hx-lk__go" />
                  </button>
                );
              })}
            </div>
          </div>

          <button type="button" className="hx-lk__own" onClick={() => setFocused('custom')}>
            <Icon name="workflow" size="sm" />
            <span>
              Нет нужного? <b>Свой MCP или API</b>
            </span>
            <Icon name="chevron-right" size="sm" />
          </button>
        </>
      ) : (
        <div className="hx-lk__cat">
          <div className="hx-set__cat-t hx-lk__crumb">
            {category !== 'all' && (
              <>
                <button type="button" className="hx-set__rs-reset" onClick={() => setCategory('all')}>
                  Все категории
                </button>
                {' / '}
              </>
            )}
            {category !== 'all' ? label(`catalogCat.${category}`) : `Найдено: ${visible.length}`}
          </div>
          {visible.length > 0 ? (
            <div className="hx-lk__grid">
              {visible.map((item) => (
                <button key={item.key} type="button" className="hx-lk__tile" onClick={() => openItem(item)}>
                  <span className="hx-lk__lg">
                    {item.source === 'native' ? (
                      <ProductGlyph kind={item.glyph} size="sm" />
                    ) : (
                      <McpGlyph id={item.glyph} name={item.name} size="sm" />
                    )}
                  </span>
                  <span className="hx-lk__t">
                    <span className="hx-lk__l1">
                      <span className="hx-lk__nm">{item.name}</span>
                      {item.connected && <i className="hx-lk__dot" data-tone="ok" />}
                    </span>
                    <span className="hx-lk__sub">{item.summary}</span>
                  </span>
                  <Icon name="arrow-right" size="sm" className="hx-lk__go" />
                </button>
              ))}
            </div>
          ) : (
            <div className="hx-lk__empty">
              <span>{label('noMatches')}</span>
              <button type="button" className="hx-set__rs-reset" onClick={() => setFocused('custom')}>
                Свой MCP или API
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
};

export default UnifiedCatalog;
