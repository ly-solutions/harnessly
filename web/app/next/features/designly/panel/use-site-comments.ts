// The people's threads on a design's boards, one store for the list in «Макет → Комментарии» and the pins on
// the page: read on open and every few seconds while the page is seen, changed in place by what each write answered.
// A comment that calls @harnessly is handed on to the agent of the chat the board is open beside.
import { createContext, use, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { MachineId } from '@/next/protocol/v2';
import {
  addSiteComment,
  readSiteComments,
  reactSiteComment,
  resolveGuestSiteComment,
  resolveSiteComment,
  tellAgent,
  threadsOf,
  type ICommentDraft,
  type ISiteComment,
  type IThread,
} from '@/next/features/designly/panel/api';
import type { IGuestCommentOwned } from '@/next/features/designly/access/api';
import { useGuestComments } from '@/next/features/designly/deck/guest-comments';
import { DECK_GUEST_PREFIX } from '@/next/features/designly/deck/types';
import { toast } from '@/next/features/designly/sdk/toast';
import { plural, t } from '@/next/i18n';

/** How often a place that cannot wait for a change is asked again, ms. */
const POLL_MS = 4000;
/** A read that took this long was waited on by the runtime: the next one goes at once. */
const WAITED_MS = 1500;

/** `@harnessly` in a comment calls the agent of the chat. */
export const AGENT_MENTION = /(^|\s)@harnessly\b/i;

/** Whether a comment may call the agent at all. Off by default: which agent should answer a comment (the chat beside
 *  the board, the one that made it, nobody's when it is opened alone) is not settled, and a call that reaches nobody
 *  says nothing. The code stays; true brings @harnessly back to the list and the hint. */
export const AGENT_IN_COMMENTS = false;

export interface ISiteComments {
  threads: IThread[];
  /** The threads of one board, the open ones and the resolved ones. */
  boardThreads: (board: string) => IThread[];
  /** The thread shown in its card; null for none. */
  open: string | null;
  setOpen: (id: string | null) => void;
  add: (draft: Omit<ICommentDraft, 'parent' | 'agent'>) => Promise<ISiteComment | null>;
  reply: (thread: string, text: string, mentions: ICommentDraft['mentions']) => Promise<boolean>;
  resolve: (thread: string, resolved: boolean) => void;
  react: (comment: string, emoji: string) => void;
  /** Comment mode: a click on the page starts a comment. */
  placing: boolean;
  setPlacing: (on: boolean) => void;
  /** The pins are shown over the board (each person's choice, kept in the browser). */
  shown: boolean;
  setShown: (on: boolean) => void;
}

const SHOWN_KEY = 'hx-comments-shown';

const readShown = () => {
  try {
    return window.localStorage.getItem(SHOWN_KEY) !== '0';
  } catch {
    return true;
  }
};

/** A toast for the comments a read brought that this page did not write: the newest one, and how many more. */
const tellNew = (fresh: ISiteComment[]) => {
  const last = fresh.at(-1);
  if (!last) return;
  const who = last.byAgent ? 'harnessly' : last.by.name || last.by.email || t('next.ds.comments.someone');
  const more = fresh.length - 1;
  toast(t(last.parent ? 'next.ds.comments.newReply' : 'next.ds.comments.newFrom', { name: who }), {
    description: (more > 0 ? plural(more, 'next.ds.comments.andMore') + ' · ' : '') + last.text.slice(0, 140),
  });
};

export const SiteCommentsContext = createContext<ISiteComments | null>(null);
export const useSiteCommentsContext = () => use(SiteCommentsContext);

const FALLBACK_BOARD_W = 1440;
const FALLBACK_SLIDE_H = 1080;

/** A guest comment from the gateway as a board thread root so sites and decks show its pin, block outline and label. */
export const guestToSiteComment = (g: IGuestCommentOwned, resolved: boolean): ISiteComment => {
  const rect = g.rect ?? null;
  const x =
    g.x !== null
      ? g.x * 100
      : rect !== null
        ? Math.min(100, Math.max(0, ((rect.x + rect.width) / FALLBACK_BOARD_W) * 100))
        : 50;
  const y = rect !== null ? Math.max(0, rect.y) : g.y !== null ? g.y * FALLBACK_SLIDE_H : 0;
  return {
    id: `${DECK_GUEST_PREFIX}${g.id}`,
    board: g.board,
    parent: '',
    x,
    y,
    block: g.selector ?? '',
    label: g.label || g.tag || '',
    text: g.text,
    by: { name: g.name || t('next.deck.comments.guest'), email: '' },
    byAgent: false,
    guest: true,
    at: g.at,
    resolved,
    mentions: [],
    agent: false,
    reactions: [],
    drawing: null,
  };
};

export const useSiteComments = (
  machine: MachineId,
  project: string,
  /** The chat the board is open beside: a comment that calls @harnessly goes to its agent. */
  chat: string | null,
  /** Card key for a project shared from another space. */
  card?: string,
): ISiteComments => {
  const [comments, setComments] = useState<ISiteComment[]>([]);
  const [guestResolved, setGuestResolved] = useState<readonly string[]>([]);
  const guests = useGuestComments(project, true, card);
  const [open, setOpen] = useState<string | null>(null);
  const [placing, setPlacing] = useState(false);
  const [shown, setShownNow] = useState(readShown);
  const setShown = useCallback((on: boolean) => {
    setShownNow(on);
    try {
      window.localStorage.setItem(SHOWN_KEY, on ? '1' : '0');
    } catch {
      // A browser that keeps nothing keeps the choice for this page.
    }
  }, []);
  const [tick, setTick] = useState(0);
  // The comments already seen on this page: one that a read brings and nobody here wrote (a teammate's, the agent's) is
  // told in a toast, wherever the person is on the design — before, it only appeared in the list and as a pin on its
  // own board, and someone editing another board never learned of it. null until the first read.
  const known = useRef<Set<string> | null>(null);
  useEffect(() => {
    const now = new AbortController();
    known.current = null;
    let sig = '';
    let timer = 0;
    let busy = false;
    // A read names the list it has, and the runtime answers when it changes: a teammate's comment shows in a
    // moment. A place that answers at once all the same (the hub's copy, a runtime of before) is asked every few
    // seconds; a page out of sight asks nothing until it is seen again.
    const read = async () => {
      window.clearTimeout(timer);
      if (now.signal.aborted) return;
      if (document.hidden || busy) return;
      busy = true;
      const started = Date.now();
      let again = POLL_MS;
      try {
        const got = await readSiteComments(machine, project, {
          signal: now.signal,
          card,
          since: sig || undefined,
        });
        if (now.signal.aborted) return;
        const seen = known.current;
        if (seen !== null) tellNew(got.list.filter((c) => !seen.has(c.id)));
        known.current = new Set(got.list.map((c) => c.id));
        setComments(got.list);
        if (got.guestResolved) setGuestResolved(got.guestResolved);
        const waited = got.sig !== '' && (got.sig !== sig || Date.now() - started > WAITED_MS);
        sig = got.sig;
        if (waited) again = 0;
      } catch {
        if (now.signal.aborted) return;
        sig = '';
      } finally {
        busy = false;
      }
      timer = window.setTimeout(() => void read(), again);
    };
    const onSeen = () => {
      if (!document.hidden) void read();
    };
    void read();
    document.addEventListener('visibilitychange', onSeen);
    return () => {
      now.abort();
      window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', onSeen);
    };
  }, [machine, project, card, tick]);
  const allComments = useMemo(() => {
    if (!guests || guests.length === 0) return comments;
    const done = new Set(guestResolved);
    return [
      ...comments,
      ...guests.map((g) => guestToSiteComment(g, done.has(`${DECK_GUEST_PREFIX}${g.id}`))),
    ];
  }, [comments, guests, guestResolved]);
  // The thread the address names (`?comment=`, a mention in the bell) opens once the threads are read.
  const asked = useRef(new URLSearchParams(window.location.search).get('comment'));
  useEffect(() => {
    if (asked.current && allComments.some((c) => c.id === asked.current)) {
      setOpen(asked.current);
      setShownNow(true);
      asked.current = null;
    }
  }, [allComments]);

  const put = useCallback((c: ISiteComment) => {
    known.current?.add(c.id);
    setComments((list) => {
      const at = list.findIndex((x) => x.id === c.id);
      if (at < 0) return [...list, c];
      const next = list.slice();
      next[at] = c;
      return next;
    });
  }, []);
  const failed = (e: unknown) =>
    toast(t('next.ds.comments.failed'), {
      tone: 'error',
      description: e instanceof Error ? e.message : undefined,
    });
  const handOn = useCallback(
    (c: ISiteComment) => {
      if (!c.agent || chat === null) return;
      tellAgent(machine, project, c.id, chat).then(
        (queued) => toast(t(queued ? 'next.ds.comments.toAgentQueued' : 'next.ds.comments.toAgent')),
        (e: unknown) => failed(e),
      );
    },
    [machine, project, chat],
  );

  const threads = useMemo(() => threadsOf(allComments), [allComments]);
  return {
    threads,
    boardThreads: (board) => threads.filter((th) => th.root.board === board),
    open,
    setOpen,
    placing,
    setPlacing,
    shown,
    setShown,
    add: async (draft) => {
      try {
        const c = await addSiteComment(
          machine,
          project,
          {
            ...draft,
            parent: '',
            agent: AGENT_IN_COMMENTS && AGENT_MENTION.test(draft.text),
          },
          card,
        );
        put(c);
        handOn(c);
        return c;
      } catch (e) {
        failed(e);
        return null;
      }
    },
    reply: async (thread, text, mentions) => {
      try {
        const c = await addSiteComment(
          machine,
          project,
          {
            board: '',
            x: 0,
            y: 0,
            block: '',
            label: '',
            text,
            parent: thread,
            mentions,
            agent: AGENT_IN_COMMENTS && AGENT_MENTION.test(text),
          },
          card,
        );
        put(c);
        handOn(c);
        return true;
      } catch (e) {
        failed(e);
        return false;
      }
    },
    resolve: (thread, resolved) => {
      if (thread.startsWith(DECK_GUEST_PREFIX)) {
        resolveGuestSiteComment(machine, project, thread, resolved, card).then(
          (done) =>
            setGuestResolved((was) => {
              const next = was.filter((id) => id !== thread);
              return done ? [...next, thread] : next;
            }),
          (e: unknown) => {
            failed(e);
            setTick((n) => n + 1);
          },
        );
        return;
      }
      resolveSiteComment(machine, project, thread, resolved, card).then(put, (e: unknown) => {
        failed(e);
        setTick((n) => n + 1);
      });
    },
    react: (comment, emoji) => {
      reactSiteComment(machine, project, comment, emoji, card).then(put, failed);
    },
  };
};
