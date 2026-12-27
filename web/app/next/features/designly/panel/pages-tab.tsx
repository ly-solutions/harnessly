// «Макет → Страницы»: every page of the project, numbered, in a dense list with a search — how many there are
// (or how many the search found), the words found lit, Enter opens the first one. The page on screen is lit and
// scrolled to; a dot marks a page the agent of this chat changed. Whoever may edit gets «+ Новая страница» and each
// row's «⋯»: open, open in a new tab, rename in place, duplicate as a variant, delete (asked once more).
import { Fragment, useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import PageSettings from './page-settings';
import PageRowMenu from './page-row-menu';
import '@/next/styles/design-side.css';
import Icon from '@/next/ui/icon';
import { plural, t } from '@/next/i18n';

export interface IPanelPage {
  defaultDevice?: string;
  path: string;
  name: string;
}

/** What may be done with the pages; each resolves when done and throws a refusal. */
export interface IPageActions {
  create: () => Promise<void>;
  setDevice: (path: string, device: string) => Promise<void>;
  duplicate: (path: string) => Promise<void>;
  rename: (path: string, title: string) => Promise<void>;
  remove: (path: string) => Promise<void>;
  /** Says what went wrong. */
  failed: (error: unknown) => void;
}

export interface IPagesTabProps {
  pages: readonly IPanelPage[];
  current: string | null;
  /** The pages the agent of this chat changed. */
  changed: ReadonlySet<string>;
  onPick: (path: string) => void;
  /** The page's own address, for «Открыть в новой вкладке». */
  hrefOf?: (path: string) => string;
  /** Absent for whoever may only look. */
  actions?: IPageActions;
}

const wordsOf = (query: string) => query.toLowerCase().split(/\s+/).filter(Boolean);

/** The pages a search finds: every word of it in the name or the path, any case. */
export const findPages = (pages: readonly IPanelPage[], query: string) => {
  const words = wordsOf(query);
  if (words.length === 0) return pages;
  return pages.filter((p) => {
    const hay = `${p.name} ${p.path}`.toLowerCase();
    return words.every((w) => hay.includes(w));
  });
};

/** The name with the search's words lit. */
export const litName = (name: string, query: string): ReactNode[] => {
  const words = wordsOf(query);
  if (words.length === 0) return [name];
  const lower = name.toLowerCase();
  const on = new Array<boolean>(name.length).fill(false);
  for (const w of words) {
    for (let at = lower.indexOf(w); at >= 0; at = lower.indexOf(w, at + w.length))
      on.fill(true, at, at + w.length);
  }
  const out: ReactNode[] = [];
  let from = 0;
  for (let i = 1; i <= name.length; i++) {
    if (i < name.length && on[i] === on[from]) continue;
    const part = name.slice(from, i);
    out.push(on[from] ? <mark key={from}>{part}</mark> : <Fragment key={from}>{part}</Fragment>);
    from = i;
  }
  return out;
};

const PagesTab = ({ pages, current, changed, onPick, hrefOf, actions }: IPagesTabProps) => {
  const [query, setQuery] = useState('');
  const [settings, setSettings] = useState<string | null>(null);
  const returnTo = useRef<string | null>(null);
  const [renaming, setRenaming] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const list = useRef<HTMLDivElement>(null);
  const found = findPages(pages, query);
  const number = new Map(pages.map((p, i) => [p.path, i + 1]));

  // The page on screen is in view when the tab opens.
  useEffect(() => {
    list.current?.querySelector('[aria-current="true"]')?.scrollIntoView?.({ block: 'center' });
  }, []);

  useEffect(() => {
    if (settings !== null || !returnTo.current) return;
    const trigger = Array.from(
      list.current?.querySelectorAll<HTMLButtonElement>('[data-page-menu]') ?? [],
    ).find((el) => el.dataset.pageMenu === returnTo.current);
    trigger?.focus();
    returnTo.current = null;
  }, [settings]);

  const run = (job: () => Promise<void>) => {
    if (!actions || busy) return;
    setBusy(true);
    job()
      .catch(actions.failed)
      .finally(() => setBusy(false));
  };

  const onSearchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' && found.length > 0) {
      e.preventDefault();
      onPick(found[0].path);
    }
    if (e.key === 'Escape' && query !== '') {
      e.preventDefault();
      setQuery('');
    }
  };

  const onRenameKey = (e: KeyboardEvent<HTMLInputElement>, p: IPanelPage) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      setRenaming(null);
      return;
    }
    if (e.key !== 'Enter') return;
    e.preventDefault();
    const title = e.currentTarget.value.trim();
    setRenaming(null);
    if (title !== '' && title !== p.name && actions) run(() => actions.rename(p.path, title));
  };

  const editedPage = pages.find((p) => p.path === settings);
  if (editedPage && actions)
    return (
      <PageSettings
        key={editedPage.path}
        page={editedPage}
        actions={actions}
        onBack={() => {
          returnTo.current = editedPage.path;
          setSettings(null);
        }}
      />
    );

  return (
    <div className="hx-ds__pane hx-ds-pages" data-busy={busy || undefined}>
      <div className="hx-ds-pages__head">
        <span className="hx-ds-pages__count">
          {query.trim() === ''
            ? plural(pages.length, 'next.ds.pages.count')
            : t('next.ds.pages.found', { n: found.length, all: pages.length })}
        </span>
        {actions && (
          <button
            type="button"
            className="hx-ds-pages__new"
            disabled={busy}
            onClick={() => run(actions.create)}
          >
            <Icon name="plus" size="sm" />
            <span>{t('next.ds.pages.new')}</span>
          </button>
        )}
      </div>
      <label className="hx-ds-search">
        <Icon name="search" size="sm" />
        <input
          value={query}
          placeholder={t('next.ds.pages.search')}
          aria-label={t('next.ds.pages.search')}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={onSearchKey}
        />
      </label>
      <div ref={list} className="hx-ds-plist" role="list">
        {found.map((p) => {
          const on = p.path === current;
          return (
            <div key={p.path} className="hx-ds-pli" role="listitem">
              {renaming === p.path ? (
                <input
                  className="hx-ds-pli__rename"
                  defaultValue={p.name}
                  aria-label={t('next.ds.pages.rename')}
                  autoFocus
                  onFocus={(e) => e.currentTarget.select()}
                  onBlur={() => setRenaming(null)}
                  onKeyDown={(e) => onRenameKey(e, p)}
                />
              ) : (
                <button
                  type="button"
                  className="hx-ds-pli__go"
                  aria-current={on}
                  onClick={() => onPick(p.path)}
                >
                  <span className="hx-ds-pli__num">{number.get(p.path)}</span>
                  <span className="hx-ds-pli__name">{litName(p.name, query)}</span>
                  {changed.has(p.path) && (
                    <i
                      className="hx-ds-dotmark"
                      title={t('next.ds.pages.changed')}
                      aria-label={t('next.ds.pages.changed')}
                    />
                  )}
                </button>
              )}
              {renaming !== p.path && (hrefOf || actions) && (
                <PageRowMenu
                  page={p}
                  href={hrefOf?.(p.path)}
                  onPick={() => onPick(p.path)}
                  edit={
                    actions
                      ? {
                          settings: () => setSettings(p.path),
                          rename: () => setRenaming(p.path),
                          duplicate: () => run(() => actions.duplicate(p.path)),
                          remove: pages.length < 2 ? null : () => run(() => actions.remove(p.path)),
                        }
                      : undefined
                  }
                />
              )}
            </div>
          );
        })}
      </div>
      {found.length === 0 && <div className="hx-ds__empty">{t('next.ds.pages.none')}</div>}
    </div>
  );
};

export default PagesTab;
