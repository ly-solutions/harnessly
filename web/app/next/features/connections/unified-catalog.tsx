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

const CATEGORIES: readonly CatalogCategory[] = ['all', 'tasks', 'comm', 'docs', 'tools'];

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
  renderConnectorCatalog: () => ReactNode;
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
  const [focused, setFocused] = useState<'link' | 'connector' | 'custom' | null>(initialUrl ? 'link' : null);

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

  if (focused === 'connector') {
    return (
      <div className="hx-ca-focus">
        <button type="button" className="hx-ca-back" onClick={() => setFocused(null)}>
          <Icon name="chevron-left" size="sm" />
          {label('catalog')}
        </button>
        {renderConnectorCatalog()}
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

  const trimmed = query.trim().toLocaleLowerCase();
  const isUrl = looksLikeUrl(query);
  const visible = items.filter((item) => {
    if (category !== 'all' && item.category !== category) return false;
    if (!trimmed || isUrl) return true;
    return (
      item.name.toLocaleLowerCase().includes(trimmed) ||
      item.summary.toLocaleLowerCase().includes(trimmed) ||
      item.id.toLocaleLowerCase().includes(trimmed)
    );
  });

  return (
    <div className="hx-ca-cat">
      <div className="hx-ca-toolbar">
        <label className="hx-ca-search">
          <Icon name="search" size="sm" />
          <input
            type="search"
            aria-label={label('catalogSearch')}
            placeholder={label('catalogSearch')}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </label>
        {isUrl && (
          <div className="hx-ca-urlbar">
            <span>{query.trim()}</span>
            <SetButton tone="primary" onClick={() => setFocused('link')}>
              {label('catalogByLink')}
            </SetButton>
          </div>
        )}
        <div className="hx-ca-filters" role="group" aria-label={label('catalog')}>
          {CATEGORIES.map((cat) => (
            <button
              key={cat}
              type="button"
              className="hx-ca-chip"
              aria-pressed={category === cat}
              onClick={() => setCategory(cat)}
            >
              {label(`catalogCat.${cat}`)}
            </button>
          ))}
        </div>
      </div>

      {visible.length > 0 ? (
        <div className="hx-ca-cat-grid">
          {visible.map((item) => (
            <button
              key={item.key}
              type="button"
              className="hx-ca-cat-card"
              onClick={() => {
                if (item.source === 'native') setFocused('link');
                else if (item.source === 'connector') setFocused('connector');
                else onOpenMcp(item.id);
              }}
            >
              <span className="hx-ca-cat-card__head">
                {item.source === 'native' ? (
                  <ProductGlyph kind={item.glyph} />
                ) : (
                  <McpGlyph id={item.glyph} name={item.name} />
                )}
                <span className="hx-ca-cat-card__title">
                  <strong>{item.name}</strong>
                  <small>{label(`source.${item.source}`)}</small>
                </span>
                {item.connected && <span className="hx-ca-badge">{label('catalogConnected')}</span>}
              </span>
              {item.summary && <p className="hx-ca-cat-card__desc">{item.summary}</p>}
            </button>
          ))}
        </div>
      ) : (
        <div className="hx-ca-card">
          <div className="hx-ca-empty">
            <p>{label('noMatches')}</p>
          </div>
        </div>
      )}

      <div className="hx-ca-cat-foot">
        <SetButton tone="ghost" icon="link" onClick={() => setFocused('link')}>
          {label('catalogByLink')}
        </SetButton>
        <SetButton tone="ghost" icon="plus" onClick={() => setFocused('custom')}>
          {label('catalogCustom')}
        </SetButton>
      </div>
    </div>
  );
};

export default UnifiedCatalog;
