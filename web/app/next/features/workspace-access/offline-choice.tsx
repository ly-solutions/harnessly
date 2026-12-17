import { useEffect, useState } from 'react';
import { useAll } from '@/next/core/store';
import { t } from '@/next/i18n';
import { offlineBase } from '@/next/offline/client';
import { owner, shelf } from '@/next/offline/storage';
import { useMe, personKey } from '@/next/stores/me';
import { feedStore, entryStore, turnStore, key, type FeedView } from '@/next/stores/conversation';
import { conversationsStore } from '@/next/stores/conversations';
import OfflineDesign from '@/next/features/designly/offline-design';
import Icon from '@/next/ui/icon';

interface Design {
  machine: string;
  id: string;
  title: string;
}

// Only list copies belonging to the current offline account. Read one
// cursor at a time: an entire shelf of blobs can be over a hundred MiB.
async function designs(person: string): Promise<Design[]> {
  const base = offlineBase();
  const db = await shelf(base, person);
  try {
    return await new Promise<Design[]>((resolve, reject) => {
      const rows: Design[] = [];
      const scan = db.transaction('copies').objectStore('copies').index('at').openCursor(null, 'prev');
      scan.onsuccess = () => {
        const cursor = scan.result;
        if (!cursor) {
          resolve(owner(base) === person ? rows : []);
          return;
        }
        try {
          const k: unknown = JSON.parse(String(cursor.primaryKey));
          if (
            Array.isArray(k) &&
            k[0] === 'design' &&
            typeof k[1] === 'string' &&
            typeof k[2] === 'string' &&
            cursor.value.kind === 'html' &&
            cursor.value.body?.size
          )
            rows.push({ machine: k[1], id: k[2], title: String(cursor.value.title || k[2]) });
        } catch {
          /* A different kind of saved item. */
        }
        cursor.continue();
      };
      scan.onerror = () => reject(scan.error);
    });
  } finally {
    db.close();
  }
}

const chatMessages = (feed: FeedView) => {
  const ids = feed.rows.flatMap((row) =>
    row.k === 'entry' ? [row.id] : (turnStore.get(key(feed.convId, row.id))?.entryIds ?? []),
  );
  return ids.flatMap((id) => {
    const e = entryStore.get(key(feed.convId, id));
    if (e?.t === 'user' || e?.t === 'say')
      return [{ id, user: e.t === 'user', text: e.t === 'user' ? e.text : e.md }];
    return [];
  });
};

function LocalHistory({ person }: { person: string }) {
  const [items, setItems] = useState<Design[]>([]);
  const [opened, open] = useState(false);
  const [design, setDesign] = useState<Design | null>(null);
  const [chat, setChat] = useState<FeedView | null>(null);
  const feeds = useAll(feedStore, (store) =>
    [...store.values()].filter((f) => f.loaded && !f.error && chatMessages(f).length > 0),
  );
  useEffect(() => {
    let alive = true;
    void designs(person)
      .then((v) => {
        if (alive) setItems(v);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [person]);
  if (!items.length && !feeds.length) return null;
  if (!opened)
    return (
      <button type="button" className="hx-btn" data-variant="ghost" onClick={() => open(true)}>
        <Icon name="hard-drive" size="sm" />
        {t('next.workspace.openOffline')}
      </button>
    );
  return (
    <div className="hx-access__offline">
      {design ? (
        <OfflineDesign machine={design.machine} id={design.id} onBack={() => setDesign(null)} />
      ) : (
        <>
          <button
            type="button"
            className="hx-btn"
            data-variant="ghost"
            onClick={() => (chat ? setChat(null) : open(false))}
          >
            <Icon name="arrow-left" size="sm" />
            {t('next.site.back')}
          </button>
          <div className="hx-access__shelf">
            <h2>
              {chat
                ? conversationsStore.get(chat.convId)?.title || t('next.workspace.savedChat')
                : t('next.workspace.saved')}
            </h2>
            {chat ? (
              chatMessages(chat).map((m) => (
                <p key={m.id} className={m.user ? 'hx-access__question' : undefined}>
                  {m.text}
                </p>
              ))
            ) : (
              <>
                {feeds.map((f) => (
                  <button
                    type="button"
                    key={f.convId}
                    className="hx-access__device"
                    onClick={() => setChat(f)}
                  >
                    <Icon name="message-square" />
                    {conversationsStore.get(f.convId)?.title || t('next.workspace.savedChat')}
                  </button>
                ))}
                {items.map((item) => (
                  <button
                    type="button"
                    key={JSON.stringify([item.machine, item.id])}
                    className="hx-access__device"
                    onClick={() => setDesign(item)}
                  >
                    <Icon name="palette" />
                    {item.title}
                  </button>
                ))}
              </>
            )}
          </div>
        </>
      )}
    </div>
  );
}

export default function OfflineChoice() {
  const me = useMe();
  const person = owner(offlineBase());
  if (!person || me.k === 'signed-out' || (me.k === 'ready' && personKey(me.me) !== person)) return null;
  return <LocalHistory key={person} person={person} />;
}
