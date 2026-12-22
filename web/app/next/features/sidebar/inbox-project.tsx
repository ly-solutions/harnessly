import { useState } from 'react';
import { t } from '@/next/i18n';
import Popover from '@/next/ui/popover';
import Icon from '@/next/ui/icon';
import { isMac } from '@/next/features/keys/chord';
import type { ISidebarProject } from './types';

export default function InboxProject({
  projects,
  selected,
  pick,
  create,
}: {
  projects: readonly ISidebarProject[];
  selected: ISidebarProject | null;
  pick: (id: string | null) => void;
  create: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const filter = query.trim().toLowerCase();
  const matches = projects.filter((p) => !p.elsewhere && p.name.toLowerCase().includes(filter));
  const choose = (id: string | null) => {
    pick(id);
    setOpen(false);
    setQuery('');
  };
  return (
    <div className="hx-inbox-project">
      <Popover
        open={open}
        onOpenChange={(v) => {
          setOpen(v);
          setQuery('');
        }}
        label={t('next.sidebar.inbox.project')}
        className="hx-cmenu hx-inbox-menu hx-sheet-phone"
        trigger={
          <button type="button" className="hx-btn" data-size="sm" data-variant="ghost">
            <Icon name="folder" size="sm" />
            <span className="hx-inbox-project__name">
              {selected?.name ?? t('next.sidebar.inbox.project')}
            </span>
            <Icon name="chevron-down" size="sm" />
          </button>
        }
      >
        <input
          className="hx-inbox-find"
          value={query}
          placeholder={t('next.sidebar.inbox.find')}
          aria-label={t('next.sidebar.inbox.find')}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.nativeEvent.isComposing && matches[0]) {
              e.preventDefault();
              choose(matches[0].id);
            }
          }}
        />
        <div className="hx-inbox-results">
          {!filter && (
            <button className="hx-cmenu__item" type="button" onClick={() => choose(null)}>
              {t('next.sidebar.inbox.none')}
            </button>
          )}
          {matches.map((p) => (
            <button key={p.id} type="button" className="hx-cmenu__item" onClick={() => choose(p.id)}>
              <Icon name="folder" size="sm" />
              <span className="hx-cmenu__txt">{p.name}</span>
              {selected?.id === p.id && <Icon name="check" size="sm" />}
            </button>
          ))}
          {filter && !matches.length && <div className="hx-cmenu__vm">{t('next.sidebar.inbox.empty')}</div>}
        </div>
        <button
          type="button"
          className="hx-cmenu__item"
          onClick={() => {
            setOpen(false);
            create();
          }}
        >
          <Icon name="folder-plus" size="sm" />
          {t('next.sidebar.newProject')}
        </button>
      </Popover>
      <span>{t('next.sidebar.inbox.launch').replace('⌘', isMac() ? '⌘' : 'Ctrl+')}</span>
    </div>
  );
}
