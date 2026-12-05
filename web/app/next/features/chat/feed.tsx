// The conversation: the feed of turns over the dock (questions, queue, composer). It opens at the bottom and stays
// there while the person reads the bottom, even as a turn grows or the dock above the field does (the design's
// --dock-pad); scrolled away it shows «To new». Older turns load when the top comes near, and the turn the person
// looks at stays where it was. Long feeds draw only the turns around the viewport (feed-window.ts).
import { KEY_SCOPE } from '@/next/features/keys/commands';
import { useKeys } from '@/next/features/keys/use-keys';
import {
  memo,
  startTransition,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
  type TouchEvent,
  type WheelEvent,
} from 'react';
import {
  coversWindow,
  ESTIMATED_TURN_PX,
  feedWindow,
  OVERSCAN,
  VIRTUAL_FROM,
  type IFeedWindow,
} from '@/next/features/chat/feed-window';
import { shortModelName } from '@/next/features/composer/agents';
import { RefContext, type IRefContext } from '@/next/features/chat/ref-chip';
import { docPathsOf } from '@/next/features/chat/refs';
import {
  OutputsContext,
  SHOWN_BY_DEFAULT,
  type IOutputsContext,
  type TShownKinds,
} from '@/next/features/chat/outputs';
import type { TurnOutput } from '@/next/features/chat/types';
import MrDone, { chatMrs, type IDoneMr } from '@/next/features/chat/mr-done';
import NowBlock from '@/next/features/chat/now';
import WaitingLine from '@/next/features/chat/waiting';
import FeedMenu from '@/next/features/chat/feed-menu';
import TurnView, { openByDefault, type ITurnHandlers } from '@/next/features/chat/turn';
import type { FeedDensity, FeedItem, Ms, RefInfo, RefKind } from '@/next/features/chat/types';
import AutoLine from '@/next/features/chat/auto-line';
import ClearedLine from '@/next/features/chat/cleared-line';
import ModelSwitchRow from '@/next/features/chat/model-switch';
import OriginRow from '@/next/features/chat/origin-row';
import PeerNotes from '@/next/features/chat/peer-note';
import { RewindablePrompt, RewoundRow } from '@/next/features/chat/rewind';
import SystemNote, { TerminalStopNote } from '@/next/features/chat/system-note';
import GoalNote from '@/next/features/chat/goal-note';
import UserMessage from '@/next/features/chat/user-message';
import type { BackgroundTask, MachineId } from '@/next/protocol/v2';
import {
  boxOf,
  claimOrigin,
  flyCopy,
  hasOrigin,
  retargetFlights,
  sentByHand,
  slideFrom,
} from '@/next/ui/flight';
import Icon from '@/next/ui/icon';
import { useContextMenu } from '@/next/ui/context-menu';
import LoadFailed, { LOAD_FAILED_SIZE } from '@/next/ui/load-failed';
import { CatchingUp, FeedLoading, FeedStart, OlderLoading } from '@/next/features/chat/feed-status';
import { t } from '@/next/i18n';
import { toast } from '@/next/ui/toast';
import useFeedAnchor from '@/next/features/chat/use-feed-anchor';
import {
  AT_BOTTOM,
  PLACE,
  placeAmong,
  placeOf,
  rememberPlace,
  scrollToPlace,
  type IRowBox,
  type TFeedPlace,
} from '@/next/features/chat/feed-place';
import '@/next/styles/ui.css';
import '@/next/styles/chat.css';
import { countRender } from '@/next/core/perf-journal';

/** Within this many px of the bottom the person reads the bottom. */
const BOTTOM_SLACK_PX = 32;
/** A finished answer taller than the feed's visible part stands this far under its top edge, to be read from there. */
const ANSWER_GAP_PX = 16;
/** Keys that move the feed up: the reader leaves the bottom with them before the scroll event says so. */
const UP_KEYS: ReadonlySet<string> = new Set(['ArrowUp', 'PageUp', 'Home']);
/** Older turns start loading this far from the top, so they are there before the person reaches it. */
const OLDER_AHEAD_PX = 800;
/** A turn that grows at the bottom by less than this just follows; by more, the feed slides to its new place. */
const SLIDE_MIN_PX = 6;
/** How many of the last items may be new at once (a message, its turn, the live line). */
const NEW_TAIL = 4;
/** The turn a search result pointed at shows itself this long (hx-reveal in chat.css). */
const REVEAL_MS = 1800;
/** Turns drawn around the one revealed, when a long feed draws only a window. */
const REVEAL_AROUND = 3;
/** Pages of older turns asked at most to reach the row the reader left the chat at. */
const PLACE_PAGES = 20;

type TRowPlace = Extract<TFeedPlace, { k: typeof PLACE.at }>;

/** The drawn rows from the top, measured one by one as they are read: the place is found without measuring the rest. */
function* rowBoxes(scroller: HTMLElement): Generator<IRowBox> {
  for (const row of scroller.querySelectorAll<HTMLElement>('.hx-turnwrap[data-key]')) {
    const box = row.getBoundingClientRect();
    yield { key: row.dataset.key ?? '', top: box.top, bottom: box.bottom };
  }
}

/** Measured heights of drawn turns, by key: what the spacers of a windowed feed are made of. */
class HeightCache {
  private heights = new Map<string, number>();
  get(key: string): number | undefined {
    return this.heights.get(key);
  }
  set(key: string, height: number): boolean {
    if (this.heights.get(key) === height) return false;
    this.heights.set(key, height);
    return true;
  }
  view(): ReadonlyMap<string, number> {
    return this.heights;
  }
}

type THandlers = Omit<ITurnHandlers, 'onToggle'>;

export interface IFeedProps extends THandlers {
  /** The turns and outgoing messages, oldest first; null while the conversation loads. */
  items: FeedItem[] | null;
  /** The chat's machine: the link cards read their live title and state from it. */
  machine?: MachineId;
  /** «Скопировать ссылку на чат» of the feed's menu. */
  onCopyChatLink?: () => void;
  /** «Перезагрузить чат» of the feed's menu: the chat asked from its machine anew. */
  onReloadChat?: () => void;
  /** The first load failed: the feed says so and offers to try again. */
  failed?: boolean;
  /** Why it did not load, in words. */
  failedReason?: string | null;
  /** The heading of a feed that could not come; «could not load» by default. */
  failedTitle?: string;
  onRetryLoad?: () => void;
  hasOlder: boolean;
  loadingOlder: boolean;
  /**
   * The feed on screen is a copy (the browser's, from before a reload) that the runtime has not brought up to date
   * yet: newer turns may still come. A thin bar over the feed says so until it has.
   */
  catchingUp?: boolean;
  /** The last page of older turns did not come: the top says why and offers to try again, nothing asks it by scroll. */
  olderFailed?: string | null;
  onLoadOlder: () => void;
  /**
   * The chat whose place the feed keeps: going to another chat and back opens the feed where the reader left it (the
   * bottom when they were there). None: the feed opens at the bottom.
   */
  placeKey?: string;
  /**
   * A message a search result points at: the feed brings its turn into view (loading older turns until it is there)
   * and shows it for a moment, then says it is served. A turn that is not in the chat any more is given up on.
   */
  reveal?: { turnId: string | null; entryId: string; nonce: number } | null;
  onRevealed?: (nonce: number) => void;
  density: FeedDensity;
  offline: boolean;
  /** Turns and messages newer than this come in with an animation; history that loads does not. */
  enterAfter: Ms;
  machineName: string;
  /** Since when the agent works, by its state; null when it does not. Shown at the bottom while no live turn is. */
  workingSince?: Ms | null;
  /** The agent is done talking and waits for this many background agents; a tap shows them. Shown in place of the timer. */
  waiting?: { agents: readonly BackgroundTask[]; onOpen: () => void } | null;
  /** The chat's terminal was ended and nothing runs it since: what the quiet line at the bottom says. */
  terminalStop?: string | null;
  /** The chat's goal was reached: the divider after the last turn says what it was and can resume it. */
  goalReached?: { text: string; onContinue: () => Promise<unknown> } | null;
  /** The card of a chat held on its usage limit, under the last turn; draws nothing when the chat is not held. */
  limit?: ReactNode;
  /** A terminal provider failure which waits for a person's target choice. */
  terminalFailure?: ReactNode;
  refs?: Readonly<Record<string, RefInfo>>;
  /** A model's id as people say it, for the lines of changed models. */
  modelLabel?: (id: string) => string;
  onOpenRef?: (kind: RefKind, label: string, href: string | null) => void;
  /** A plain file of a turn, in the right pane. */
  onOpenFile?: (path: string) => void;
  /** A thing a turn made (a page, a design, a document, a merge request, a stand), in the right pane. */
  onOpenOutput?: (output: TurnOutput) => void;
  /** A merge request of the chat in the «Ревью кода» app (the block under a finished task). */
  onReviewMr?: (url: string) => void;
  /** The merge requests the chat's subchats and subagents opened: the block under a finished task lists them too. */
  inheritedMrs?: readonly IDoneMr[];
  /** A document file of a turn, shared (the dialog is the host's). */
  onShareFile?: (path: string) => void;
  /** Which kinds of what a turn made get a card (Settings); everything but the plain files when not given. */
  shown?: TShownKinds;
  /** Where a file the agent handed over is saved from. */
  downloadUrl?: (path: string, output?: TurnOutput) => string;
  /** Where the browser shows a file the agent handed over in a tab of its own. */
  viewUrl?: (path: string, output?: TurnOutput) => string;
  /** The chat the chips ask where a merge request opens; without it they ask nothing. */
  /** What stands over the bottom of the feed: questions, queue, composer. */
  dock?: ReactNode;
  /** What stands before the first turn, scrolling with them: the thing a chat is about, when a host shows it there. */
  lead?: ReactNode;
}

/**
 * A turn that one of the person's messages started keeps that message's row: the bubble that went out becomes the
 * turn's prompt in place, with no row leaving and another coming in.
 */
/** A turn the agent is in now: live in the feed, and not over by the chat's state. */
const runs = (item: FeedItem): boolean =>
  item.kind === 'turn' && item.turn.status === 'live' && !item.settled;

const rowKey = (item: FeedItem): string =>
  item.kind === 'turn' && item.prompt?.clientId ? item.prompt.clientId : item.key;

/** The client id of the message a row shows: the bubble that went out is the turn's prompt later. */
const clientOf = (item: FeedItem): string | null => {
  if (item.kind === 'outgoing') return item.message.clientId;
  if (item.kind === 'turn') return item.prompt?.clientId ?? null;
  return null;
};

interface IRowProps {
  item: FeedItem;
  open: boolean;
  enter: boolean;
  offline: boolean;
  machineName: string;
  handlers: ITurnHandlers;
  modelLabel: (id: string) => string;
  measure: (element: HTMLDivElement | null) => void;
}

const Row = memo(({ item, open, enter, offline, machineName, handlers, modelLabel, measure }: IRowProps) => {
  const client = clientOf(item);
  // A bubble that flies in from the field or the queue brings itself; the row's own entrance would play over it. Fixed
  // when the row is made: the row does not play again when the message is confirmed.
  const [flies] = useState(() => enter && client !== null && hasOrigin(client));
  return (
    <div
      ref={measure}
      className="hx-turnwrap"
      data-key={item.key}
      data-client={client ?? undefined}
      data-enter={(enter && !flies) || undefined}
      data-flight={flies || undefined}
    >
      {item.kind === 'switch' && <ModelSwitchRow item={item} label={modelLabel} />}
      {item.kind === 'rewound' && <RewoundRow item={item} />}
      {item.kind === 'origin' && <OriginRow item={item} />}
      {/* The runtime went on by itself with this message: a quiet line, in place of the bubble when it wrote it. */}
      {(item.kind === 'turn' || item.kind === 'outgoing') && item.auto && (
        <AutoLine why={item.auto.why} pending={item.kind === 'outgoing'} />
      )}
      {(item.kind === 'turn' || item.kind === 'outgoing') && item.cleared && (
        <ClearedLine what={item.cleared} />
      )}
      {/* The bubble is the same element going out and as the turn's prompt: it settles in place. */}
      {/* One element type in both: React keeps the bubble's node when the message becomes the turn's prompt. */}
      {item.kind === 'outgoing'
        ? !item.auto?.own && (
            <RewindablePrompt turnId={item.key} text={item.message.text}>
              <UserMessage
                text={item.message.text}
                attachments={item.message.attachments}
                outgoing={item.message}
                offline={offline}
                onRetry={handlers.onRetryMessage}
                onResend={handlers.onResendMessage}
                onDelete={handlers.onDeleteMessage}
                onEdit={handlers.onEditMessage}
              />
            </RewindablePrompt>
          )
        : item.kind === 'turn' &&
          item.prompt &&
          !item.auto?.own && (
            <RewindablePrompt turnId={item.key} text={item.prompt.text}>
              <UserMessage
                text={item.prompt.text}
                attachments={item.prompt.attachments}
                outgoing={null}
                own={item.prompt.clientId !== null}
                offline={offline}
                onRetry={handlers.onRetryMessage}
                onResend={handlers.onResendMessage}
                onDelete={handlers.onDeleteMessage}
              />
            </RewindablePrompt>
          )}
      {item.kind === 'turn' && item.peer && <PeerNotes entry={item.peer} />}
      {item.kind === 'turn' && item.note && <SystemNote entry={item.note} />}
      {item.kind === 'turn' && (
        <TurnView item={item} open={open} machineName={machineName} handlers={handlers} />
      )}
    </div>
  );
});

/** Room for the turns a long feed does not draw; its height is geometry, set on the element like a gesture's. */
const Spacer = ({ px }: { px: number }) => (
  <div
    className="hx-feed__spacer"
    aria-hidden="true"
    ref={(element) => element?.style.setProperty('--hx-spacer', `${Math.round(px)}px`)}
  />
);

const startOf = (item: FeedItem): Ms => {
  if (item.kind === 'turn') return item.turn.startedAt;
  if (item.kind === 'switch' || item.kind === 'rewound' || item.kind === 'origin') return item.at;
  return item.message.createdAt;
};

const isNew = (item: FeedItem, after: Ms): boolean => startOf(item) > after;

/** The drawn range by keys, so turns that load above do not shift what is drawn; null: everything. */
interface IKeyWindow {
  startKey: string;
  /** null: up to the newest turn, so new turns join the drawn range. */
  endKey: string | null;
}

/**
 * The client ids of the last items that the feed has not seen before; it remembers them. The first call only learns:
 * what the feed opens with is not new.
 */
const freshClients = (items: FeedItem[] | null, seen: { current: Set<string> | null }): string[] => {
  const tail = (items ?? []).slice(-NEW_TAIL).flatMap((item) => clientOf(item) ?? []);
  if (seen.current === null) {
    seen.current = new Set(tail);
    return [];
  }
  const known = seen.current;
  const fresh = tail.filter((client) => !known.has(client));
  tail.forEach((client) => known.add(client));
  return fresh;
};

const Feed = (props: IFeedProps) => {
  countRender('feed');
  const {
    items,
    failed = false,
    failedReason = null,
    failedTitle,
    onRetryLoad,
    hasOlder,
    loadingOlder,
    catchingUp = false,
    density,
    offline,
    enterAfter,
    machineName,
    workingSince = null,
    waiting = null,
    terminalStop = null,
    goalReached = null,
    modelLabel = shortModelName,
  } = props;
  // ⌘⇧C (features/keys): the latest answer of the chat on screen, as its «Копировать» copies it.
  const lastTurn = (items ?? []).findLast((item) => item.kind === 'turn' && item.answer !== null);
  const lastAnswer = lastTurn?.kind === 'turn' ? (lastTurn.answer?.md ?? null) : null;
  useKeys(KEY_SCOPE.global, {
    'global.copyAnswer':
      lastAnswer === null
        ? undefined
        : () =>
            void navigator.clipboard.writeText(lastAnswer).then(
              () => toast(t('next.keys.copied')),
              () => toast(t('next.shellData.noClipboard'), { tone: 'error' }),
            ),
  });
  // A right click in the chat: our menu, not the browser's (a held finger selects text here).
  const feedMenu = useContextMenu({ hold: false });
  const scrollerRef = useRef<HTMLDivElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  const leadRef = useRef<HTMLDivElement>(null);
  const dockRef = useRef<HTMLDivElement>(null);
  const [heights] = useState(() => new HeightCache());
  const [toggled, setToggled] = useState<ReadonlySet<string>>(() => new Set());
  const [range, setRange] = useState<IKeyWindow | null>(null);
  const [away, setAway] = useState(false);
  /** How many rows the feed had when the reader left the bottom: more since, and «To new» says a message came. */
  const [awayRows, setAwayRows] = useState(0);
  // Room below a short turn lets its new prompt remain at the top even before any answer arrives.
  const promptSpace = useRef<HTMLDivElement>(null);
  const pinnedPrompt = useRef<string | null>(null);
  const atBottom = useRef(true);
  /** The finished answers the feed has stood at the start of (or found there when it opened): each one only once. */
  const answersSeen = useRef<Set<string> | null>(null);
  const lastScrollHeight = useRef(0);
  /** The scroll position the last scroll event saw: the reader leaves the bottom only by moving up from it. */
  const lastTop = useRef(0);
  /** The messages whose rows the feed has seen: one that is not here yet is new, and may fly in. */
  const seenClients = useRef<Set<string> | null>(null);
  const firstKey = useRef<string | null>(null);
  const latest = useRef(props);
  const frame = useRef(0);

  useLayoutEffect(() => {
    latest.current = props;
  });

  const keys = useMemo(() => (items ?? []).map((item) => item.key), [items]);
  const virtual = keys.length >= VIRTUAL_FROM;

  // The drawn slice: indices from the key range, spacers from the measured heights of what is not drawn.
  let win: Pick<IFeedWindow, 'start' | 'end' | 'top' | 'bottom'> = {
    start: 0,
    end: keys.length,
    top: 0,
    bottom: 0,
  };
  if (virtual && range) {
    const start = Math.max(0, keys.indexOf(range.startKey));
    const endIndex = range.endKey === null ? keys.length : keys.indexOf(range.endKey) + 1;
    const end = endIndex <= start ? keys.length : endIndex;
    const view = heights.view();
    let top = 0;
    for (let index = 0; index < start; index += 1) top += view.get(keys[index]) ?? ESTIMATED_TURN_PX;
    let bottom = 0;
    for (let index = end; index < keys.length; index += 1)
      bottom += view.get(keys[index]) ?? ESTIMATED_TURN_PX;
    win = { start, end, top, bottom };
  } else if (virtual) {
    win = { start: Math.max(0, keys.length - OVERSCAN * 2), end: keys.length, top: 0, bottom: 0 };
    const view = heights.view();
    for (let index = 0; index < win.start; index += 1) win.top += view.get(keys[index]) ?? ESTIMATED_TURN_PX;
  }

  const {
    note: noteAnchor,
    noteNow: noteAnchorNow,
    noteAt: noteAnchorAt,
    keep: keepAnchor,
  } = useFeedAnchor(scrollerRef, atBottom);

  const releasePrompt = useCallback(() => {
    pinnedPrompt.current = null;
    promptSpace.current?.style.removeProperty('height');
  }, []);

  const holdSentPrompt = useCallback(() => {
    const scroller = scrollerRef.current;
    const space = promptSpace.current;
    const client = pinnedPrompt.current;
    if (!scroller || !space || !client) return false;
    const bubble = scroller.querySelector<HTMLElement>(`[data-client="${CSS.escape(client)}"] .hx-msg-user`);
    if (!bubble) return false;
    const edge = scroller.getBoundingClientRect().top;
    const current = scroller.scrollTop;
    const target = current + bubble.getBoundingClientRect().top - edge - ANSWER_GAP_PX;
    const bottom =
      current +
      space.getBoundingClientRect().top -
      edge +
      (parseFloat(getComputedStyle(scroller).paddingBottom) || 0);
    const height = Math.max(0, Math.ceil(target + scroller.clientHeight - bottom));
    const pixels = height ? `${height}px` : '';
    if (space.style.height !== pixels) space.style.height = pixels;
    if (Math.abs(current - target) >= 1) scroller.scrollTop = target;
    lastTop.current = scroller.scrollTop;
    lastScrollHeight.current = scroller.scrollHeight;
    noteAnchorAt(bubble);
    return true;
  }, [noteAnchorAt]);

  /** The reader is not at the bottom any more: the feed holds still and «To new» shows. */
  const leaveBottom = useCallback(() => {
    if (!atBottom.current) return;
    atBottom.current = false;
    setAway(true);
    setAwayRows(latest.current.items?.length ?? 0);
  }, []);

  // The place the reader left this chat at, to go back to when the feed opens; null once it is reached or given up.
  // A search result that points at a message wins over it.
  const [leftAt] = useState<TRowPlace | null>(() => {
    if (!props.placeKey || props.reveal) return null;
    const place = placeOf(props.placeKey);
    return place.k === PLACE.at ? place : null;
  });
  const goingBack = useRef<TRowPlace | null>(leftAt);
  const placePages = useRef(0);
  const placeFrame = useRef(0);

  /** Notes where the reader stands, after the frame's layout: the bottom, or the row at the top edge. */
  const notePlace = useCallback(() => {
    if (!latest.current.placeKey || goingBack.current) return;
    cancelAnimationFrame(placeFrame.current);
    placeFrame.current = requestAnimationFrame(() => {
      const scroller = scrollerRef.current;
      const chat = latest.current.placeKey;
      if (!scroller || !chat || goingBack.current) return;
      if (atBottom.current) {
        rememberPlace(chat, AT_BOTTOM);
        return;
      }
      const place = placeAmong(rowBoxes(scroller), scroller.getBoundingClientRect().top);
      if (place) rememberPlace(chat, place);
    });
  }, []);

  // A message a search result pointed at: the turn it is in is drawn (the window moves to it) and brought into view;
  // the older turns are loaded until it is there.
  const { reveal = null, onRevealed, hasOlder: moreOlder, onLoadOlder: loadOlder } = props;
  const olderError = props.olderFailed ?? null;
  const [served, setServed] = useState<number | null>(null);
  const revealAt = reveal ? keys.indexOf(reveal.turnId ?? reveal.entryId) : -1;
  if (reveal && revealAt >= 0 && served !== reveal.nonce) {
    setServed(reveal.nonce);
    if (virtual)
      setRange({
        startKey: keys[Math.max(0, revealAt - REVEAL_AROUND)],
        endKey: keys[Math.min(keys.length - 1, revealAt + REVEAL_AROUND)],
      });
  }
  const revealTimer = useRef(0);
  useEffect(() => {
    if (!reveal || items === null || revealAt >= 0 || loadingOlder) return;
    if (moreOlder && olderError === null) loadOlder();
    else onRevealed?.(reveal.nonce);
  }, [reveal, items, revealAt, loadingOlder, moreOlder, olderError, loadOlder, onRevealed]);
  useLayoutEffect(() => {
    if (!reveal || served !== reveal.nonce || revealAt < 0) return;
    const scroller = scrollerRef.current;
    const row = scroller?.querySelector<HTMLElement>(`[data-key="${CSS.escape(keys[revealAt])}"]`);
    if (!scroller || !row) return;
    atBottom.current = false;
    row.scrollIntoView?.({ block: 'center' });
    row.setAttribute('data-reveal', 'true');
    window.clearTimeout(revealTimer.current);
    revealTimer.current = window.setTimeout(() => row.removeAttribute('data-reveal'), REVEAL_MS);
    onRevealed?.(reveal.nonce);
  }, [reveal, served, revealAt, keys, range, onRevealed]);
  useEffect(() => () => window.clearTimeout(revealTimer.current), []);

  /**
   * At the bottom the feed follows the turn. A finished answer taller than what the dock leaves visible is the result to
   * read: its start stands at the top edge instead, and the feed stops following (the reader goes on by hand). Returns
   * whether the feed stood at an answer's start.
   */
  const stick = useCallback((): boolean => {
    const scroller = scrollerRef.current;
    if (!scroller || !atBottom.current) return false;
    const answer = [...scroller.querySelectorAll<HTMLElement>('.hx-answer[data-final]')].at(-1);
    const key = answer?.closest<HTMLElement>('.hx-turnwrap')?.dataset.key;
    const seen = answersSeen.current;
    if (answer && key && seen && !seen.has(key)) {
      const pad = parseFloat(getComputedStyle(scroller).paddingBottom) || 0;
      const box = answer.getBoundingClientRect();
      if (box.height > scroller.clientHeight - pad - ANSWER_GAP_PX) {
        seen.add(key);
        scroller.scrollTop += box.top - scroller.getBoundingClientRect().top - ANSWER_GAP_PX;
        lastTop.current = scroller.scrollTop;
        leaveBottom();
        noteAnchorAt(answer);
        return true;
      }
    }
    scroller.scrollTop = scroller.scrollHeight;
    lastTop.current = scroller.scrollTop;
    return false;
  }, [leaveBottom, noteAnchorAt]);

  /** Re-reads which turns to draw for the scroll position; renders only when the viewport nears the drawn edge. */
  const rewindow = useCallback(() => {
    cancelAnimationFrame(frame.current);
    frame.current = requestAnimationFrame(() => {
      const scroller = scrollerRef.current;
      const list = (latest.current.items ?? []).map((item) => item.key);
      // On the way back to the reader's place the window is the place's, not the bottom's the feed opened at.
      if (!scroller || list.length < VIRTUAL_FROM || goingBack.current) return;
      const next = feedWindow(
        list,
        heights.view(),
        scroller.scrollTop,
        scroller.clientHeight,
        leadRef.current?.offsetHeight ?? 0,
      );
      const nextRange: IKeyWindow = {
        startKey: list[next.start],
        endKey: next.end >= list.length ? null : list[next.end - 1],
      };
      // A transition: the new turns render in slices between frames; they are RESERVE turns away from the viewport.
      startTransition(() =>
        setRange((current) => {
          if (current) {
            const start = list.indexOf(current.startKey);
            const end = current.endKey === null ? list.length : list.indexOf(current.endKey) + 1;
            if (start >= 0 && end > start && coversWindow(start, end, next, list.length)) return current;
          }
          return nextRange;
        }),
      );
    });
  }, [heights]);

  // Turns drawn for the first time above the viewport take their real height in place of the spacer's estimate; the
  // difference goes to the scroll position, so what the reader sees stays put (Safari has no scroll anchoring).
  useLayoutEffect(() => {
    const scroller = scrollerRef.current;
    if (!scroller || atBottom.current) return;
    const top = scroller.getBoundingClientRect().top;
    let delta = 0;
    for (const row of scroller.querySelectorAll<HTMLElement>('.hx-turnwrap')) {
      const key = row.dataset.key ?? '';
      if (heights.get(key) !== undefined) continue;
      const rect = row.getBoundingClientRect();
      if (rect.top >= top) break;
      heights.set(key, rect.height);
      delta += rect.height - ESTIMATED_TURN_PX;
    }
    if (Math.abs(delta) >= 1) scroller.scrollTop += delta;
    lastTop.current = scroller.scrollTop;
  }, [range, heights]);

  // One observer measures every drawn turn and the dock; a change keeps the bottom in view when it was. Made on first
  // use, outside render (refs are read in its callback).
  const observerRef = useRef<ResizeObserver | null>(null);
  const observe = useCallback(
    (element: Element): (() => void) => {
      if (typeof ResizeObserver === 'undefined') return () => {};
      // Not `??=`: the React Compiler does not take it yet, and the feed is the component it matters most for.
      if (!observerRef.current)
        observerRef.current = new ResizeObserver((entries) => {
          const scroller = scrollerRef.current;
          // A turn that was drawn and grew (the live line came, a step was added) moves what is under it at once; the
          // dock's own growth follows frame by frame and needs no help.
          let grew = false;
          for (const entry of entries) {
            const target = entry.target as HTMLElement;
            const height = entry.borderBoxSize?.[0]?.blockSize ?? target.offsetHeight;
            if (target === dockRef.current) {
              scroller?.style.setProperty('--dock-pad', `${Math.ceil(height) + 24}px`);
              continue;
            }
            const key = target.dataset.key;
            if (!key) continue;
            const before = heights.get(key);
            if (before !== undefined && height > before) grew = true;
            heights.set(key, height);
          }
          const wasBottom = atBottom.current;
          const from = lastScrollHeight.current;
          // At the bottom the feed follows; away from it the block the reader had at the top edge stays there.
          const held = holdSentPrompt();
          const pinned = !held && wasBottom ? stick() : false;
          if (!held && !wasBottom) keepAnchor();
          if (scroller) lastTop.current = scroller.scrollTop;
          // A copy on its way aims at where its bubble stands after this change, in this frame.
          retargetFlights();
          if (scroller) {
            const moved = scroller.scrollHeight - from;
            const inner = innerRef.current;
            if (
              inner &&
              grew &&
              wasBottom &&
              !pinned &&
              !held &&
              moved >= SLIDE_MIN_PX &&
              moved <= scroller.clientHeight
            )
              slideFrom(inner, moved);
            lastScrollHeight.current = scroller.scrollHeight;
          }
          // The place is not noted again here: a fold that animates has moved the layout again by the next frame, and a
          // place noted then would take the move for the reader's. The reader's scroll notes it (onScroll).
        });
      const observer = observerRef.current;
      observer.observe(element);
      return () => observer.unobserve(element);
    },
    [heights, stick, keepAnchor, holdSentPrompt],
  );

  useEffect(() => () => observerRef.current?.disconnect(), []);

  const measure = useCallback(
    (element: HTMLDivElement | null) => {
      if (!element) return;
      return observe(element);
    },
    [observe],
  );

  // The dock, and the whole thread: a card or a line under the turns (a limit, a goal, merge requests) changes the
  // height without a turn of its own.
  useLayoutEffect(() => {
    const dock = dockRef.current;
    const inner = innerRef.current;
    const off = [dock && observe(dock), inner && observe(inner)];
    return () => off.forEach((stop) => stop?.());
  }, [observe]);

  // Open at the bottom; turns that load above keep the one in view in place; new ones below keep the bottom.
  useLayoutEffect(() => {
    const scroller = scrollerRef.current;
    if (!scroller || items === null) return;
    const head = keys[0] ?? null;
    const opened = firstKey.current === null;
    const wasBottom = atBottom.current;
    const from = lastScrollHeight.current;
    let pinned = false;
    if (opened) {
      scroller.scrollTop = scroller.scrollHeight;
      lastTop.current = scroller.scrollTop;
      // The answers there when the chat opens were read before: the feed opens at the bottom, not at one of them.
      answersSeen.current = new Set(
        [...scroller.querySelectorAll<HTMLElement>('.hx-answer[data-final]')].flatMap((answer) => {
          const key = answer.closest<HTMLElement>('.hx-turnwrap')?.dataset.key;
          return key ? [key] : [];
        }),
      );
      rewindow();
    } else if (head !== firstKey.current && !wasBottom) {
      scroller.scrollTop += scroller.scrollHeight - lastScrollHeight.current;
      lastTop.current = scroller.scrollTop;
    } else if (wasBottom) {
      pinned = stick();
    } else {
      // Away from the bottom nothing that comes moves the feed: the block the reader has at the top edge stays.
      keepAnchor();
      lastTop.current = scroller.scrollTop;
    }
    firstKey.current = head;
    // The messages that came in just now: a bubble the person sent flies from the field (or from the queue's row it
    // left) to its place, and the feed slides up to it instead of jumping. History that loads does neither.
    const learning = seenClients.current === null;
    const fresh = freshClients(items, seenClients);
    const flying = learning ? [] : fresh.filter(hasOrigin);
    const inner = innerRef.current;
    const sent = fresh.findLast(sentByHand);
    if (sent && (wasBottom || pinnedPrompt.current)) {
      pinnedPrompt.current = sent;
      atBottom.current = false;
      setAway(false);
      if (!holdSentPrompt()) {
        requestAnimationFrame(() => {
          if (pinnedPrompt.current === sent) setRange(null);
        });
      }
      claimOrigin(sent);
    } else if (pinnedPrompt.current) {
      if (!items.some((item) => clientOf(item) === pinnedPrompt.current)) releasePrompt();
      else holdSentPrompt();
    } else if (!learning && wasBottom && !pinned) {
      const moved = scroller.scrollHeight - from;
      const rows = [...scroller.querySelectorAll<HTMLElement>('[data-client]')];
      const lands = flying.flatMap((client) => {
        const bubble = rows
          .find((row) => row.dataset.client === client)
          ?.querySelector<HTMLElement>('.hx-msg-user');
        const origin = claimOrigin(client);
        return bubble && origin ? [{ bubble, origin }] : [];
      });
      if (inner && moved >= SLIDE_MIN_PX && moved <= scroller.clientHeight) slideFrom(inner, moved);
      // The copy flies to where the bubble is drawn, read again while it flies: the feed slides, the field shrinks after
      // its text has left and the feed keeps its bottom, so the place moves under the copy and it lands on the bubble.
      for (const { bubble, origin } of lands) flyCopy(bubble, origin, () => boxOf(bubble));
    }
    lastScrollHeight.current = scroller.scrollHeight;
  }, [items, keys, range, stick, rewindow, keepAnchor, holdSentPrompt, releasePrompt]);

  // Back to where the reader left the chat: the row they had at the top edge stands there again, as far under it as it
  // was. The feed opened at the bottom above; when the row is not drawn yet the window moves to it first.
  useLayoutEffect(() => {
    const place = goingBack.current;
    const scroller = scrollerRef.current;
    if (!place || !scroller || items === null) return;
    const at = keys.indexOf(place.key);
    if (at < 0) return;
    if (virtual && (at < win.start || at >= win.end)) {
      setRange({
        startKey: keys[Math.max(0, at - REVEAL_AROUND)],
        endKey: keys[Math.min(keys.length - 1, at + REVEAL_AROUND)],
      });
      return;
    }
    const row = scroller.querySelector<HTMLElement>(`.hx-turnwrap[data-key="${CSS.escape(place.key)}"]`);
    if (!row) return;
    goingBack.current = null;
    atBottom.current = false;
    setAway(true);
    scroller.scrollTop += scrollToPlace(
      place,
      row.getBoundingClientRect().top,
      scroller.getBoundingClientRect().top,
    );
    lastTop.current = scroller.scrollTop;
    lastScrollHeight.current = scroller.scrollHeight;
    noteAnchor();
  }, [items, keys, range, virtual, win.start, win.end, noteAnchor]);

  // The row is older than the turns loaded: older pages come until it is there. A row that is not in the chat any more
  // (rewound, cut) is given up on, and the feed stays at the bottom.
  useEffect(() => {
    const place = goingBack.current;
    if (!place || items === null || keys.includes(place.key) || loadingOlder) return;
    if (moreOlder && olderError === null && placePages.current < PLACE_PAGES) {
      placePages.current += 1;
      loadOlder();
      return;
    }
    goingBack.current = null;
    notePlace();
  }, [items, keys, loadingOlder, moreOlder, olderError, loadOlder, notePlace]);

  // The first page holds only the newest turns: a feed that does not reach OLDER_AHEAD_PX above the viewport never
  // scrolls there, so older turns are asked without a scroll, page after page, until it does or there are none.
  const olderFailed = props.olderFailed ?? null;
  useEffect(() => {
    const scroller = scrollerRef.current;
    if (!scroller || items === null || !hasOlder || loadingOlder || olderFailed) return;
    if (scroller.scrollTop < OLDER_AHEAD_PX) latest.current.onLoadOlder();
  }, [items, hasOlder, loadingOlder, olderFailed]);

  const onScroll = useCallback(() => {
    const scroller = scrollerRef.current;
    if (!scroller) return;
    const top = scroller.scrollTop;
    const near = scroller.scrollHeight - top - scroller.clientHeight < BOTTOM_SLACK_PX;
    // The feed got shorter under the reader (a turn folded its work) and the browser pulled the position up with it:
    // that is not the reader moving.
    const clamped = scroller.scrollHeight < lastScrollHeight.current - 1;
    const up = top < lastTop.current - 1 && !clamped;
    const down = top > lastTop.current + 1;
    // The feed's own scrolls (to the bottom, back to the place) wrote their position: only another one is the reader's.
    const theirs = Math.abs(top - lastTop.current) > 1;
    lastTop.current = top;
    if (theirs && pinnedPrompt.current) {
      releasePrompt();
      setAway(!near);
      setAwayRows(latest.current.items?.length ?? 0);
    }
    if (atBottom.current && up) {
      // Only a move up leaves the bottom.
      leaveBottom();
    } else if (atBottom.current && !near) {
      // The event of a scroll the feed made to its bottom can come after the rows grew under it (a picture loaded, a
      // turn was drawn): it reads short of the bottom though the reader never moved.
      scroller.scrollTop = scroller.scrollHeight;
      lastTop.current = scroller.scrollTop;
    } else if (!atBottom.current && near && down) {
      // The reader came down to the bottom by hand: from here the feed follows again.
      atBottom.current = true;
      setAway(false);
    }
    lastScrollHeight.current = scroller.scrollHeight;
    if (theirs) noteAnchorNow();
    notePlace();
    const current = latest.current;
    if (
      scroller.scrollTop < OLDER_AHEAD_PX &&
      current.hasOlder &&
      !current.loadingOlder &&
      !current.olderFailed &&
      current.items
    )
      current.onLoadOlder();
    rewindow();
  }, [rewindow, noteAnchorNow, notePlace, leaveBottom, releasePrompt]);

  // A wheel, a finger or a key that moves the feed up leaves the bottom at once: the feed must not pull it back down in
  // the frame before the scroll event comes (a turn that streams grows every frame).
  const onWheel = useCallback(
    (event: WheelEvent) => {
      if (event.deltaY < 0) leaveBottom();
    },
    [leaveBottom],
  );
  const touchY = useRef<number | null>(null);
  const onTouchStart = useCallback((event: TouchEvent) => {
    touchY.current = event.touches[0]?.clientY ?? null;
  }, []);
  const onTouchMove = useCallback(
    (event: TouchEvent) => {
      const y = event.touches[0]?.clientY;
      if (y !== undefined && touchY.current !== null && y > touchY.current + 1) leaveBottom();
      touchY.current = y ?? null;
    },
    [leaveBottom],
  );
  // One key handler for the feed: the keys up leave the bottom, the menu key opens the feed's menu.
  const menuKeyDown = feedMenu.handlers.onKeyDown;
  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (UP_KEYS.has(event.key) || (event.key === ' ' && event.shiftKey)) leaveBottom();
    menuKeyDown(event);
  };

  const toNew = () => {
    const scroller = scrollerRef.current;
    if (!scroller) return;
    releasePrompt();
    atBottom.current = true;
    setAway(false);
    setRange(null);
    scroller.scrollTo({ top: scroller.scrollHeight, behavior: 'smooth' });
  };

  const toggle = useCallback((turnId: string) => {
    setToggled((current) => {
      const next = new Set(current);
      if (next.has(turnId)) next.delete(turnId);
      else next.add(turnId);
      return next;
    });
  }, []);

  const canFork = props.onForkTurn !== undefined;
  // Stable handlers for memoized rows: they call the latest props.
  const handlers = useMemo<ITurnHandlers>(
    () => ({
      onToggle: toggle,
      onLoadSteps: (turnId) => latest.current.onLoadSteps?.(turnId) ?? Promise.resolve(false),
      onContinueTurn: (turnId) => latest.current.onContinueTurn(turnId),
      onRetryTurn: (turnId) => latest.current.onRetryTurn(turnId),
      onRetryMessage: (clientId) => latest.current.onRetryMessage(clientId),
      onDeleteMessage: (clientId) => latest.current.onDeleteMessage(clientId),
      onResendMessage: (clientId) => latest.current.onResendMessage?.(clientId) ?? Promise.resolve(),
      renderGate: (permissionId) => latest.current.renderGate?.(permissionId) ?? null,
      onForkTurn: canFork ? (turnId) => latest.current.onForkTurn?.(turnId) ?? Promise.resolve() : undefined,
    }),
    [toggle, canFork],
  );

  const shown = props.shown ?? SHOWN_BY_DEFAULT;
  const canShare = props.onShareFile !== undefined;
  const outputsContext = useMemo<IOutputsContext>(
    () => ({
      shown,
      onOpen: (output) => latest.current.onOpenOutput?.(output),
      onOpenFile: (path) => latest.current.onOpenFile?.(path),
      downloadUrl: (path, output) => latest.current.downloadUrl?.(path, output) ?? '',
      viewUrl: (path, output) => latest.current.viewUrl?.(path, output) ?? '',
      onShareFile: canShare ? (path) => latest.current.onShareFile?.(path) : undefined,
      machine: props.machine,
    }),
    [shown, canShare, props.machine],
  );

  // The same set while the paths stay the same: a new one each stream event would redraw every row reading refs
  // A path holds no line break.
  const docsKey = useMemo(() => [...docPathsOf(items ?? [])].join('\n'), [items]);
  const docs = useMemo<ReadonlySet<string>>(() => new Set(docsKey ? docsKey.split('\n') : []), [docsKey]);
  // The chat's merge requests under a finished task: nothing runs, waits or works.
  const inheritedMrs = props.inheritedMrs;
  const mrs = useMemo(() => chatMrs(items ?? [], inheritedMrs), [items, inheritedMrs]);
  const taskDone = items !== null && !items.some(runs) && !waiting && workingSince === null;
  const canReview = props.onReviewMr !== undefined;
  const openMr = useCallback((output: TurnOutput) => latest.current.onOpenOutput?.(output), []);
  const reviewMr = useCallback((url: string) => latest.current.onReviewMr?.(url), []);
  const canOpenRef = props.onOpenRef !== undefined;
  const refContext = useMemo<IRefContext>(
    () => ({
      refs: props.refs ?? {},
      // No opener, no «Open» buttons: a button that opens nothing is worse than none.
      onOpen: canOpenRef
        ? (kind, label, href) => {
            latest.current.onOpenRef?.(kind, label, href);
          }
        : null,
      docs,
    }),
    [props.refs, docs, canOpenRef],
  );

  const drawn = items === null ? [] : items.slice(win.start, win.end);

  return (
    <div className="hx-chat">
      <CatchingUp on={catchingUp && items !== null} />
      <div
        ref={scrollerRef}
        className="hx-feed"
        onScroll={onScroll}
        onWheel={onWheel}
        onTouchStart={onTouchStart}
        onTouchMove={onTouchMove}
        data-virtual={virtual || undefined}
        {...feedMenu.handlers}
        onKeyDown={onKeyDown}
      >
        <div ref={innerRef} className="hx-feed__inner">
          {props.lead && (
            <div ref={leadRef} className="hx-feed__lead">
              {props.lead}
            </div>
          )}
          {items === null && !failed && <FeedLoading />}
          {items === null && failed && onRetryLoad && (
            <LoadFailed
              size={LOAD_FAILED_SIZE.page}
              title={failedTitle ?? t('next.load.feed')}
              reason={failedReason ?? t('next.feed.failed')}
              onRetry={onRetryLoad}
            />
          )}
          {items !== null && (
            <RefContext value={refContext}>
              <OutputsContext value={outputsContext}>
                <div className="hx-thread" data-density={density}>
                  {!hasOlder && items.length > 0 && <FeedStart />}
                  {hasOlder && (
                    <div className="hx-feed__older" aria-label={t('next.feed.older')}>
                      {loadingOlder && <OlderLoading />}
                      {props.olderFailed && !loadingOlder && (
                        <LoadFailed
                          size={LOAD_FAILED_SIZE.inline}
                          title={t('next.load.older')}
                          reason={props.olderFailed}
                          onRetry={props.onLoadOlder}
                        />
                      )}
                    </div>
                  )}
                  {win.top > 0 && <Spacer px={win.top} />}
                  {drawn.map((item) => (
                    <Row
                      key={rowKey(item)}
                      item={item}
                      open={item.kind === 'turn' && openByDefault(item, density) !== toggled.has(item.key)}
                      enter={isNew(item, enterAfter)}
                      offline={offline}
                      machineName={machineName}
                      handlers={handlers}
                      modelLabel={modelLabel}
                      measure={measure}
                    />
                  ))}
                  {win.bottom > 0 && <Spacer px={win.bottom} />}
                  {!items.some(runs) && waiting && (
                    <div className="hx-msg" data-kind="turn">
                      <WaitingLine agents={waiting.agents} onOpen={waiting.onOpen} />
                    </div>
                  )}
                  {!items.some(runs) && !waiting && workingSince !== null && (
                    <div className="hx-msg" data-kind="turn">
                      <NowBlock now={null} startedAt={workingSince} wait={null} machineName={machineName} />
                    </div>
                  )}
                  <MrDone
                    mrs={shown.mrDone && taskDone && mrs.length > 0 ? mrs : null}
                    onOpen={openMr}
                    onReview={canReview ? reviewMr : undefined}
                  />
                  {goalReached !== null && (
                    <div className="hx-turnwrap">
                      <GoalNote text={goalReached.text} onContinue={goalReached.onContinue} />
                    </div>
                  )}
                  {props.limit}
                  {props.terminalFailure}
                  {terminalStop !== null && (
                    <div className="hx-turnwrap">
                      <TerminalStopNote text={terminalStop} />
                    </div>
                  )}
                </div>
              </OutputsContext>
            </RefContext>
          )}
        </div>
        <div ref={promptSpace} aria-hidden="true" />
      </div>
      <div ref={dockRef} className="hx-dock">
        <button
          type="button"
          className="hx-tonew"
          data-shown={away || undefined}
          tabIndex={away ? 0 : -1}
          aria-hidden={!away}
          onClick={toNew}
        >
          <Icon name="chevron-down" size="sm" />
          {away && (items?.length ?? 0) > awayRows ? t('next.feed.newMessage') : t('next.feed.toNew')}
        </button>
        <div className="hx-enter" data-enter="up" data-eb="520" data-ed="700">
          {props.dock}
        </div>
      </div>
      <FeedMenu
        menu={feedMenu}
        items={items ?? []}
        lastAnswer={lastAnswer}
        onFork={props.onForkTurn}
        onCopyLink={props.onCopyChatLink}
        onReloadChat={props.onReloadChat}
      />
    </div>
  );
};

export default Feed;
