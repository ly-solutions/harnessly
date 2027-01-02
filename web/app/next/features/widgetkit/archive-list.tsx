// The `archive` card: an agent read the person's chats and lists the finished ones; the person looks, unticks what
// should stay and puts the rest away with one press. The agent never archives by itself: the marks are the person's
// settings, and this page writes them, as the inbox's own button does.
import { useMemo, useState } from 'react';
import { useAll } from '@/next/core/store';
import { markChats, useInboxMarks } from '@/next/features/sidebar/inbox-state';
import { plural, t } from '@/next/i18n';
import { goTo, ROUTE } from '@/next/routes/routes';
import { conversationsStore, useConvsAnswered } from '@/next/stores/conversations';
import Icon from '@/next/ui/icon';
import { toast } from '@/next/ui/toast';
import { archiveRows, chatFacts, sameFacts, type IArchiveRow } from './archive-rows';
import { parseTime } from './clock';
import type { IWArchiveProps } from './primitives.gen';

const SHORT = 5;

const ArchiveList = ({ items, at, readOnly }: IWArchiveProps & { readOnly: boolean }) => {
  const answered = useConvsAnswered(null);
  const marks = useInboxMarks();
  const facts = useAll(conversationsStore, () => chatFacts(items), sameFacts);
  const { archived, left, missing } = useMemo(
    () => archiveRows(items, facts, marks, parseTime(at) ?? 0),
    [items, facts, marks, at],
  );
  const [picks, setPicks] = useState<Record<string, boolean>>({});
  const [open, setOpen] = useState(false);
  // What the last press put away: «Вернуть» brings back those, not the ones the person had archived before.
  const [mine, setMine] = useState<string[] | null>(null);

  const ticked = (row: IArchiveRow) => picks[row.id] ?? row.state === 'ready';
  const chosen = left.filter(ticked);
  const all = left.length > 0 && chosen.length === left.length;
  const shown = open || left.length <= SHORT + 1 ? left : left.slice(0, SHORT);

  const write = (next: ReadonlyMap<string, number>) => {
    if (markChats(next)) return true;
    toast(t('next.sidebar.inbox.failed'), { tone: 'error' });
    return false;
  };
  const putAway = () => {
    if (!write(new Map(chosen.map((row) => [row.id, -row.activity])))) return;
    setMine(chosen.map((row) => row.id));
    setPicks({});
  };
  const restore = () => {
    if (write(new Map((mine ?? archived.map((row) => row.id)).map((id) => [id, 0])))) setMine(null);
  };

  if (!answered && !archived.length && !left.length)
    return <p className="hx-w-archive__hint">{t('next.widgets.archive.loading')}</p>;
  return (
    <div className="hx-w-archive">
      {archived.length > 0 && (
        <div className="hx-w-notice" data-tone="good" role="status">
          <Icon name="circle-check" size="sm" />
          <span>{plural(archived.length, 'next.widgets.archive.done')}</span>
          {!readOnly && (
            <button type="button" className="hx-w-more" onClick={restore}>
              {t('next.widgets.archive.restore')}
            </button>
          )}
        </div>
      )}
      {left.length > 0 && (
        <>
          <div className="hx-w-archive__head">
            <span>{t('next.widgets.archive.chosen', { n: chosen.length, all: left.length })}</span>
            {!readOnly && (
              <button
                type="button"
                className="hx-w-more"
                onClick={() => setPicks(Object.fromEntries(left.map((row) => [row.id, !all])))}
              >
                {t(all ? 'next.widgets.archive.none' : 'next.widgets.archive.all')}
              </button>
            )}
          </div>
          <ul className="hx-w-archive__list" data-open={String(open)}>
            {shown.map((row) => (
              <li key={row.id}>
                <button
                  type="button"
                  className="hx-w-option"
                  role="checkbox"
                  data-mode="multi"
                  aria-checked={ticked(row)}
                  disabled={readOnly}
                  onClick={() => setPicks((prev) => ({ ...prev, [row.id]: !ticked(row) }))}
                >
                  <span className="hx-w-option__mark">
                    <Icon name="check" size="sm" />
                  </span>
                  <span className="hx-w-option__text">
                    <b>{row.title}</b>
                    {row.state !== 'ready' && (
                      <small data-tone="warn">
                        {t(
                          row.state === 'pinned'
                            ? 'next.widgets.archive.pinned'
                            : 'next.widgets.archive.fresh',
                        )}
                      </small>
                    )}
                    {row.note && <small>{row.note}</small>}
                  </span>
                </button>
                <button
                  type="button"
                  className="hx-w-iconbtn"
                  title={t('next.widgets.archive.open')}
                  aria-label={`${t('next.widgets.archive.open')}: ${row.title}`}
                  onClick={() => goTo({ kind: ROUTE.chat, id: row.id })}
                >
                  <Icon name="arrow-up-right" size="sm" />
                </button>
              </li>
            ))}
          </ul>
          {left.length > SHORT + 1 && (
            <button type="button" className="hx-w-more" aria-expanded={open} onClick={() => setOpen(!open)}>
              {open ? t('next.widgets.archive.less') : plural(left.length, 'next.widgets.archive.more')}
            </button>
          )}
          <div className="hx-w-keys">
            <button
              type="button"
              className="hx-w-key"
              data-primary="true"
              disabled={readOnly || chosen.length === 0}
              onClick={putAway}
            >
              <Icon name="archive" size="sm" />
              {chosen.length > 0
                ? plural(chosen.length, 'next.widgets.archive.put')
                : t('next.widgets.archive.putNone')}
            </button>
          </div>
        </>
      )}
      {missing > 0 && <p className="hx-w-archive__hint">{plural(missing, 'next.widgets.archive.missing')}</p>}
    </div>
  );
};

export default ArchiveList;
