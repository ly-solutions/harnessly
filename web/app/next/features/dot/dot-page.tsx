import { DigestScheduleSettings } from './daily-digest';
import { DotDigest, isDigestNoise } from './dot-priority';
import { ReplayControls, ReplayView } from './replay';
import { DotLiveHeading } from './live-time';
import { useDotFeedReading } from './feed-reading';
import { useCallback, useEffect, useEffectEvent, useRef, useState, type Ref } from 'react';
import { createPortal } from 'react-dom';
import Md from '@/next/features/chat/md';
import { CardReply } from '@/next/bindings/reply-field';
import { ReplyMachine } from '@/next/features/composer/reply-field';
import { chatTarget, openConversation } from '@/next/features/app-views/agents';
import { goTo, ROUTE } from '@/next/routes/routes';
import { useStore } from '@/next/core/store';
import { useOffline } from '@/next/offline/net';
import { useConnection } from '@/next/stores/connection';
import { conversationsStore } from '@/next/stores/conversations';
import { feedStore } from '@/next/stores/conversation';
import { initialPrefsPending, personKey, useMe } from '@/next/stores/me';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { RunnerWork } from '@/next/features/widgetkit/runner-work';
import Icon from '@/next/ui/icon';
import MetisMark, { METIS_RU_NAME } from '@/next/ui/metis-mark';
import {
  deleteDotWatchItem,
  dismissCaseFocus,
  fetchDotRail,
  fetchDotRoutines,
  fetchDotState,
  openDotMessage,
  pinDotMessage,
  addDotCardTag,
  confirmDotPreparedAction,
  markDotMessage,
  removeDotCardTag,
  snoozeCaseAlert,
  type TDotFeedback,
  pauseDotWatch,
  runDotAction,
  sendDotMessage,
  setDotPaused,
  updateDotSource,
  updateDotWatchChoice,
  type ICaseFocus,
  type IDotAttachment,
  type IDotMessage,
  type IDotRail,
  type IDotRoutines,
  type IDotState,
  type IDotWatchItem,
  type IDotWatchChoice,
} from '@/next/features/dot/api';
import { DotRail, type IDotRailProps } from '@/next/features/dot/dot-rail';
import { DotResultCard } from '@/next/features/dot/result-card';
import { WatchResult } from '@/next/features/dot/watch-result';
import { DotThreadPanel, ThreadLine } from '@/next/features/dot/dot-thread';
import '@/next/features/dot/dot.css';
import { writeClipboard } from '@/next/core/clipboard';

/** The marks a card takes, in the order its menu shows them. */
const DOT_FEEDBACK: { key: TDotFeedback; label: string }[] = [
  { key: 'important', label: 'Важно' },
  { key: 'not_interesting', label: 'Не интересно' },
  { key: 'duplicate', label: 'Дубликат' },
  { key: 'known', label: 'Уже знаю' },
  { key: 'misread', label: 'Неверно понял' },
  { key: 'late', label: 'Поздно' },
  { key: 'missed', label: 'Пропустил' },
];

export interface IDotPageProps {
  onOpenDrawer?: () => void;
  /** The active machine supplies dictation and the same routines as the routines page. */
  machine?: MachineId | null;
}

type TPaneTab = 'detail' | 'settings';

const formatTime = (ms: number): string => {
  try {
    return new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit' }).format(new Date(ms));
  } catch {
    return '';
  }
};

const formatWake = (ms?: number): string => {
  if (!ms) return '';
  try {
    return new Intl.DateTimeFormat('ru-RU', {
      weekday: 'short',
      hour: '2-digit',
      minute: '2-digit',
    }).format(new Date(ms));
  } catch {
    return '';
  }
};

const moscowDay = new Intl.DateTimeFormat('ru-RU', { timeZone: 'Europe/Moscow', dateStyle: 'medium' });
const moscowTime = new Intl.DateTimeFormat('ru-RU', { timeZone: 'Europe/Moscow', timeStyle: 'short' });
const digestTime = (ms: number) => {
  const day = moscowDay.format(ms);
  return `${day === moscowDay.format(Date.now()) ? 'Сегодня' : day}, ${moscowTime.format(ms)}`;
};

// Each successive window starts at the last displayed message. Keep the earlier
// rows mounted so loading more preserves the user's position in the feed.
function mergeFeedWindow(previous: IDotState | null, next: IDotState): IDotState {
  const start = previous?.messages.findIndex(({ id }) => id === next.windowStart) ?? -1;
  if (!previous || start <= 0) return next;
  // A live case can move from the cached prefix into this window, even under
  // a new physical ID after a click. Never drop unrelated legacy messages.
  const ids = new Set(next.messages.map((m) => m.id));
  const cases = new Set(
    next.messages.filter((m) => m.caseVersion && m.watchItemId).map((m) => m.watchItemId),
  );
  const prefix = previous.messages
    .slice(0, start)
    .filter((m) => !ids.has(m.id) && !(m.caseVersion && cases.has(m.watchItemId)));
  return { ...next, messages: [...prefix, ...next.messages] };
}

const sameDotTurn = (first?: IDotMessage, second?: IDotMessage) =>
  first?.role === 'dot' &&
  first.result?.kind !== 'daily_digest' &&
  second?.result?.kind !== 'daily_digest' &&
  second?.role === 'dot' &&
  ((first.workerChatId &&
    first.workerChatId === second.workerChatId &&
    first.workerMachineId === second.workerMachineId) ||
    (first.replyTo && first.replyTo === second.replyTo));

type ReplyScope = number | 'whole';
type ReplyTarget = IDotMessage & { scope?: ReplyScope };
const SWIPE_THRESHOLD = -150;
const WHEEL_DEAD_ZONE = 14;
const SWIPE_LIMIT = -460;

type SwipeBox = Pick<DOMRect, 'top' | 'bottom' | 'right'>;

type SwipeTarget = {
  message: IDotMessage;
  topic?: number;
  whole: boolean;
  box: SwipeBox;
  elements: HTMLElement[];
};
type Swipe = SwipeTarget & { pointerId: number; x: number; y: number; timer?: number; captured?: boolean };
type WheelSwipe = SwipeTarget & {
  dx: number;
  last: number;
  samples: { time: number; magnitude: number }[];
  timer?: number;
};

const swipeTarget = (target: EventTarget | null, row: HTMLElement, message: IDotMessage): SwipeTarget => {
  const part = target instanceof Element ? target : null;
  const section = part?.closest<HTMLElement>('[data-dot-topic]');
  const whole = !section && row.dataset.swipeGroupHead === 'true' && !!part?.closest('[data-swipe-header]');
  const elements = [section ?? (whole ? row : (row.querySelector<HTMLElement>('.hx-dot__bubble') ?? row))];
  if (whole) {
    for (let group = row.parentElement?.nextElementSibling; group; group = group.nextElementSibling) {
      const next = group.querySelector<HTMLElement>(':scope > [data-swipe-head]');
      if (next?.dataset.swipeHead !== message.id) break;
      elements.push(next);
    }
  }
  const box = elements.reduce<SwipeBox>(
    (bounds, element) => {
      const rect = element.getBoundingClientRect();
      return {
        top: Math.min(bounds.top, rect.top),
        bottom: Math.max(bounds.bottom, rect.bottom),
        right: Math.max(bounds.right, rect.right),
      };
    },
    { top: Infinity, bottom: -Infinity, right: -Infinity },
  );
  return { message, topic: section ? Number(section.dataset.dotTopic) : undefined, whole, box, elements };
};

const clampSwipe = (distance: number) => Math.max(SWIPE_LIMIT, Math.min(0, distance));

const elasticSwipe = (raw: number, max: number) => {
  const offset = raw * 0.75;
  const firm = -max * 0.8;
  return offset > firm ? offset : firm - max * 0.2 * (1 - Math.exp((offset - firm) / (max * 0.4)));
};

const ringLength = 2 * Math.PI * 18;

const SwipeHint = ({ marker, ring }: { marker: Ref<HTMLSpanElement>; ring: Ref<SVGCircleElement> }) =>
  createPortal(
    <span ref={marker} className="hx-dot__swipe-icon" aria-hidden="true">
      <svg viewBox="0 0 40 40">
        <circle className="hx-dot__swipe-bg" cx="20" cy="20" r="18" />
        <circle
          ref={ring}
          className="hx-dot__swipe-ring"
          cx="20"
          cy="20"
          r="18"
          strokeDasharray={ringLength}
        />
      </svg>
      <Icon name="undo-2" size="sm" />
    </span>,
    document.body,
  );

function clearSwipeElements(elements?: HTMLElement[]) {
  for (const element of elements ?? []) {
    element.removeAttribute('data-swipe-live');
    element.style.removeProperty('transform');
  }
}

const interactive = (target: EventTarget | null) =>
  target instanceof Element && target.closest('a, button, input, textarea');

function SettingsRow({ label, hint, value }: { label: string; hint?: string; value: string }) {
  return (
    <div className="hx-dot__sheet-row hx-dot-settings__row">
      <div>
        {label}
        {hint && <small>{hint}</small>}
      </div>
      <span>{value}</span>
    </div>
  );
}

const QUICK_CARD_TAGS: { key: string; emoji: string; label: string }[] = [
  { key: 'like', emoji: '👍', label: 'Полезно' },
  { key: 'dislike', emoji: '👎', label: 'Лишнее' },
  { key: 'important', emoji: '🔥', label: 'Важно' },
  { key: 'work', emoji: '💼', label: 'Работа' },
  { key: 'life', emoji: '🏠', label: 'Личное' },
  { key: 'later', emoji: '🔖', label: 'Позже' },
];

function cardTagDisplay(tag: string): { emoji: string; label: string } {
  if (tag === 'closed') return { emoji: '✓', label: 'Закрыто' };
  const found = QUICK_CARD_TAGS.find((t) => t.key === tag);
  if (found) return { emoji: found.emoji, label: found.label };
  return { emoji: '🏷️', label: tag.replace(/^custom:/, '') };
}

/** The words of the next step stand in the body for Telegram; a card with its button shows them once. */
function bodyWithoutStep(m: IDotMessage): string {
  const step = m.actions?.find((a) => a.kind === 'next_step')?.label;
  return step ? m.body.replace(`\n\n${step}\n\n`, '\n\n') : m.body;
}

function clientTimeZone(): string | undefined {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || undefined;
  } catch {
    return undefined;
  }
}

type RailProps = Omit<IDotRailProps, 'routines' | 'runs' | 'routinesFailed' | 'runsFailed'> & {
  machine: MachineId | null;
  scope: string | null;
};

// Mounted per person and machine. A reconnect keeps the same rail and its scroll position.
function ConnectedDotRail({ machine, scope, ...props }: RailProps) {
  const offline = useOffline();
  const link = useConnection(machine);
  const disconnected = offline || link?.k === 'stale' || link?.k === 'offline';
  const unavailable = disconnected || link?.k === 'connecting';
  const [snapshot, setSnapshot] = useState<IDotRoutines | null>(null);
  const [failed, setFailed] = useState(false);
  const previous = useEffectEvent(() => snapshot);
  useEffect(() => {
    if (!machine || !scope || unavailable) return;
    let active: AbortController | null = null;
    const read = async () => {
      if (active || document.hidden) return;
      const controller = new AbortController();
      const { signal } = controller;
      active = controller;
      try {
        const value = await fetchDotRoutines(machine, {
          signal,
          previous: previous(),
          onList: (list) => {
            if (signal.aborted) return;
            setSnapshot(list);
            setFailed(false);
          },
        });
        if (signal.aborted) return;
        setSnapshot(value);
        setFailed(false);
      } catch {
        if (!signal.aborted) setFailed(true);
      } finally {
        active = null;
      }
    };
    void read();
    const id = window.setInterval(read, 30_000);
    document.addEventListener('visibilitychange', read);
    return () => {
      active?.abort();
      window.clearInterval(id);
      document.removeEventListener('visibilitychange', read);
    };
  }, [machine, scope, unavailable]);

  return (
    <DotRail
      {...props}
      storageScope={scope}
      routines={snapshot?.routines ?? null}
      runs={snapshot?.runs ?? []}
      routinesFailed={!machine || disconnected || failed}
      runsFailed={snapshot?.runsFailed}
      onOpenRoutine={(id, run) => goTo({ kind: ROUTE.routines, id, run })}
      onOpenRunChat={(runMachine, conversationId) => {
        const chat = chatTarget(`chat:${conversationId}`);
        if (!chat) return false;
        // The shell resolves a chat by its record or its cached feed, in that order.
        const known = conversationsStore.get(chat)?.machineId ?? feedStore.get(chat)?.machineId;
        if ((known ?? machine) !== runMachine) return false;
        openConversation(chat);
        return true;
      }}
    />
  );
}

const DotPage = (props: IDotPageProps) => {
  const me = useMe();
  const confirming = useStore(initialPrefsPending);
  if (me.k === 'signed-out') return null;
  const person = me.k === 'ready' ? personKey(me.me) : null;
  return <DotView key={person} {...props} person={confirming ? null : person} />;
};

const DotView = ({ onOpenDrawer, machine = null, person }: IDotPageProps & { person: string | null }) => {
  const [state, setState] = useState<IDotState | null>(null);
  const [loading, setLoading] = useState(true);
  const windowStart = useRef<string>(undefined);
  const loadingWindow = useRef(false);
  const [error, setError] = useState<string | null>(null);
  // Two polls in a row did not come through: one lost request is not an outage.
  const [missedPolls, setMissedPolls] = useState(0);
  const offline = missedPolls >= 2;
  const [draft, setDraft] = useState('');
  const [draftEdits, setDraftEdits] = useState<Record<string, string>>({});
  const [replyTo, setReplyTo] = useState<ReplyTarget | null>(null);
  const [sending, setSending] = useState(false);
  const [replayId, setReplayId] = useState(() => new URLSearchParams(location.search).get('replay'));
  const [debugReplay, setDebugReplay] = useState(() => localStorage.getItem('metis-debug-replay') === 'true');
  const openReplay = (id: string | null) => {
    const url = new URL(location.href);
    if (id) url.searchParams.set('replay', id);
    else url.searchParams.delete('replay');
    history.replaceState(history.state, '', url);
    setReplayId(id);
  };
  const [paneTab, setPaneTab] = useState<TPaneTab | null>(null);
  const [selectedAtt, setSelectedAtt] = useState<IDotAttachment | null>(null);
  const [menu, setMenu] = useState<string | null>(null);
  const [thread, setThread] = useState<{
    root: IDotMessage;
    entries: IDotMessage[];
    topic?: number;
    answer?: string;
    whole?: boolean;
  } | null>(null);
  const closeThread = () => setThread(null);
  const [selection, setSelection] = useState<string[] | null>(null);
  const gesture = useRef<Swipe | null>(null);
  const wheelGesture = useRef<WheelSwipe | null>(null);
  const longPress = useRef<{ pointerId: number; releasedAt?: number } | null>(null);
  const lastVerticalWheel = useRef(-Infinity);
  const ignoreWheelUntil = useRef(-Infinity);
  const swipeMarker = useRef<HTMLSpanElement>(null);
  const swipeRing = useRef<SVGCircleElement>(null);
  const swipeFrame = useRef<number | null>(null);
  const swipePaint = useRef<{ target: SwipeTarget; raw: number } | null>(null);
  const movedElements = useRef<HTMLElement[] | undefined>(undefined);
  const clearSwipe = () => {
    if (swipeFrame.current !== null) cancelAnimationFrame(swipeFrame.current);
    swipeFrame.current = null;
    swipePaint.current = null;
    clearSwipeElements(movedElements.current);
    movedElements.current = undefined;
    swipeMarker.current?.removeAttribute('data-visible');
  };
  const cancelSwipeAnimation = useEffectEvent(clearSwipe);
  useEffect(() => {
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        window.clearTimeout(gesture.current?.timer);
        window.clearTimeout(wheelGesture.current?.timer);
        gesture.current = null;
        wheelGesture.current = null;
        cancelSwipeAnimation();
        setMenu(null);
        setSelection(null);
        setPaneTab(null);
        setThread(null);
      }
    };
    window.addEventListener('keydown', escape);
    return () => {
      window.removeEventListener('keydown', escape);
      window.clearTimeout(gesture.current?.timer);
      window.clearTimeout(wheelGesture.current?.timer);
      cancelSwipeAnimation();
    };
  }, []);
  const [awaitingReplyUntil, setAwaitingReplyUntil] = useState(0);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const [attempt, setAttempt] = useState(0);
  const reload = () => {
    setError(null);
    setLoading(true);
    setAttempt((n) => n + 1);
  };
  useEffect(() => {
    let cancelled = false;
    // Keep the opening measurements stable when the feed's fonts are still loading.
    void Promise.all([fetchDotState(), document.fonts?.ready])
      .then(([next]) => {
        if (cancelled) return;
        windowStart.current = next.windowStart;
        setState(next);
        setError(null);
        setLoading(false);
      })
      .catch(() => {
        if (cancelled) return;
        setError('Не удалось загрузить Метис');
        setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [attempt]);

  const configuring = state?.messages.some((message) =>
    message.result?.ask?.some((ask) => ask.selections?.some((item) => item.enabled && item.runId)),
  );
  const fastPoll =
    (state?.activeSlots ?? 0) > 0 || awaitingReplyUntil > 0 || thread !== null || !!configuring;
  useEffect(() => {
    let cancelled = false;
    const ms = fastPoll ? 4_000 : 20_000;
    const id = window.setInterval(() => {
      if (document.hidden || loadingWindow.current || wheelGesture.current || gesture.current?.captured)
        return;
      const from = windowStart.current;
      void fetchDotState(from ? { from } : undefined)
        .then((next) => {
          if (
            cancelled ||
            loadingWindow.current ||
            from !== windowStart.current ||
            wheelGesture.current ||
            gesture.current?.captured
          )
            return;
          windowStart.current = next.windowStart;
          setState((previous) => (from ? mergeFeedWindow(previous, next) : next));
          setError(null);
          setMissedPolls(0);
          if (awaitingReplyUntil > 0 && Date.now() >= awaitingReplyUntil) {
            setAwaitingReplyUntil(0);
          } else if (
            awaitingReplyUntil > 0 &&
            next.messages.at(-1)?.role === 'dot' &&
            next.activeSlots === 0
          ) {
            setAwaitingReplyUntil(0);
          }
        })
        .catch(() => {
          if (!cancelled) setMissedPolls((n) => n + 1);
        });
    }, ms);
    return () => {
      cancelled = true;
      window.clearInterval(id);
    };
  }, [fastPoll, awaitingReplyUntil]);

  useEffect(() => {
    if (menu) document.getElementById(`dot-message-${menu}`)?.scrollIntoView?.({ block: 'center' });
  }, [menu]);

  const resetDraftEdit = (id: string) => {
    setDraftEdits((prev) => {
      const next = { ...prev };
      delete next[id];
      return next;
    });
  };

  const handleSend = async (value = draft, context = replyTo) => {
    const text = value.trim();
    if (!text || sending) return;
    setSending(true);
    setActionError(null);
    try {
      const sent = await (
        context?.scope !== undefined
          ? sendDotMessage(text, context.id, context.scope)
          : context
            ? sendDotMessage(text, context.id)
            : sendDotMessage(text)
      ).catch(() => null);
      if (!sent) {
        setActionError('Не удалось отправить сообщение, текст остался в поле');
        return;
      }
      const { message, reply, runId } = sent;
      setDraft('');
      setReplyTo(null);
      if (runId) jumpOnSend.current = true;
      if (windowStart.current) void jumpToLatest();
      setAwaitingReplyUntil(runId ? Date.now() + 90_000 : 0);
      setState((prev) => {
        if (!prev) return prev;
        const earlier = prev.messages.filter((entry) => entry.id !== message.id && entry.id !== reply?.id);
        return { ...prev, messages: [...earlier, message, ...(reply ? [reply] : [])] };
      });
    } finally {
      setSending(false);
    }
  };

  const handleAction = async (msg: IDotMessage, actionId: string, doneText?: string, text?: string) => {
    const key = `${msg.id}:${actionId}`;
    if (busyAction === key) return false;
    setBusyAction(key);
    setActionError(null);
    try {
      const { message } = await (text === undefined
        ? runDotAction(msg.id, actionId, doneText)
        : runDotAction(msg.id, actionId, doneText, text));
      setState((prev) =>
        prev
          ? {
              ...prev,
              messages: prev.messages.map((m) => (m.id === message.id ? message : m)),
            }
          : prev,
      );
      return true;
    } catch {
      setActionError('Не удалось выполнить действие');
      return false;
    } finally {
      setBusyAction(null);
    }
  };

  const handleTogglePause = async () => {
    if (!state) return;
    try {
      const { paused } = await setDotPaused(!state.paused);
      setState((prev) => (prev ? { ...prev, paused } : prev));
    } catch {
      setActionError(state.paused ? 'Не удалось снять паузу' : 'Не удалось поставить на паузу');
    }
  };

  const handleRemoveWatch = async (id: string) => {
    try {
      await deleteDotWatchItem(id);
      setState((prev) => (prev ? { ...prev, watchItems: prev.watchItems.filter((w) => w.id !== id) } : prev));
    } catch {
      setActionError('Не удалось убрать ожидание');
    }
  };

  const toggleWatch = async (item: IDotWatchItem) => {
    try {
      const updated = await pauseDotWatch(item.id, !item.paused);
      setState(
        (prev) =>
          prev && {
            ...prev,
            watchItems: prev.watchItems.map((it) =>
              it.id === item.id ? { ...it, ...updated, paused: Boolean(updated.paused) } : it,
            ),
          },
      );
    } catch {
      setActionError('Не удалось изменить ожидание');
    }
  };

  const openAttachment = (att: IDotAttachment) => {
    setSelectedAtt(att);
    setPaneTab('detail');
  };

  const messages = state?.messages ?? [];
  // Focus rail («Алерты», «Сегодня», «Регулярные задачи»).
  const [rail, setRail] = useState<IDotRail | null>(null);
  const [railDate, setRailDate] = useState<string | null>(null);
  const [railFailed, setRailFailed] = useState(false);
  const railScope = person && machine ? JSON.stringify([person, machine]) : null;
  const feedVersion = `${messages.length}:${messages[messages.length - 1]?.id ?? ''}`;
  const reloadRail = useCallback(() => {
    let live = true;
    fetchDotRail(railDate, clientTimeZone())
      .then((next) => {
        if (!live) return;
        const normalizedFocus: ICaseFocus = {
          ...(next.focus ?? { items: [] }),
          items: next.focus?.items ?? [],
        };
        setRail({
          date: next.date,
          tz: next.tz,
          isToday: next.isToday,
          calendarPartial: next.calendarPartial,
          alerts: next.alerts ?? [],
          today: next.today ?? [],
          focus: normalizedFocus,
        });
        setRailFailed(false);
      })
      .catch(() => live && setRailFailed(true));
    return () => {
      live = false;
    };
  }, [railDate]);
  useEffect(() => reloadRail(), [feedVersion, reloadRail]);
  const dismissRailAlert = async (caseId: string) => {
    try {
      await dismissCaseFocus(caseId, 'not_alert');
      setRail((prev) => (prev ? { ...prev, alerts: prev.alerts.filter((a) => a.caseId !== caseId) } : prev));
      return true;
    } catch {
      setActionError('Не удалось убрать алерт');
      return false;
    }
  };
  const snoozeRailAlert = async (caseId: string, until: number) => {
    try {
      await snoozeCaseAlert(caseId, until);
      setRail((prev) => (prev ? { ...prev, alerts: prev.alerts.filter((a) => a.caseId !== caseId) } : prev));
      return true;
    } catch {
      setActionError('Не удалось отложить алерт');
      return false;
    }
  };
  const openRailMessage = (messageId: string) => {
    const el = document.getElementById(`dot-message-${messageId}`);
    if (el) {
      el.scrollIntoView?.({ block: 'center', behavior: 'smooth' });
      return;
    }
    const target = messages.find((m) => m.id === messageId);
    if (target) {
      setThread({ root: target, entries: [target] });
    }
  };
  const noise = messages.filter(isDigestNoise);
  const [tagFilter, setTagFilter] = useState<string[]>([]);
  const [tagMatchMode, setTagMatchMode] = useState<'and' | 'or'>('and');
  const [openReactFor, setOpenReactFor] = useState<string | null>(null);
  const [becChecked, setBecChecked] = useState<Record<string, boolean>>({});
  const [busyPrepared, setBusyPrepared] = useState<string | null>(null);
  const toggleCardTag = async (m: IDotMessage, tagKey: string) => {
    const active = m.tags?.some((t) => t.tag === tagKey) ?? false;
    try {
      const res = active ? await removeDotCardTag(m.id, tagKey) : await addDotCardTag(m.id, tagKey);
      setState((prev) =>
        prev
          ? {
              ...prev,
              messages: prev.messages.map((item) => (item.id === m.id ? { ...item, tags: res.tags } : item)),
            }
          : prev,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Не удалось обновить тег');
    }
  };
  const confirmPrepared = async (m: IDotMessage, verifiedOverride = false) => {
    if (!m.preparedAction || busyPrepared === m.id) return;
    setBusyPrepared(m.id);
    try {
      const res = await confirmDotPreparedAction(m.id, m.preparedAction.idempotencyKey, verifiedOverride);
      setState((prev) =>
        prev
          ? {
              ...prev,
              messages: prev.messages.map((item) =>
                item.id === m.id
                  ? {
                      ...item,
                      cardAction: res.status || (res.executed ? 'prepared_confirmed' : 'prepared_approved'),
                      preparedAction: res.preparedAction ?? item.preparedAction,
                    }
                  : item,
              ),
            }
          : prev,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Не удалось подтвердить действие');
    } finally {
      setBusyPrepared(null);
    }
  };
  const baseVisible = messages.filter(
    (m) => m.attachment?.kind !== 'scout_summary' && !isDigestNoise(m) && !m.cardHidden,
  );
  const usedTags = Array.from(new Set(baseVisible.flatMap((m) => (m.tags ?? []).map((t) => t.tag))));
  const visible =
    tagFilter.length === 0
      ? baseVisible
      : baseVisible.filter((m) =>
          tagMatchMode === 'or'
            ? tagFilter.some((t) => m.tags?.some((ct) => ct.tag === t))
            : tagFilter.every((t) => m.tags?.some((ct) => ct.tag === t)),
        );
  const heads = visible.map((message, index) => {
    while (index > 0 && sameDotTurn(visible[index - 1], visible[index])) index--;
    return visible[index] ?? message;
  });
  const today = new Date().toDateString();
  // «Quiet» is said of the day, not of a tag filter, of a feed whose newer part is not loaded, or of a day with events.
  const quietToday =
    !state?.unreadAfterWindow &&
    !messages.some((m) => !m.cardHidden && new Date(m.createdAt).toDateString() === today) &&
    !rail?.alerts.length &&
    !(rail?.isToday && rail.today.length > 0);
  const pinned = state?.pinnedMessages ?? visible.filter((m) => m.pinned);
  const sources = state?.sources ?? [];
  const watchItems = state?.watchItems ?? [];
  const hasBroken = sources.some((source) => source.broken);
  const sourceCount =
    state?.watched ?? new Set(sources.filter((source) => source.enabled).map((source) => source.name)).size;
  const sourceWord = new Intl.PluralRules('ru').select(sourceCount) === 'one' ? 'источником' : 'источниками';
  const watching = sourceCount ? `Слежу за ${sourceCount} ${sourceWord}` : 'Источники не подключены';
  const settingsOpen = paneTab === 'settings';
  const { feed, divider, endPad, dividerID, dividerCount, below, updateBelow, jumpOnSend, jumpToBottom } =
    useDotFeedReading(loading ? null : state, visible, !!(thread || paneTab || replayId || menu));
  const handleFeedScroll = () => {
    updateBelow();
    const node = feed.current;
    const last = state?.messages.at(-1);
    if (!node || !last || !state?.unreadAfterWindow || loadingWindow.current) return;
    if (node.scrollHeight - node.clientHeight - node.scrollTop > 120) return;
    loadingWindow.current = true;
    void fetchDotState({ from: last.id })
      .then((next) => {
        windowStart.current = next.windowStart;
        setState((previous) => mergeFeedWindow(previous, next));
      })
      .catch(() => {})
      .finally(() => {
        loadingWindow.current = false;
      });
  };
  const jumpToLatest = async () => {
    if (!state?.unreadAfterWindow && !windowStart.current) {
      jumpToBottom();
      return;
    }
    if (loadingWindow.current) return;
    loadingWindow.current = true;
    try {
      const next = await fetchDotState({ tail: true });
      windowStart.current = undefined;
      jumpOnSend.current = true;
      setState(next);
    } catch {
      setActionError('Не удалось загрузить последние сообщения');
    } finally {
      loadingWindow.current = false;
    }
  };
  const changeSource = async (id: string, kind: string) => {
    try {
      const updated = await updateDotSource(id, kind);
      setState((prev) => prev && { ...prev, sources: updated.sources });
    } catch {
      setActionError('Не удалось изменить источник');
    }
  };
  const setWatchChoice = async (m: IDotMessage, choice: IDotWatchChoice) => {
    setActionError(null);
    try {
      const { message } = await updateDotWatchChoice(m.id, choice);
      const changed = message.result?.ask?.[choice.question]?.selections?.find(
        (item) => item.label.toLocaleLowerCase() === choice.label.trim().toLocaleLowerCase(),
      );
      setState((prev) =>
        prev
          ? {
              ...prev,
              messages: prev.messages.map((entry) => (entry.id === m.id ? message : entry)),
              sources: changed?.sourceId
                ? prev.sources?.map((source) =>
                    source.id === changed.sourceId ? { ...source, enabled: changed.enabled } : source,
                  )
                : prev.sources,
            }
          : prev,
      );
      return true;
    } catch {
      setActionError('Не удалось изменить слежку за пунктом');
      return false;
    }
  };
  const openThread = (root: IDotMessage, topic?: number, answer?: string, whole?: boolean) => {
    setMenu(null);
    setReplyTo(null);
    const entries = topic === undefined ? visible.filter((_, index) => heads[index].id === root.id) : [];
    setThread({ root, entries, topic, answer, whole });
  };
  const chooseReply = (message: IDotMessage, scope?: ReplyScope) => {
    if (
      message.role === 'dot' &&
      (!message.replyTo || message.attachment?.kind === 'draft' || message.result?.kind === 'message')
    ) {
      openThread(message, typeof scope === 'number' ? scope : undefined, undefined, scope === 'whole');
      return;
    }
    setMenu(null);
    setReplyTo({ ...message, scope });
    document
      .querySelector<HTMLElement>('.hx-dot__comp textarea, .hx-dot__comp [contenteditable="true"]')
      ?.focus({ preventScroll: true });
  };
  const cancelGesture = () => {
    window.clearTimeout(gesture.current?.timer);
  };
  const resetGesture = () => {
    cancelGesture();
    gesture.current = null;
    clearSwipe();
  };
  const resetWheel = () => {
    window.clearTimeout(wheelGesture.current?.timer);
    wheelGesture.current = null;
    clearSwipe();
  };
  const showSwipe = (target: SwipeTarget, raw: number) => {
    const previous = swipePaint.current;
    if (previous?.target.elements === target.elements && previous.raw === raw) return;
    swipePaint.current = { target, raw };
    if (swipeFrame.current !== null) return;
    swipeFrame.current = requestAnimationFrame(() => {
      swipeFrame.current = null;
      const paint = swipePaint.current;
      if (!paint) return;
      const { target, raw } = paint;
      const marker = swipeMarker.current;
      if (raw >= -6) {
        clearSwipeElements(movedElements.current);
        movedElements.current = undefined;
        marker?.removeAttribute('data-visible');
        return;
      }
      const offset = elasticSwipe(raw, target.whole ? 150 : 140);
      if (!movedElements.current) {
        movedElements.current = target.elements;
        for (const element of target.elements) element.setAttribute('data-swipe-live', 'true');
      }
      for (const element of target.elements) element.style.transform = `translate3d(${offset}px, 0, 0)`;
      if (!marker) return;
      const { box } = target;
      const centerY = Math.max(90, Math.min(window.innerHeight - 140, (box.top + box.bottom) / 2));
      marker.style.translate = `${box.right + offset / 2 - 20}px ${centerY - 20}px`;
      marker.style.opacity = String(Math.min(1, -raw / 40));
      marker.dataset.ready = String(raw <= SWIPE_THRESHOLD);
      marker.dataset.visible = 'true';
      swipeRing.current?.setAttribute(
        'stroke-dashoffset',
        String(ringLength * (1 - Math.min(1, raw / SWIPE_THRESHOLD))),
      );
    });
  };
  const commitSwipe = (target: SwipeTarget, raw: number) => {
    if (raw <= SWIPE_THRESHOLD) chooseReply(target.message, target.whole ? 'whole' : target.topic);
  };
  const finishWheel = (target: WheelSwipe) => {
    resetWheel();
    commitSwipe(target, target.dx + WHEEL_DEAD_ZONE);
  };
  const keepWheel = (target: WheelSwipe) => {
    window.clearTimeout(target.timer);
    const delay = target.dx + WHEEL_DEAD_ZONE <= SWIPE_THRESHOLD ? 1_100 : 8_000;
    const timer = window.setTimeout(() => finishWheel(target), delay);
    wheelGesture.current = { ...target, timer };
  };
  const releaseWheel = useEffectEvent((event: Event) => {
    const target = wheelGesture.current;
    if (!target || (event instanceof KeyboardEvent && event.key === 'Escape')) return;
    if (event.timeStamp - target.last > 120) {
      if (event.type === 'pointerdown') {
        event.preventDefault();
        event.stopPropagation();
      }
      if (
        event.type === 'pointerdown' &&
        event.target instanceof Element &&
        event.target.closest('.hx-dot__draft-input')
      ) {
        resetWheel();
        return;
      }
      finishWheel(target);
    }
  });
  useEffect(() => {
    const signals = ['pointermove', 'pointerdown', 'keydown'];
    const release = (event: Event) => releaseWheel(event);
    signals.forEach((type) => window.addEventListener(type, release, true));
    return () => signals.forEach((type) => window.removeEventListener(type, release, true));
  }, []);

  const handleWheel = useEffectEvent((e: WheelEvent) => {
    const mode = e.deltaMode;
    const x = Math.abs(e.deltaX);
    const y = Math.abs(e.deltaY);
    const now = e.timeStamp;
    if (e.ctrlKey) return;
    if (now < ignoreWheelUntil.current) {
      if (x >= y) e.preventDefault();
      return;
    }
    if (selection || menu || thread || settingsOpen || gesture.current) return;
    let target = wheelGesture.current;
    const horizontal = x > 0 && x >= y * 2.5;
    if (target) {
      // Cancel the whole native event, including its vertical component, until this gesture releases.
      e.preventDefault();
      if (!horizontal) {
        if (y > x && now - target.last > 120) {
          lastVerticalWheel.current = now;
          finishWheel(target);
          return;
        }
        target.last = now;
        target.samples = [];
        keepWheel(target);
        return;
      }
    } else {
      if (y > x) lastVerticalWheel.current = now;
      if (
        !horizontal ||
        now - lastVerticalWheel.current < 350 ||
        e.deltaX <= 0 ||
        interactive(e.target) ||
        !(e.target instanceof Element) ||
        !e.cancelable
      )
        return;
      const row = e.target.closest<HTMLElement>('[data-swipe-head]');
      const message = row && visible.find((entry) => row.id === `dot-message-${entry.id}`);
      if (!row || !message) return;
      e.preventDefault();
      target = {
        ...swipeTarget(e.target, row, message),
        dx: 0,
        last: now,
        samples: [],
      };
    }
    const scale = mode === 1 ? 16 : mode === 2 ? (feed.current?.clientWidth ?? 1) : 1;
    const samples = [...target.samples.slice(-4), { time: now, magnitude: x }];
    const next = { ...target, dx: clampSwipe(target.dx - e.deltaX * scale), last: now, samples };
    const inertia =
      samples.length === 5 &&
      x <= samples[0].magnitude * 0.85 &&
      samples.every((sample, index) => {
        if (index === 0) return true;
        const previous = samples[index - 1];
        return (
          sample.magnitude <= previous.magnitude &&
          sample.magnitude >= previous.magnitude * 0.7 &&
          sample.time - previous.time < 60
        );
      });
    if (inertia) {
      ignoreWheelUntil.current = now + 900;
      finishWheel(next);
      return;
    }
    showSwipe(next, next.dx + WHEEL_DEAD_ZONE);
    keepWheel(next);
  });
  useEffect(() => {
    const element = feed.current;
    const wheel = (event: WheelEvent) => handleWheel(event);
    element?.addEventListener('wheel', wheel, { passive: false });
    return () => element?.removeEventListener('wheel', wheel);
  }, [feed]);
  const pin = async (m: IDotMessage) => {
    setMenu(null);
    try {
      const { message } = await pinDotMessage(m.id, !m.pinned);
      setState(
        (prev) =>
          prev && {
            ...prev,
            messages: prev.messages.map((entry) => (entry.id === m.id ? message : entry)),
            pinnedMessages: [
              ...(message.pinned ? [message] : []),
              ...(prev.pinnedMessages ?? prev.messages.filter((entry) => entry.pinned)).filter(
                (entry) => entry.id !== message.id,
              ),
            ],
          },
      );
    } catch {
      setActionError('Не удалось закрепить сообщение');
    }
  };
  const mark = async (m: IDotMessage, reason: TDotFeedback | null) => {
    setMenu(null);
    try {
      const { message } = await markDotMessage(m.id, reason);
      setState(
        (prev) =>
          prev && {
            ...prev,
            messages: prev.messages.map((entry) => (entry.id === m.id ? message : entry)),
          },
      );
    } catch {
      setActionError('Не удалось сохранить отметку');
    }
  };
  const open = async (m: IDotMessage) => {
    setMenu(null);
    try {
      const { conversationId } = await openDotMessage(m.id);
      const chat = chatTarget(`chat:${conversationId}`);
      if (chat) openConversation(chat);
    } catch {
      setActionError('Не удалось открыть чат');
    }
  };
  const action = (m: IDotMessage, act: NonNullable<IDotMessage['actions']>[number]) => {
    setMenu(null);
    if (act.kind === 'open_chat') {
      const chat = m.workerChatId && chatTarget(`chat:${m.workerChatId}`);
      if (chat) openConversation(chat);
      else void open(m);
    } else if (act.kind === 'next_step' && act.payload?.startsWith('https://')) {
      window.open(act.payload, '_blank', 'noopener,noreferrer');
    } else if (act.kind === 'open_pane' && m.attachment) {
      openAttachment(m.attachment);
    } else if (act.kind === 'open_routine' && act.payload) {
      goTo({ kind: ROUTE.routines, id: act.payload });
    } else if (['watch_offer', 'ack', 'dismiss'].includes(act.kind ?? '')) {
      void handleAction(m, act.id);
    } else if (act.kind === 'send_tg' && m.attachment?.kind === 'draft' && m.attachment.preview?.trim()) {
      const edited = draftEdits[m.id];
      if (edited !== undefined && !edited.trim()) return;
      void handleAction(m, act.id, act.doneText, edited).then((ok) => {
        if (ok) resetDraftEdit(m.id);
      });
    } else {
      openThread(m, undefined, act.label);
    }
  };

  const takeTicket = (m: IDotMessage, label = 'Взять этот билет') => openThread(m, undefined, label);

  const feedView = (
    <div
      className="hx-dot"
      data-testid="dot-page"
      inert={!!thread || settingsOpen || !!replayId}
      onPointerUpCapture={(e) => {
        if (longPress.current?.pointerId === e.pointerId) longPress.current.releasedAt = performance.now();
      }}
    >
      <header className="hx-dot__head hx-dot__column">
        {onOpenDrawer && (
          <button className="hx-dot__ib hx-dot__menu" type="button" aria-label="Меню" onClick={onOpenDrawer}>
            <Icon name="menu" size="sm" />
          </button>
        )}
        {!selection && <MetisMark className="hx-dot__head-mark" />}
        {selection ? (
          <b>{`Выбрано ${selection.length}`}</b>
        ) : (
          <div className="hx-dot__head-title">
            <b>{METIS_RU_NAME}</b>
            {state && (
              <small role={offline ? 'status' : undefined}>
                {offline ? 'Нет связи, показываю последнее' : state.paused ? 'На паузе' : watching}
              </small>
            )}
          </div>
        )}
        {!selection && debugReplay && <ReplayControls onOpen={openReplay} />}
        {selection ? (
          <>
            <button
              type="button"
              onClick={() => {
                void writeClipboard(
                  visible
                    .filter((m) => selection.includes(m.id))
                    .map((m) => m.body)
                    .join('\n'),
                );
                setSelection(null);
              }}
            >
              Копировать
            </button>
            <button type="button" onClick={() => setSelection(null)}>
              Отмена
            </button>
          </>
        ) : (
          <button
            type="button"
            className="hx-dot__watch-button"
            aria-label="Настройки Метиса"
            title="Настройки Метиса"
            aria-expanded={settingsOpen}
            onClick={() => setPaneTab('settings')}
          >
            <Icon name="settings-2" />
            {hasBroken && <span className="hx-dot__broken-dot" role="img" aria-label="Есть ошибки" />}
          </button>
        )}
      </header>

      <div className="hx-dot__column hx-dot__priority">
        <DotDigest messages={noise} />
        {(usedTags.length > 0 || tagFilter.length > 0) && (
          <div
            className="hx-dot__tagbar"
            role="toolbar"
            aria-label="Фильтр по тегам"
            data-testid="dot-tag-filter"
          >
            {usedTags.map((t) => {
              const meta = cardTagDisplay(t);
              const on = tagFilter.includes(t);
              return (
                <button
                  key={t}
                  type="button"
                  className="hx-dot__tagchip"
                  data-active={on || undefined}
                  aria-pressed={on}
                  onClick={() =>
                    setTagFilter((prev) => (prev.includes(t) ? prev.filter((x) => x !== t) : [...prev, t]))
                  }
                >
                  <span>{meta.emoji}</span>
                  <span>{meta.label}</span>
                </button>
              );
            })}
            {tagFilter.length >= 2 && (
              <button
                type="button"
                className="hx-dot__tagchip"
                title="Переключить режим фильтра (И / ИЛИ)"
                onClick={() => setTagMatchMode((m) => (m === 'and' ? 'or' : 'and'))}
              >
                {tagMatchMode === 'and' ? 'Все (И)' : 'Любой (ИЛИ)'}
              </button>
            )}
            {tagFilter.length > 0 && (
              <button
                type="button"
                className="hx-dot__tagchip hx-dot__tagchip--clear"
                onClick={() => setTagFilter([])}
              >
                Сбросить
              </button>
            )}
          </div>
        )}
      </div>
      <div className="hx-dot__feed" ref={feed} onScroll={handleFeedScroll}>
        <div className="hx-dot__column hx-dot__stream">
          {loading && <p className="hx-dot__muted">Загрузка…</p>}
          {error && (
            <p role="alert">
              {error}{' '}
              <button type="button" className="hx-dot__action" onClick={reload}>
                Повторить
              </button>
            </p>
          )}
          {!loading && !error && !visible.length && (
            <div className="hx-dot__empty">
              <MetisMark className="hx-dot__empty-mark" />
              <p className="hx-dot__empty-title">
                {tagFilter.length > 0 && baseVisible.length > 0 ? 'С этими тегами ничего нет' : 'Пока тихо'}
              </p>
              <p className="hx-dot__empty-sub">
                {tagFilter.length > 0 && baseVisible.length > 0
                  ? 'Сбросьте фильтр по тегам, чтобы увидеть все карточки.'
                  : state?.paused
                    ? 'Метис на паузе — новые события не разбираются.'
                    : watching || 'Метис следит за каналами и принесёт только то, где нужно решение.'}
              </p>
            </div>
          )}
          {visible.map((m, n) => {
            const previous = visible[n - 1];
            const continuation = sameDotTurn(previous, m);
            const continues = sameDotTurn(m, visible[n + 1]);
            const isDailyDigest = m.result?.kind === 'daily_digest';
            const timeBreak =
              isDailyDigest ||
              !previous ||
              (!continuation && m.createdAt - previous.createdAt >= 15 * 60_000);
            const newBoundary = dividerID === m.id;
            const combineTime =
              newBoundary &&
              (isDailyDigest ||
                !previous ||
                moscowDay.format(previous.createdAt) !== moscowDay.format(m.createdAt));
            const own = m.role === 'user';
            const panel = own
              ? undefined
              : continuation
                ? continues
                  ? 'mid'
                  : 'end'
                : continues
                  ? 'start'
                  : 'solo';
            const head = heads[n];
            const threads =
              state?.threads?.filter(({ id }) => id === m.id || id.startsWith(`${m.id}:`)) ?? [];
            const groupHead = !own && !continuation && (continues || !!m.result?.topics?.length);
            const selected = selection?.includes(m.id);
            const toggleSelection = () => {
              if (selection)
                setSelection(selected ? selection.filter((id) => id !== m.id) : [...selection, m.id]);
            };
            const opened = menu === m.id;
            const sent = m.actions?.find((a) => a.done && a.kind === 'send_tg');
            const isDraft = m.result?.kind === 'message' || m.attachment?.kind === 'draft';
            const availableActions =
              m.actions?.filter(
                (a) => !a.done && a.kind !== 'not_mine' && (!isDraft || a.kind === 'send_tg'),
              ) ?? [];
            const actions = availableActions.filter((a) => a.kind !== 'dismiss' && a.kind !== 'watch_offer');
            const send = isDraft ? actions.find((a) => a.kind === 'send_tg') : undefined;
            const originalDraft =
              (m.attachment?.kind === 'draft' ? m.attachment.preview : undefined) ?? m.result?.text;
            const inlineDraft =
              !sent && isDraft
                ? {
                    text: draftEdits[m.id] ?? originalDraft ?? '',
                    changed: draftEdits[m.id] !== undefined && draftEdits[m.id] !== originalDraft,
                    disabled: !!send && (send.sending || busyAction === `${m.id}:${send.id}`),
                    onChange: (text: string) => setDraftEdits((prev) => ({ ...prev, [m.id]: text })),
                    onReset: () => resetDraftEdit(m.id),
                  }
                : undefined;
            const ticketAction =
              m.result?.kind === 'ticket'
                ? m.actions?.find((a) => /^(?:взять|купить|забронировать)(?:\s|$)/i.test(a.label))
                : undefined;
            const inlineActions = actions.filter(
              (a) => a !== ticketAction && !(isDailyDigest && a.kind === 'send_tg'),
            );
            const completed = isDailyDigest
              ? m.actions?.find(
                  (a) => a.done && a.doneText && a.kind !== 'watch_offer' && a.kind !== 'send_tg',
                )
              : (sent ?? m.actions?.find((a) => a.done && a.doneText && a.kind !== 'watch_offer'));
            const draftRecipient = m.result?.recipient;
            const visibleResult =
              m.result?.kind === 'message' && m.attachment?.kind === 'draft' && m.attachment.preview
                ? { ...m.result, text: m.attachment.preview }
                : m.result;
            const legacyDraft =
              m.result?.kind !== 'message' && m.attachment?.kind === 'draft' && m.attachment.preview
                ? { kind: 'message' as const, recipient: m.attachment.title, text: m.attachment.preview }
                : undefined;
            const draftCard = !own && (m.result?.kind === 'message' || !!legacyDraft);
            const body = own ? m.body : bodyWithoutStep(m);
            const firstSentence = !own && /^([^.!?]{1,28}[.!?])(\s+)(.+)/s.exec(body);
            const url = m.attachment?.meta?.url;
            const lastUser = visible
              .slice(0, n)
              .filter((entry) => entry.role === 'user')
              .at(-1);
            const quote =
              m.replyTo &&
              (own || lastUser?.id !== m.replyTo) &&
              visible.find((entry) => entry.id === m.replyTo);
            return (
              <div key={m.id} className="hx-dot__group" data-open={opened} data-continuation={!!continuation}>
                {newBoundary && (
                  <div className="hx-dot__new" ref={divider}>
                    {combineTime
                      ? `Новое · ${dividerCount} · ${digestTime(m.createdAt)}`
                      : `Новое · ${dividerCount}`}
                  </div>
                )}
                {timeBreak && !combineTime && (
                  <div className="hx-dot__time">
                    {isDailyDigest
                      ? digestTime(m.createdAt)
                      : previous &&
                          new Date(previous.createdAt).toDateString() === new Date(m.createdAt).toDateString()
                        ? formatTime(m.createdAt)
                        : formatWake(m.createdAt)}
                  </div>
                )}
                <article
                  id={`dot-message-${m.id}`}
                  data-dot-read-id={m.id}
                  className={`hx-dot__row ${own ? 'hx-dot__row--own' : ''}`}
                  data-importance={m.importance || undefined}
                  data-area={m.area || undefined}
                  data-ctx={panel}
                  data-direct-reply={
                    (!own && previous?.role === 'user' && m.replyTo === previous.id) || undefined
                  }
                  data-selected={selected}
                  data-menu-open={opened}
                  data-thread-active={thread?.root.id === m.id || undefined}
                  tabIndex={0}
                  aria-haspopup="menu"
                  aria-expanded={opened}
                  onKeyDown={(e) => {
                    if (e.target !== e.currentTarget || selection) return;
                    if (e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')) {
                      e.preventDefault();
                      setMenu(m.id);
                    }
                  }}
                  data-swipe-head={head.id}
                  data-swipe-group-head={groupHead || undefined}
                  onClickCapture={(e) => {
                    if (
                      !selection ||
                      e.target instanceof HTMLInputElement ||
                      e.target instanceof HTMLTextAreaElement
                    )
                      return;
                    e.preventDefault();
                    e.stopPropagation();
                    toggleSelection();
                  }}
                  onContextMenu={(e) => {
                    e.preventDefault();
                    if (
                      !selection &&
                      !wheelGesture.current &&
                      !gesture.current?.captured &&
                      !interactive(e.target)
                    )
                      setMenu(m.id);
                  }}
                  onPointerDown={(e) => {
                    if (
                      !e.isPrimary ||
                      e.button !== 0 ||
                      selection ||
                      menu ||
                      wheelGesture.current ||
                      interactive(e.target)
                    )
                      return;
                    resetGesture();
                    resetWheel();
                    const pointerId = e.pointerId;
                    gesture.current = {
                      ...swipeTarget(e.target, e.currentTarget, m),
                      pointerId,
                      x: e.clientX,
                      y: e.clientY,
                      timer:
                        e.pointerType === 'mouse'
                          ? undefined
                          : window.setTimeout(() => {
                              longPress.current = { pointerId };
                              resetGesture();
                              setMenu(m.id);
                            }, 500),
                    };
                  }}
                  onPointerMove={(e) => {
                    const start = gesture.current;
                    if (!start || start.message.id !== m.id || start.pointerId !== e.pointerId) return;
                    const dx = clampSwipe(e.clientX - start.x);
                    const dy = Math.abs(e.clientY - start.y);
                    if (Math.abs(e.clientX - start.x) > 6 || dy > 6) cancelGesture();
                    if (!start.captured && (dy > 40 || (dy > 10 && dy > -dx))) {
                      resetGesture();
                      return;
                    }
                    if (dx < -6 && !start.captured) {
                      e.currentTarget.setPointerCapture(e.pointerId);
                      start.captured = true;
                    }
                    if (start.captured && e.pointerType === 'mouse') window.getSelection()?.removeAllRanges();
                    showSwipe(start, dx);
                  }}
                  onPointerUp={(e) => {
                    const start = gesture.current;
                    if (!start || start.pointerId !== e.pointerId || start.message.id !== m.id) return;
                    resetGesture();
                    if (start.captured || Math.abs(start.y - e.clientY) < 40)
                      commitSwipe(start, clampSwipe(e.clientX - start.x));
                  }}
                  onPointerLeave={(e) => {
                    if (
                      e.pointerType === 'mouse' &&
                      gesture.current?.pointerId === e.pointerId &&
                      !gesture.current.captured
                    )
                      resetGesture();
                  }}
                  onPointerCancel={resetGesture}
                  onLostPointerCapture={(e) => {
                    if (gesture.current?.pointerId === e.pointerId) resetGesture();
                  }}
                >
                  {selection && (
                    <input
                      type="checkbox"
                      aria-label="Выделить сообщение"
                      checked={selected}
                      onChange={(e) =>
                        setSelection(
                          e.target.checked ? [...selection, m.id] : selection.filter((id) => id !== m.id),
                        )
                      }
                    />
                  )}
                  <div
                    className="hx-dot__bubble"
                    data-closed={m.cardAction === 'closed' || undefined}
                    style={m.cardAction === 'closed' ? { opacity: 0.72 } : undefined}
                  >
                    {!own && !isDailyDigest && (!continuation || m.area || (m.importance ?? 0) >= 4) && (
                      <div className="hx-dot__meta" data-swipe-header={groupHead || undefined}>
                        {!continuation && (
                          <span className="hx-dot__author">
                            <MetisMark className="hx-dot__author-mark" />
                            {METIS_RU_NAME}
                          </span>
                        )}
                        {m.area && (
                          <span className="hx-dot__area" data-area={m.area}>
                            {m.area === 'work' ? 'Работа' : 'Жизнь'}
                          </span>
                        )}
                        {(m.importance ?? 0) >= 5 && (
                          <span className="hx-dot__imp" data-level="5">
                            Срочно
                          </span>
                        )}
                        {m.importance === 4 && (
                          <span className="hx-dot__imp" data-level="4">
                            Важно
                          </span>
                        )}
                      </div>
                    )}
                    {quote && (
                      <a className="hx-dot__quote" href={`#dot-message-${quote.id}`}>
                        {quote.body}
                      </a>
                    )}
                    {!own && m.result && (m.result.meeting || m.result.relativeAt) && (
                      <DotLiveHeading result={m.result} />
                    )}
                    {own ? (
                      <p>{m.body}</p>
                    ) : (
                      m.body && (
                        <div
                          className="hx-dot__message-text"
                          data-swipe-header={groupHead || undefined}
                          data-ctx={isDailyDigest && m.result?.sections?.length ? 'start' : undefined}
                        >
                          <Md
                            md={
                              !isDailyDigest &&
                              firstSentence &&
                              /^[\p{L}\p{N} ,–-]+[.!?]$/u.test(firstSentence[1])
                                ? `**${firstSentence[1]}**${firstSentence[2]}${firstSentence[3]}`
                                : body
                            }
                          />
                        </div>
                      )
                    )}
                    {m.telegramSentAt && <span className="hx-dot__muted">Продублировано в Telegram</span>}
                    <div className={draftCard ? 'hx-dot__draft-card' : 'hx-dot__plain'}>
                      {m.result?.kind === 'watch' ? (
                        <WatchResult
                          result={m.result}
                          sources={sources}
                          actions={m.actions ?? []}
                          onToggle={(id, enabled) => changeSource(id, enabled ? 'scout_on' : 'scout_off')}
                          onAccept={async (id) => {
                            await handleAction(m, id);
                          }}
                          onChoice={(choice) => setWatchChoice(m, choice)}
                        />
                      ) : visibleResult ? (
                        <DotResultCard
                          result={visibleResult}
                          inlineDraft={inlineDraft}
                          digestProps={
                            isDailyDigest
                              ? {
                                  messageId: m.id,
                                  actions: m.actions,
                                  busyAction,
                                  draftEdits,
                                  onDraftChange: (key, text) =>
                                    setDraftEdits((prev) => ({ ...prev, [key]: text })),
                                  onDraftReset: resetDraftEdit,
                                  onSendDraft: (act, text, editKey) => {
                                    if (!text.trim()) return;
                                    void handleAction(m, act.id, act.doneText, text).then((ok) => {
                                      if (ok) resetDraftEdit(editKey);
                                    });
                                  },
                                }
                              : undefined
                          }
                          onChoice={(value) => openThread(m, undefined, value)}
                          onTake={
                            visibleResult.kind === 'ticket' && !ticketAction?.done
                              ? () => takeTicket(m, ticketAction?.label)
                              : undefined
                          }
                          onStop={
                            visibleResult.kind === 'process'
                              ? () =>
                                  openThread(
                                    m,
                                    undefined,
                                    `Остановить процесс: ${visibleResult.title || m.body}`,
                                  )
                              : undefined
                          }
                          workerChatId={m.workerChatId}
                          workerMachineId={m.workerMachineId}
                        />
                      ) : m.attachment?.kind === 'doc' && url?.startsWith('https://') ? (
                        <DotResultCard result={{ kind: 'doc', title: m.attachment.title, url }} />
                      ) : (
                        !legacyDraft &&
                        m.attachment && (
                          <button
                            type="button"
                            className="hx-dot__action"
                            onClick={() => openAttachment(m.attachment!)}
                          >
                            {m.attachment.title}
                          </button>
                        )
                      )}
                      {legacyDraft && <DotResultCard result={legacyDraft} inlineDraft={inlineDraft} />}
                      {completed?.kind === 'start_task' && completed.chat ? (
                        <RunnerWork
                          machine={completed.chat.machine as MachineId}
                          conv={completed.chat.conv as ConvId}
                          task={completed.chat.key}
                          area="work"
                          until="Напишу, когда закончу"
                        />
                      ) : (
                        completed && (
                          <span className="hx-dot__done">
                            <Icon name="check" size="sm" />
                            {completed.kind === 'send_tg'
                              ? ['Отправил в Telegram', draftRecipient].filter(Boolean).join(' · ')
                              : completed.doneText}
                          </span>
                        )
                      )}
                      {inlineActions.length > 0 && (
                        <div className="hx-dot__draft-actions">
                          {inlineActions.map((act, index) => (
                            <button
                              key={act.id}
                              type="button"
                              className="hx-dot__action"
                              data-kind={act.kind}
                              data-main={
                                index === 0 && m.result?.kind !== 'ticket' && m.result?.kind !== 'choice'
                              }
                              aria-label={
                                act.kind === 'send_tg' && draftRecipient
                                  ? `Отправить — ${draftRecipient}`
                                  : undefined
                              }
                              disabled={
                                act.sending ||
                                busyAction === `${m.id}:${act.id}` ||
                                (act.kind === 'send_tg' && !inlineDraft?.text.trim())
                              }
                              onClick={() => action(m, act)}
                            >
                              {act.kind === 'send_tg' && <Icon name="send" size="sm" />}
                              {act.kind === 'send_tg' ? 'Отправить' : act.label}
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                    {m.preparedAction && (
                      <div className="hx-dot__prepared" data-testid="dot-prepared-action">
                        <div className="hx-dot__prepared-head">
                          <span>
                            {m.preparedAction.summary ||
                              m.preparedAction.subject ||
                              'Подготовленное действие'}
                          </span>
                          {Boolean(
                            m.preparedAction.recipient ||
                            (typeof m.preparedAction.payload?.chatId === 'string' &&
                              m.preparedAction.payload.chatId.trim() !== ''),
                          ) && (
                            <span className="hx-dot__muted">
                              {m.preparedAction.channel ? `${m.preparedAction.channel} · ` : ''}
                              {m.preparedAction.recipient}
                              {typeof m.preparedAction.payload?.chatId === 'string' &&
                              m.preparedAction.payload.chatId.trim() !== ''
                                ? ` (${m.preparedAction.payload.chatId.trim()})`
                                : ''}
                            </span>
                          )}
                        </div>
                        {m.preparedAction.draftBody && (
                          <p className="hx-dot__prepared-body">{m.preparedAction.draftBody}</p>
                        )}
                        {m.cardAction === 'prepared_confirmed' || m.cardAction === 'prepared_approved' ? (
                          <span className="hx-dot__done">
                            <Icon name="check" size="sm" />
                            {m.cardAction === 'prepared_confirmed' ? 'Отправлено' : 'Черновик подтверждён'}
                          </span>
                        ) : (
                          (() => {
                            const isExecutableTg =
                              (m.preparedAction.kind ?? '').toLowerCase() === 'message' &&
                              (m.preparedAction.channel ?? '').toLowerCase() === 'telegram' &&
                              typeof m.preparedAction.payload?.chatId === 'string' &&
                              m.preparedAction.payload.chatId.trim() !== '';
                            const needsBecVerify =
                              !m.preparedAction.recipientVerified ||
                              (m.preparedAction.riskLevel ?? '').toLowerCase() === 'money_or_access';
                            const verifiedByUser = Boolean(becChecked[m.id]);
                            return (
                              <div className="hx-dot__prepared-confirm">
                                {needsBecVerify && (
                                  <label className="hx-dot__prepared-check">
                                    <input
                                      type="checkbox"
                                      checked={verifiedByUser}
                                      onChange={(e) =>
                                        setBecChecked((prev) => ({ ...prev, [m.id]: e.target.checked }))
                                      }
                                    />
                                    <span className="hx-dot__prepared-warn">
                                      Я проверил(а) получателя и реквизиты по официальному каналу
                                    </span>
                                  </label>
                                )}
                                <div className="hx-dot__draft-actions">
                                  <button
                                    type="button"
                                    className="hx-dot__action"
                                    data-main="true"
                                    disabled={busyPrepared === m.id || (needsBecVerify && !verifiedByUser)}
                                    onClick={() => void confirmPrepared(m, needsBecVerify && verifiedByUser)}
                                  >
                                    {isExecutableTg ? 'Подтвердить и отправить' : 'Подтвердить черновик'}
                                  </button>
                                </div>
                              </div>
                            );
                          })()
                        )}
                      </div>
                    )}
                    {m.tags && m.tags.length > 0 && (
                      <div className="hx-dot__tags" aria-label="Теги карточки">
                        {m.tags.map((ct) => {
                          const meta = cardTagDisplay(ct.tag);
                          return (
                            <button
                              key={ct.id}
                              type="button"
                              className="hx-dot__tagpill"
                              title={`Убрать «${meta.label}»`}
                              onClick={() => void toggleCardTag(m, ct.tag)}
                            >
                              <span>{meta.emoji}</span>
                              <span>{meta.label}</span>
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>
                  {threads.length > 0 && (
                    <div className="hx-dot__thread-lines">
                      {threads.map((item) => {
                        const topic = item.id === m.id ? undefined : Number(item.id.slice(m.id.length + 1));
                        return (
                          <ThreadLine
                            key={item.id}
                            summary={item}
                            topic={topic === undefined ? undefined : m.result?.topics?.[topic]?.title}
                            active={thread?.root.id === m.id && thread.topic === topic}
                            onOpen={() => openThread(m, topic)}
                          />
                        );
                      })}
                    </div>
                  )}
                  {!selection && (
                    <div className="hx-dot__tools">
                      {!own && (
                        <div
                          className="hx-dot__react"
                          data-open={openReactFor === m.id || undefined}
                          aria-label="Реакции и теги"
                        >
                          <button
                            type="button"
                            className="hx-dot__ib hx-dot__react-trigger"
                            aria-label="Добавить реакцию или тег"
                            aria-expanded={openReactFor === m.id}
                            onClick={() => setOpenReactFor((cur) => (cur === m.id ? null : m.id))}
                          >
                            👍
                          </button>
                          <div className="hx-dot__react-tray">
                            {QUICK_CARD_TAGS.map((t) => {
                              const on = m.tags?.some((ct) => ct.tag === t.key) ?? false;
                              return (
                                <button
                                  key={t.key}
                                  type="button"
                                  className="hx-dot__react-btn"
                                  data-active={on || undefined}
                                  title={t.label}
                                  aria-label={t.label}
                                  aria-pressed={on}
                                  onClick={() => {
                                    void toggleCardTag(m, t.key);
                                    setOpenReactFor(null);
                                  }}
                                >
                                  {t.emoji}
                                </button>
                              );
                            })}
                          </div>
                        </div>
                      )}
                      <button
                        className="hx-dot__ib"
                        type="button"
                        aria-label="Ответить"
                        onClick={() => chooseReply(m)}
                      >
                        ↩
                      </button>
                    </div>
                  )}
                  {opened && (
                    <>
                      <button
                        className="hx-dot__scrim"
                        type="button"
                        aria-label="Закрыть меню"
                        onPointerDown={() => {
                          longPress.current = null;
                        }}
                        onClick={() => {
                          const press = longPress.current;
                          if (
                            press &&
                            (press.releasedAt === undefined || performance.now() - press.releasedAt < 300)
                          )
                            return;
                          setMenu(null);
                        }}
                      />
                      <div className="hx-dot__context" aria-label="Действия с сообщением">
                        <button type="button" onClick={() => chooseReply(m)}>
                          Ответить
                        </button>
                        <button
                          type="button"
                          onClick={() => {
                            void writeClipboard(m.body);
                            setMenu(null);
                          }}
                        >
                          Копировать
                        </button>
                        <button type="button" onClick={() => void pin(m)}>
                          {m.pinned ? 'Открепить' : 'Закрепить'}
                        </button>
                        <button
                          type="button"
                          onClick={() => {
                            setSelection([m.id]);
                            setMenu(null);
                          }}
                        >
                          Выделить
                        </button>
                        <button type="button" onClick={() => void open(m)}>
                          Открыть в чате
                        </button>
                        {m.role === 'dot' && (
                          <>
                            <hr />
                            {DOT_FEEDBACK.map((f) => (
                              <button
                                type="button"
                                key={f.key}
                                aria-pressed={m.feedback === f.key}
                                onClick={() => void mark(m, m.feedback === f.key ? null : f.key)}
                              >
                                {m.feedback === f.key ? `✓ ${f.label}` : f.label}
                              </button>
                            ))}
                          </>
                        )}
                        {availableActions.length > 0 && <hr />}
                        {availableActions.map((a) => (
                          <button type="button" key={a.id} onClick={() => action(m, a)}>
                            {a.label}
                          </button>
                        ))}
                      </div>
                    </>
                  )}
                </article>
              </div>
            );
          })}
          {!loading && !error && quietToday && visible.length > 0 && (
            <p className="hx-dot__muted">Сегодня тихо</p>
          )}
          <div ref={endPad} aria-hidden="true" />
        </div>
      </div>
      <footer className="hx-dot__comp hx-dot__column">
        {below.canScroll && (
          <button
            type="button"
            className="hx-dot__down"
            aria-label={below.count ? `Вниз · новых: ${below.count}` : 'Вниз'}
            onClick={() => void jumpToLatest()}
          >
            <Icon name="arrow-down" size="sm" />
            {below.count > 0 && <span>{below.count}</span>}
          </button>
        )}
        {replyTo && (
          <div className="hx-dot__reply">
            <span>
              {typeof replyTo.scope === 'number'
                ? (replyTo.result?.topics?.[replyTo.scope]?.title ?? replyTo.body)
                : replyTo.scope === 'whole'
                  ? replyTo.body.split('\n', 1)[0]
                  : replyTo.body}
            </span>
            <button
              className="hx-dot__ib"
              type="button"
              aria-label="Отменить ответ"
              onClick={() => setReplyTo(null)}
            >
              ×
            </button>
          </div>
        )}
        <ReplyMachine.Provider value={machine}>
          <CardReply
            value={draft}
            onChange={setDraft}
            busy={sending}
            placeholder="Написать Метису…"
            onSend={() => void handleSend()}
            sendLabel="Отправить"
          />
        </ReplyMachine.Provider>
        {actionError && <p role="alert">{actionError}</p>}
      </footer>

      {paneTab === 'detail' && (
        <div className="hx-dot__sheet-layer">
          <button
            className="hx-dot__scrim"
            type="button"
            aria-label="Закрыть лист"
            onClick={() => setPaneTab(null)}
          />
          <aside className="hx-dot__sheet" aria-label="Детали">
            <header>
              <b>{selectedAtt?.title}</b>
              <button
                type="button"
                className="hx-dot__ib"
                aria-label="Закрыть"
                onClick={() => setPaneTab(null)}
              >
                ×
              </button>
            </header>
            <div>
              {selectedAtt?.preview}
              {selectedAtt?.lines?.map((line) => (
                <p key={line}>{line}</p>
              ))}
            </div>
          </aside>
        </div>
      )}
    </div>
  );

  const settingsView = settingsOpen && (
    <section className="hx-dot-settings hx-dot" aria-labelledby="metis-settings-title">
      <div className="hx-dot__column">
        <header className="hx-dot-settings__head">
          <button
            type="button"
            className="hx-dot__ib"
            aria-label="Назад к Метису"
            onClick={() => setPaneTab(null)}
          >
            <Icon name="arrow-left" />
          </button>
          <MetisMark className="hx-dot__head-mark" />
          <h1 id="metis-settings-title">Настройки Метиса</h1>
        </header>
        {actionError && <p role="alert">{actionError}</p>}
        <section className="hx-dot-settings__section">
          <h2>Что отслеживаю</h2>
          <section>
            <h3>Источники</h3>
            {sources.map((source) => (
              <div className="hx-dot__sheet-row" key={source.id}>
                <div>
                  <span>
                    {source.name} · {source.label}
                  </span>
                  {source.broken && <p className="hx-dot__muted">Источник не отвечает</p>}
                </div>
                <button
                  type="button"
                  className="hx-dot__switch"
                  role="switch"
                  aria-label={source.label}
                  aria-checked={source.enabled}
                  onClick={() => void changeSource(source.id, source.enabled ? 'scout_off' : 'scout_on')}
                >
                  <i />
                </button>
                <details>
                  <summary aria-label="Частота опроса">⋯</summary>
                  <button type="button" onClick={() => void changeSource(source.id, 'scout_faster')}>
                    Чаще
                  </button>
                  <button type="button" onClick={() => void changeSource(source.id, 'scout_slower')}>
                    Реже
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setPaneTab(null);
                      setDraft(`Сузь ${source.name}: `);
                    }}
                  >
                    Сузить
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setPaneTab(null);
                      void handleSend(`Перезапусти ${source.name}`, null);
                    }}
                  >
                    Попробовать ещё
                  </button>
                </details>
              </div>
            ))}
          </section>
          <section>
            <h3>Ожидания</h3>
            {watchItems
              .filter((it) => it.kind !== 'routine')
              .map((it) => (
                <div className="hx-dot__sheet-row" key={it.id}>
                  <span>{it.title}</span>
                  {it.expectation && (
                    <button
                      type="button"
                      className="hx-dot__switch"
                      role="switch"
                      aria-label={it.title}
                      aria-checked={!it.paused}
                      onClick={() => void toggleWatch(it)}
                    >
                      <i />
                    </button>
                  )}
                  <details>
                    <summary aria-label="Действия с ожиданием">⋯</summary>
                    <button type="button" onClick={() => void handleRemoveWatch(it.id)}>
                      Отменить
                    </button>
                  </details>
                </div>
              ))}
          </section>
          {pinned.length > 0 && (
            <section>
              <h3>Закреплённое</h3>
              {pinned.map((m) => (
                <div key={m.id} className="hx-dot__pinned">
                  <a href={`#dot-message-${m.id}`} onClick={() => setPaneTab(null)}>
                    {m.body}
                  </a>
                  {m.result && (
                    <DotResultCard
                      result={m.result}
                      onChoice={(value) => {
                        setPaneTab(null);
                        openThread(m, undefined, value);
                      }}
                      workerChatId={m.workerChatId}
                      workerMachineId={m.workerMachineId}
                    />
                  )}
                </div>
              ))}
            </section>
          )}
          <button type="button" onClick={() => void handleTogglePause()}>
            {state?.paused ? 'Включить Метис' : 'Поставить Метис на паузу'}
          </button>

          <button
            type="button"
            className="hx-dot-settings__add"
            onClick={() => {
              setPaneTab(null);
              setDraft('Следи за ');
              requestAnimationFrame(() => {
                document
                  .querySelector<HTMLElement>(
                    '.hx-dot__comp textarea, .hx-dot__comp [contenteditable="true"]',
                  )
                  ?.focus({ preventScroll: true });
              });
            }}
          >
            <Icon name="plus" size="sm" />
            Следить за новым — опиши словами
          </button>
        </section>
        <section className="hx-dot-settings__section">
          <h2>Когда писать</h2>
          <DigestScheduleSettings />
          <SettingsRow label="Тихие часы" value="Не настроены" />
          <SettingsRow label="Дублировать в Telegram" value="Срочное при подключении" />
          <SettingsRow label="Показывать в чёлке" value="Вопросы и подтверждения" />
        </section>
        <section className="hx-dot-settings__section">
          <h2>Что можно без спроса</h2>
          <SettingsRow label="Ставить фокус-блоки в календарь" value="По явному поручению" />
          <SettingsRow label="Вливать и выкатывать после CI" value="По явному поручению" />
          <SettingsRow label="Писать людям" value="Всегда спрашиваю" />
        </section>
        <section className="hx-dot-settings__section">
          <h2>Модель и регулярные задачи</h2>
          <SettingsRow label="Модель для ответов" value="Модель по умолчанию" />
          <h3>Регулярные задачи</h3>
          {watchItems
            .filter((it) => it.kind === 'routine' && !it.id.startsWith('dw_routine_metis_brief_'))
            .map((it) => (
              <div className="hx-dot__sheet-row" key={it.id}>
                <span>{it.title}</span>
                <button
                  type="button"
                  className="hx-dot__switch"
                  role="switch"
                  aria-label={it.title}
                  aria-checked={!it.paused}
                  onClick={() => void toggleWatch(it)}
                >
                  <i />
                </button>
              </div>
            ))}
        </section>
        <section className="hx-dot-settings__section">
          <div className="hx-dot__sheet-row">
            <span>Режим отладки</span>
            <button
              type="button"
              className="hx-dot__switch"
              role="switch"
              aria-label="Режим отладки"
              aria-checked={debugReplay}
              onClick={() => {
                localStorage.setItem('metis-debug-replay', String(!debugReplay));
                setDebugReplay(!debugReplay);
              }}
            >
              <i />
            </button>
          </div>
        </section>
      </div>
    </section>
  );

  return (
    <div className="hx-dot__layout" data-thread-open={!!thread}>
      {feedView}
      {!settingsOpen && !replayId && (
        <ConnectedDotRail
          key={railScope}
          machine={machine}
          scope={railScope}
          rail={rail}
          railFailed={railFailed}
          selectedDate={railDate}
          onChangeDate={setRailDate}
          onOpenMessage={openRailMessage}
          onDismissAlert={dismissRailAlert}
          onSnoozeAlert={snoozeRailAlert}
        />
      )}
      {settingsView}
      {replayId && <ReplayView key={replayId} id={replayId} onClose={() => openReplay(null)} />}
      <SwipeHint marker={swipeMarker} ring={swipeRing} />
      {thread && (
        <>
          <button
            type="button"
            className="hx-dot__thread-backdrop"
            aria-label="Закрыть тред и вернуться к ленте"
            tabIndex={-1}
            onClick={closeThread}
          />
          <DotThreadPanel
            key={thread.topic === undefined ? thread.root.id : `${thread.root.id}:${thread.topic}`}
            root={thread.root}
            topic={thread.topic}
            answer={thread.answer}
            whole={thread.whole}
            entries={thread.entries}
            count={
              state?.threads?.find(
                ({ id }) =>
                  id === (thread.topic === undefined ? thread.root.id : `${thread.root.id}:${thread.topic}`),
              )?.count ?? 0
            }
            onClose={closeThread}
          />
        </>
      )}
    </div>
  );
};

export default DotPage;
