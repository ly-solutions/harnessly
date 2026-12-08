// The notices on the live list of conversations: an event in a chat the person is not looking at (another chat is
// open, or the page is hidden or behind another window) becomes a notice, a chime, «(n)» in the tab's title and a dot
// on its icon, and with the page hidden a notification of the system. What the list showed before the machine's own
// snapshot (the browser's cache) and what a chat stood at when first seen are no news. Opening the chat clears its
// notice; so does the chat moving past it (the question answered elsewhere, the answer read on another device).
import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react';
import { hubChatAddress } from '@/next/core/hub-address';
import { noticeEventOf } from '@/next/features/notifications/notice-events';
import {
  playSound,
  setIconDot,
  showSystem,
  titleWithCount,
  unlockSound,
} from '@/next/features/notifications/ping';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { nativeShell, nativeShellNow } from '@/next/lib/native/native';
import { useStore } from '@/next/core/store';
import { t } from '@/next/i18n';
import { routePath, ROUTE } from '@/next/routes/routes';
import { activeMachineStore } from '@/next/stores/machines';
import { startNoticesSync } from '@/next/stores/notices-sync';
import { setLookingAt } from '@/next/stores/looking-at';
import { convsLoadedStore, useConversationList } from '@/next/stores/conversations';
import {
  clearChatNotices,
  clearLinkNotices,
  dismissAllNotices,
  dismissNotice,
  dropNotices,
  noticesSnapshot,
  notifySnapshot,
  pushNotice,
  SAMPLE_CHAT,
  setNoticesPerson,
  useNoticeList,
  type INotice,
  type INotifySettings,
  type TNoticeSound,
} from '@/next/stores/notices';
import type { Conversation } from '@/next/protocol/v2';

/** What the service worker's click and the current interface's links ask for: open this chat (hooks/use-web-push.ts). */
const OPEN_CONVERSATION_EVENT = 'hl:open-conversation';
/** The last event a window of this browser chimed for: two windows of the app do not both chime. */
const PING_KEY = 'hx-notice-ping';

export const firstToPing = (key: string): boolean => {
  try {
    if (window.localStorage.getItem(PING_KEY) === key) return false;
    window.localStorage.setItem(PING_KEY, key);
  } catch {
    // Storage blocked: this window chimes on its own.
  }
  return true;
};

/** The sound an event makes: a permission waits now, a question or a plan waits, a turn is ready; a failure is quiet. */
export const soundOf = (kind: INotice['kind'], conv: Pick<Conversation, 'gate'>): TNoticeSound | null => {
  if (kind === 'waiting') return conv.gate?.kind === 'permission' ? 'urgent' : 'wait';
  if (kind === 'done') return 'done';
  return null;
};

const LOUDNESS: Record<TNoticeSound, number> = { urgent: 3, wait: 2, done: 1 };

/** Of two sounds the one that says more: «waits now» over «waits» over «ready». */
export const louder = (a: TNoticeSound | null, b: TNoticeSound | null): TNoticeSound | null => {
  if (a === null) return b;
  if (b === null) return a;
  return LOUDNESS[b] > LOUDNESS[a] ? b : a;
};

/** Whether this sound is on: the sounds at all and this one. */
export const soundOn = (settings: INotifySettings, sound: TNoticeSound | null): sound is TNoticeSound =>
  sound !== null && settings.sound && settings.sounds[sound];

/**
 * The page is on screen. Not document.hasFocus(): on a phone, and while the focus is in a frame of the right pane (a
 * browser tab, a board), the page has no focus though the person looks at it, and the open chat got a notice of its own
 * turn.
 */
export const pageVisible = (): boolean => document.visibilityState === 'visible';

const onVisibility = (notify: () => void) => {
  document.addEventListener('visibilitychange', notify);
  return () => document.removeEventListener('visibilitychange', notify);
};

/** pageVisible, kept current. */
export const usePageVisible = (): boolean => useSyncExternalStore(onVisibility, pageVisible, () => true);

/** A notice of the chat in sight while the page is on screen is no news: its turn is right there. Its
 *  notices are kept away from the plate, also the ones that came from another device through the sync. */
export const outOfSight = <T extends { chatId: string | null }>(
  items: readonly T[],
  inSight: string | null,
  visible: boolean,
): readonly T[] => (inSight === null || !visible ? items : items.filter((item) => item.chatId !== inSight));

/**
 * A notice whose chat stands at another event goes only once the chat has stood there this long: a sync that shows the
 * record for a moment as it was (another copy of it, a reconnect) does not take the notice away and bring it back.
 */
export const DROP_SETTLE_MS = 1500;

/**
 * The notices to take away now. `leaving` (kept by the caller) remembers since when each notice's chat stands elsewhere;
 * a chat back at the notice's event forgets it. `current` is each chat's event now (absent: not known yet).
 */
export const settledDrops = (
  leaving: Map<string, number>,
  notices: readonly INotice[],
  current: ReadonlyMap<string, string | null>,
  now: number,
): ReadonlySet<string> => {
  const drop = new Set<string>();
  const listed = new Set<string>();
  for (const n of notices) {
    listed.add(n.key);
    if (!current.has(n.chatId) || current.get(n.chatId) === n.key) {
      leaving.delete(n.key);
      continue;
    }
    const since = leaving.get(n.key) ?? now;
    leaving.set(n.key, since);
    if (now - since >= DROP_SETTLE_MS) drop.add(n.key);
  }
  for (const key of [...leaving.keys()]) if (!listed.has(key) || drop.has(key)) leaving.delete(key);
  return drop;
};

/** A news of the hub that came while the page is open (a request for access to a design, a comment or a mention on
 *  it): no chat makes it, so the chats' watch below never pings for it. It sounds in a page in front, and in one in the
 *  background it is a notification of the system that opens the page it is about. */
export const pingArrived = (doc: INotice): void => {
  if (doc.chatId || doc.kind !== 'access') return;
  const settings = notifySnapshot();
  if (!settings.kinds.access) return;
  const onPage =
    typeof window !== 'undefined' && doc.link !== undefined && window.location.pathname === doc.link;
  if (document.visibilityState === 'visible') {
    if (!onPage && soundOn(settings, 'wait') && firstToPing(doc.key)) playSound('wait');
    if (!nativeShellNow()?.has('notify.show.v2')) return;
  }
  if (!settings.system) return;
  const url = doc.link ?? '';
  void showSystem({
    key: doc.key,
    title: doc.title,
    text: doc.text,
    url,
    always: true,
    onClick: () => {
      if (url) window.location.assign(url);
    },
  });
};

/** What a click on the shell's notification opens: its chat, else the page it was about (a news of the hub). */
export const openClicked = (
  click: { chat?: string; url?: string } | null | undefined,
  openChat: (id: string) => void,
  assign: (url: string) => void = (url) => window.location.assign(url),
): void => {
  if (click?.chat) openChat(click.chat);
  else if (click?.url) assign(click.url);
};

export const useTabNoticeCount = (count: number): void => {
  useEffect(() => {
    document.title = titleWithCount(document.title, count);
    setIconDot(count > 0);
    let stale = false;
    void nativeShell().then((native) => {
      if (!stale && native?.has('dock.badge'))
        void native.call('dock.badge', { count }).catch(() => undefined);
    });
    return () => {
      stale = true;
    };
  }, [count]);
  useEffect(
    () => () => {
      document.title = titleWithCount(document.title, 0);
      setIconDot(false);
    },
    [],
  );
};

export interface INoticesOptions {
  /** Whose notices: one list per person on this browser. */
  person: string;
  /** The chat on screen, if any. */
  currentId: string | null;
  /** True while the Metis stream (`/dot`) is on screen: its notices clear as read. */
  onDot?: boolean;
  onOpenChat: (id: string) => void;
  onOpenDot?: () => void;
}

export const useNotices = ({ person, currentId, onDot, onOpenChat, onOpenDot }: INoticesOptions) => {
  setNoticesPerson(person);
  const notices = useNoticeList();
  // The person's notices, reads and switches live in a database: the cache above follows it.
  const machine = useStore(activeMachineStore);
  useEffect(() => {
    if (!machine) return;
    return startNoticesSync({
      base: runtimePath(platformPath('/notifications'), machine),
      person,
      onArrive: pingArrived,
    });
  }, [machine, person]);
  const convs = useConversationList(null);
  /** Each chat's event at the last look; absent: not looked at yet, so what it stands at is not news. */
  const seen = useRef(new Map<string, string | null>());
  /** Since when each notice's chat stands at another event (settledDrops). */
  const leaving = useRef(new Map<string, number>());
  const settleTimer = useRef(0);
  useEffect(() => () => window.clearTimeout(settleTimer.current), []);
  const current = useRef(currentId);
  useEffect(() => setLookingAt(currentId), [currentId]);
  const open = useRef(onOpenChat);
  const openDot = useRef(onOpenDot);
  // Before the effects below, which read them.
  useEffect(() => {
    current.current = currentId;
    open.current = onOpenChat;
    openDot.current = onOpenDot;
  });

  useEffect(() => unlockSound(), []);

  useEffect(() => {
    if (!convs) return;
    const settings = notifySnapshot();
    const visible = pageVisible();
    const nativeNotifies = nativeShellNow()?.has('notify.show.v2') === true;
    const showInSystem = settings.system && (nativeNotifies || !visible);
    const now = new Map<string, string | null>();
    const fresh: INotice[] = [];
    const systemNotices: INotice[] = [];
    let sound: TNoticeSound | null = null;
    for (const conv of convs) {
      // The list the browser kept is not what happened: only the machine's own snapshot and what follows it are.
      if (!convsLoadedStore.has(conv.machineId)) continue;
      const event = noticeEventOf(conv, true);
      const before = seen.current.get(conv.id);
      now.set(conv.id, event?.key ?? null);
      seen.current.set(conv.id, event?.key ?? null);
      if (before === undefined || !event || event.key === before) continue;
      if (!settings.kinds[event.kind]) continue;
      const inSight = conv.id === current.current && visible;
      // The app checks its native window's focus even when CEF still reports the document as visible.
      if (inSight && !showInSystem) continue;
      if (noticesSnapshot().some((n) => n.key === event.key)) continue;
      const notice = {
        key: event.key,
        chatId: conv.id,
        kind: event.kind,
        icon: event.icon,
        title: conv.title || t('next.notifications.untitled'),
        text: event.text,
        at: Date.now(),
      };
      if (showInSystem) systemNotices.push(notice);
      if (!inSight) {
        sound = louder(sound, soundOf(event.kind, conv));
        fresh.push(notice);
      }
    }
    const settle = () => {
      const drop = settledDrops(leaving.current, noticesSnapshot(), now, Date.now());
      if (drop.size > 0) dropNotices((n) => drop.has(n.key));
      window.clearTimeout(settleTimer.current);
      if (leaving.current.size > 0) settleTimer.current = window.setTimeout(settle, DROP_SETTLE_MS);
    };
    settle();
    fresh.forEach(pushNotice);
    const last = fresh.at(-1);
    if (last && visible && soundOn(settings, sound) && firstToPing(last.key)) playSound(sound);
    for (const notice of systemNotices)
      void showSystem({
        key: notice.key,
        title: notice.title,
        text: notice.text,
        url: hubChatAddress(routePath({ kind: ROUTE.chat, id: notice.chatId }), notice.chatId),
        chat: notice.chatId,
        onClick: () => open.current(notice.chatId),
      });
  }, [convs]);

  // The chat in front of the person is read: its notices go, now and whenever the page comes back to the front.
  useEffect(() => {
    if (!currentId) return;
    const clear = () => {
      if (pageVisible()) clearChatNotices(currentId);
    };
    clear();
    window.addEventListener('focus', clear);
    document.addEventListener('visibilitychange', clear);
    return () => {
      window.removeEventListener('focus', clear);
      document.removeEventListener('visibilitychange', clear);
    };
  }, [currentId, notices]);

  // Metis in front of the person is read: its notices clear as well.
  useEffect(() => {
    if (!onDot) return;
    const clear = () => {
      if (pageVisible()) clearLinkNotices('/dot');
    };
    clear();
    window.addEventListener('focus', clear);
    document.addEventListener('visibilitychange', clear);
    return () => {
      window.removeEventListener('focus', clear);
      document.removeEventListener('visibilitychange', clear);
    };
  }, [onDot, notices]);

  // A click on a push of the runtime (the service worker tells the page) opens its chat here.
  useEffect(() => {
    const onOpen = (event: Event) => {
      const id = (event as CustomEvent<unknown>).detail;
      if (typeof id === 'string' && id.startsWith('tab-')) open.current(id);
    };
    window.addEventListener(OPEN_CONVERSATION_EVENT, onOpen);
    return () => window.removeEventListener(OPEN_CONVERSATION_EVENT, onOpen);
  }, []);

  // A click on a notification the desktop shell showed: the shell brought the window forward, the page opens what it
  // was about.
  useEffect(() => {
    let stop = () => {};
    let gone = false;
    void nativeShell().then((native) => {
      if (gone || !native?.has('notify.open')) return;
      stop = native.on('notify.open', (click) =>
        openClicked(click, open.current, (url) => {
          if (url === '/dot' && openDot.current) openDot.current();
          else window.location.assign(url);
        }),
      );
    });
    return () => {
      gone = true;
      stop();
    };
  }, []);

  const onOpen = useCallback((notice: INotice) => {
    if (notice.chatId === '') {
      dismissNotice(notice.key);
      if (notice.link === '/dot' && openDot.current) openDot.current();
      else if (notice.link) window.location.assign(notice.link);
      return;
    }
    clearChatNotices(notice.chatId);
    if (notice.chatId === SAMPLE_CHAT) return;
    open.current(notice.chatId);
  }, []);

  return { notices, onOpen, onDismiss: dismissNotice, onDismissAll: dismissAllNotices };
};
