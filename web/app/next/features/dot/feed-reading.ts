import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react';
import { markDotRead, type IDotReadCursor, type IDotState } from './api';

const READ_DEBOUNCE_MS = 450;

const isAfter = (message: IDotReadCursor, cursor?: IDotReadCursor) =>
  !cursor ||
  message.createdAt > cursor.createdAt ||
  (message.createdAt === cursor.createdAt && message.id > cursor.id);

export function useDotFeedReading(state: IDotState | null, messages: IDotReadCursor[], covered: boolean) {
  const feed = useRef<HTMLDivElement>(null);
  const divider = useRef<HTMLDivElement>(null);
  const endPad = useRef<HTMLDivElement>(null);
  const jumpOnSend = useRef(false);
  const atBottom = useRef(false);
  const lastMessages = useRef<IDotState['messages']>(undefined);
  const pending = useRef<IDotReadCursor>(undefined);
  const [initialUnread, setInitialUnread] = useState<{ id: string; count: number } | null>();
  const [seen, setSeen] = useState<IDotReadCursor>();
  const [below, setBelow] = useState({ canScroll: false, count: 0 });
  const serverCursor = state?.readThrough;
  const cursor = seen && isAfter(seen, serverCursor) ? seen : serverCursor;
  const unread = messages.filter((message) => isAfter(message, cursor));
  const firstOnOpen = initialUnread === undefined ? unread[0]?.id : undefined;
  const dividerID = initialUnread?.id ?? firstOnOpen;
  const unreadAfterWindow = state?.unreadAfterWindow ?? 0;
  const dividerCount = initialUnread?.count ?? unread.length + unreadAfterWindow;

  // Commit the initial position against the already-rendered divider before paint.
  useLayoutEffect(() => {
    const node = feed.current;
    if (!node || !state) return;
    const messagesChanged = lastMessages.current !== state.messages;
    lastMessages.current = state.messages;
    if (initialUnread === undefined) {
      if (firstOnOpen && divider.current) {
        const top =
          node.scrollTop + divider.current.getBoundingClientRect().top - node.getBoundingClientRect().top;
        if (endPad.current) {
          const extra = Math.max(0, Math.ceil(top + node.clientHeight - node.scrollHeight));
          endPad.current.style.height = `${extra}px`;
        }
        node.scrollTop = top;
        setInitialUnread({ id: firstOnOpen, count: dividerCount });
      } else {
        node.scrollTop = node.scrollHeight;
        setInitialUnread(null);
      }
    } else if (jumpOnSend.current || (messagesChanged && atBottom.current)) {
      jumpOnSend.current = false;
      if (endPad.current) endPad.current.style.height = '';
      node.scrollTop = node.scrollHeight;
    }
  }, [state, firstOnOpen, dividerCount, initialUnread]);

  const updateBelow = () => {
    const node = feed.current;
    if (!node) return;
    const bottom = node.getBoundingClientRect().top + node.clientHeight;
    const hasPad = !!endPad.current?.offsetHeight;
    const canScroll =
      node.scrollHeight - (endPad.current?.offsetHeight ?? 0) - node.clientHeight - node.scrollTop > 1;
    atBottom.current = !canScroll && !hasPad && !unreadAfterWindow;
    const count =
      unreadAfterWindow +
      (canScroll
        ? unread.filter(({ id }) => {
            const row = document.getElementById(`dot-message-${id}`);
            return row && row.getBoundingClientRect().top >= bottom;
          }).length
        : 0);
    const hasMore = canScroll || unreadAfterWindow > 0;
    setBelow((previous) =>
      previous.canScroll === hasMore && previous.count === count ? previous : { canScroll: hasMore, count },
    );
  };

  const updateAfterResize = useEffectEvent(updateBelow);
  useLayoutEffect(() => {
    updateBelow();
  });
  useLayoutEffect(() => {
    if (typeof ResizeObserver === 'undefined' || !feed.current) return;
    const observer = new ResizeObserver(() => updateAfterResize());
    observer.observe(feed.current);
    const stream = feed.current.firstElementChild;
    if (stream) observer.observe(stream);
    return () => observer.disconnect();
  }, []);

  // Polling replaces the message objects. The observer only needs to reconnect
  // when the rows themselves change or an overlay covers the feed.
  const rowIDs = JSON.stringify(messages.map(({ id, createdAt }) => [id, createdAt]));
  const messageByID = useRef(new Map<string, IDotReadCursor>());
  const currentCursor = useRef(cursor);
  useLayoutEffect(() => {
    messageByID.current = new Map(messages.map((message) => [message.id, message]));
    currentCursor.current = cursor;
  });

  useEffect(() => {
    let timer: number | undefined;
    let active = true;
    const flush = () => {
      window.clearTimeout(timer);
      timer = undefined;
      const next = pending.current;
      if (!next) return;
      pending.current = undefined;
      void markDotRead(next.id, next.createdAt).catch(() => {
        if (active && isAfter(next, pending.current)) {
          pending.current = next;
          timer = window.setTimeout(flush, 2_000);
        }
      });
    };
    const markVisible = (message: IDotReadCursor) => {
      if (!isAfter(message, currentCursor.current)) return;
      currentCursor.current = message;
      setSeen(message);
      pending.current = message;
      window.clearTimeout(timer);
      timer = window.setTimeout(flush, READ_DEBOUNCE_MS);
    };
    const node = feed.current;
    if (!node || covered || typeof IntersectionObserver === 'undefined') return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (!active || document.hidden) return;
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const id = (entry.target as HTMLElement).dataset.dotReadId;
          const message = id && messageByID.current.get(id);
          if (message) markVisible(message);
        }
      },
      { root: node, rootMargin: '-1px 0px' },
    );
    const observe = () => {
      observer.disconnect();
      if (document.hidden) {
        flush();
        return;
      }
      node.querySelectorAll('[data-dot-read-id]').forEach((row) => observer.observe(row));
    };
    observe();
    document.addEventListener('visibilitychange', observe);
    window.addEventListener('pagehide', flush);
    return () => {
      active = false;
      observer.disconnect();
      document.removeEventListener('visibilitychange', observe);
      window.removeEventListener('pagehide', flush);
      flush();
    };
  }, [rowIDs, covered]);

  const jumpToBottom = () => {
    if (endPad.current) endPad.current.style.height = '';
    if (feed.current) feed.current.scrollTop = feed.current.scrollHeight;
  };

  return { feed, divider, endPad, dividerID, dividerCount, below, updateBelow, jumpToBottom, jumpOnSend };
}
