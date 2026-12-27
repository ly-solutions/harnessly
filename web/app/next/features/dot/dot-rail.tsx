import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type MouseEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';
import { createPortal } from 'react-dom';
import type {
  IDotRail,
  IDotRoutine,
  IDotRoutineRun,
  IRailAlert,
  IRailArtifact,
  IRailLink,
  IRailPerson,
} from '@/next/features/dot/api';
import { runKind, safeHref as safeReportUrl } from '@/next/features/routines/presentation';
import Icon from '@/next/ui/icon';
import '@/next/features/dot/dot-rail.css';

/** A row that is pressed like a button and holds buttons of its own: their clicks and keys are not the row's. */
const PRESSABLE = {
  role: 'button',
  tabIndex: 0,
  onKeyDown: (e: ReactKeyboardEvent<HTMLElement>) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    if ((e.target as Element).closest('button, a, [role="button"]') !== e.currentTarget) return;
    e.preventDefault();
    e.currentTarget.click();
  },
};

const FOLD_STORAGE_KEY = 'hx-dot-rail-fold';
const CRON_READ_STORAGE_KEY = 'hx-dot-cron-read';

type TTipKind = 'alert' | 'meet' | 'task' | 'doc' | 'find';

interface ITipData {
  id: string;
  kind: TTipKind;
  title: string;
  sub: string;
  text?: string;
  link?: IRailLink;
  people?: IRailPerson[];
  artifacts?: IRailArtifact[];
  alertCaseId?: string;
}

interface IActiveTip {
  data: ITipData;
  top: number;
  beak: number;
  right: number;
  state: 'open' | 'closing';
}

interface ICronTarget {
  ruleId: string;
  run?: IDotRoutineRun;
  read: boolean;
}

interface ICronCard extends ICronTarget {
  name: string;
  line: string;
  warn: boolean;
  sub: string;
  text?: string;
  artifacts?: IRailArtifact[];
  atMs: number;
}

interface ICronHistRow extends ICronTarget {
  id: string;
  name: string;
  time: string;
  line: string;
  warn: boolean;
  tip: ITipData;
}

interface ICronHistGroup {
  title: string;
  rows: ICronHistRow[];
}

export interface IDotRailProps {
  /** The parent remounts this rail when its account or machine changes. */
  storageScope?: string | null;
  rail: IDotRail | null;
  /** The day could not be read: said so, never «a free day». */
  railFailed?: boolean;
  /** null until the first answer: said so, never «no routines». */
  routines: IDotRoutine[] | null;
  runs: IDotRoutineRun[];
  /** The routines could not be read: said so, never «no routines». */
  routinesFailed?: boolean;
  /** One or more histories are limited to the statuses in the list. */
  runsFailed?: boolean;
  selectedDate?: string | null;
  onChangeDate?: (date: string | null) => void;
  onOpenMessage: (messageId: string) => void;
  onOpenRunChat?: (machineId: string, conversationId: string) => boolean | void;
  onOpenRoutine?: (id: string, run?: string) => void;
  /** Resolves with whether it was done; the page has said why not. */
  onDismissAlert: (caseId: string) => Promise<boolean>;
  onSnoozeAlert: (caseId: string, until: number) => Promise<boolean>;
}

const KIND_META: Record<TTipKind, { label: string; tone: string }> = {
  alert: { label: 'Алерт', tone: 'bad' },
  meet: { label: 'Встреча', tone: 'meet' },
  task: { label: 'Задача', tone: 'task' },
  doc: { label: 'Документ', tone: 'doc' },
  find: { label: 'Находка', tone: 'warn' },
};

const mskTimeFmt = new Intl.DateTimeFormat('ru-RU', {
  timeZone: 'Europe/Moscow',
  hour: '2-digit',
  minute: '2-digit',
});
const mskWeekdayTimeFmt = new Intl.DateTimeFormat('ru-RU', {
  timeZone: 'Europe/Moscow',
  weekday: 'short',
  hour: '2-digit',
  minute: '2-digit',
});
const mskDayKeyFmt = new Intl.DateTimeFormat('en-CA', {
  timeZone: 'Europe/Moscow',
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
});
const mskDateLabelFmt = new Intl.DateTimeFormat('ru-RU', {
  timeZone: 'Europe/Moscow',
  day: 'numeric',
  month: 'long',
});

function safeHref(raw?: string): string | null {
  if (!raw) return null;
  const s = raw.trim();
  if (s.startsWith('/') || s.startsWith('https://') || s.startsWith('http://')) return s;
  return null;
}

function formatElapsed(ms: number): string {
  if (ms < 60_000) return '1 мин';
  const mins = Math.floor(ms / 60_000);
  if (mins < 60) return `${mins} мин`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours} ч`;
  return `${Math.floor(hours / 24)} д`;
}

function readJsonRecord<T>(key: string): Record<string, T> {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? (parsed as Record<string, T>)
      : {};
  } catch {
    return {};
  }
}

function writeJsonRecord<T>(key: string, value: Record<string, T>) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    // Ignore storage quota / private mode errors.
  }
}

function nextMorningMoscowMs(nowMs: number): number {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Europe/Moscow',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(new Date(nowMs));
  const y = Number(parts.find((p) => p.type === 'year')?.value ?? 2026);
  const m = Number(parts.find((p) => p.type === 'month')?.value ?? 1);
  const d = Number(parts.find((p) => p.type === 'day')?.value ?? 1);
  // 09:00 MSK = 06:00 UTC next day.
  return Date.UTC(y, m - 1, d + 1, 6, 0, 0);
}

function dayGroupLabel(ms: number, nowMs: number): string {
  const key = mskDayKeyFmt.format(ms);
  if (key === mskDayKeyFmt.format(nowMs)) return 'Сегодня';
  if (key === mskDayKeyFmt.format(nowMs - 86_400_000)) return 'Вчера';
  return mskDateLabelFmt.format(ms);
}

function relativeDayTime(ms: number, nowMs: number): string {
  const day = dayGroupLabel(ms, nowMs).toLowerCase();
  return `${day} ${mskTimeFmt.format(ms)}`;
}

function personHash(name: string): number {
  if (!name) return 0;
  return (name.charCodeAt(0) + name.length) % 5;
}

const runLabels = {
  ok: 'Готово',
  quiet: 'Без изменений',
  failed: 'Ошибка запуска',
  review: 'Нужна проверка',
  skipped: 'Пропуск',
  running: 'Выполняется',
  queued: 'В очереди',
};

function parseRunSummary(run: IDotRoutineRun): {
  kind: ReturnType<typeof runKind>;
  line: string;
  body?: string;
  warn: boolean;
  artifacts?: IRailArtifact[];
} {
  const res = run.result;
  const kind = runKind(run);
  const summary = res?.summary?.trim() || run.summary?.trim();
  const error = run.errorHint?.trim() || res?.error?.trim() || run.error?.trim();
  const normal = kind === 'ok' || kind === 'quiet';
  const warn = kind === 'failed' || kind === 'review' || Boolean(error);
  const body = [...new Set([error, summary, res?.body?.trim()].filter(Boolean))].join('\n\n');
  const line =
    normal && !warn
      ? body || runLabels[kind]
      : [normal ? runLabels.failed : runLabels[kind], error || summary].filter(Boolean).join(' · ');
  const artifacts: IRailArtifact[] | undefined = Array.isArray(res?.artifacts)
    ? res.artifacts.map((a) => ({ title: a.title, meta: a.meta || a.kind, url: safeReportUrl(a.url) }))
    : undefined;
  return {
    kind,
    line: line.split(/\r?\n/, 1)[0],
    body: body || undefined,
    warn,
    artifacts,
  };
}

const nextStart = (r: IDotRoutine) => {
  const at = Date.parse(r.next?.[0] ?? '');
  return Number.isFinite(at) ? at : Infinity;
};

function shiftDayKey(dayKey: string, deltaDays: number): string {
  const parts = dayKey.split('-').map(Number);
  if (parts.length !== 3 || parts.some((n) => Number.isNaN(n))) return dayKey;
  const d = new Date(Date.UTC(parts[0], parts[1] - 1, parts[2] + deltaDays));
  const y = d.getUTCFullYear();
  const m = String(d.getUTCMonth() + 1).padStart(2, '0');
  const day = String(d.getUTCDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

function dayKeyInTZ(ms: number, tz?: string): string {
  try {
    return new Intl.DateTimeFormat('en-CA', {
      timeZone: tz || 'Europe/Moscow',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).format(ms);
  } catch {
    return mskDayKeyFmt.format(ms);
  }
}

function railDayHeading(dayKey: string, nowMs: number, tz?: string): string {
  const todayKey = dayKeyInTZ(nowMs, tz);
  if (!dayKey || dayKey === todayKey) return 'Сегодня';
  if (dayKey === shiftDayKey(todayKey, -1)) return 'Вчера';
  if (dayKey === shiftDayKey(todayKey, 1)) return 'Завтра';
  const parts = dayKey.split('-').map(Number);
  if (parts.length === 3 && !parts.some((n) => Number.isNaN(n))) {
    return mskDateLabelFmt.format(Date.UTC(parts[0], parts[1] - 1, parts[2], 12, 0, 0));
  }
  return dayKey;
}

const NO_ROUTINES: IDotRoutine[] = [];

export function DotRail({
  storageScope,
  rail,
  railFailed = false,
  routines: loadedRoutines,
  runs,
  routinesFailed = false,
  runsFailed = false,
  selectedDate,
  onChangeDate,
  onOpenMessage,
  onOpenRunChat,
  onOpenRoutine,
  onDismissAlert,
  onSnoozeAlert,
}: IDotRailProps) {
  const routines = loadedRoutines ?? NO_ROUTINES;
  const foldKey = storageScope ? `${FOLD_STORAGE_KEY}:${storageScope}` : FOLD_STORAGE_KEY;
  const readKey = storageScope ? `${CRON_READ_STORAGE_KEY}:${storageScope}` : CRON_READ_STORAGE_KEY;
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [folded, setFolded] = useState<Record<string, boolean>>(() => readJsonRecord<boolean>(foldKey));
  const [crHist, setCrHist] = useState(false);
  const [crRead, setCrRead] = useState<Record<string, boolean>>(() => readJsonRecord<boolean>(readKey));
  const [tip, setTip] = useState<IActiveTip | null>(null);
  const [toast, setToast] = useState<string | null>(null);

  const tlRef = useRef<HTMLDivElement>(null);
  const tlNowRef = useRef<HTMLDivElement>(null);
  const crvRef = useRef<HTMLDivElement>(null);
  const historyAnchor = useRef<{ id: string; top: number } | null>(null);
  const tlInRef = useRef(false);
  const tlTimerRef = useRef<number | null>(null);
  const tlAnimRef = useRef<number | null>(null);
  const tipTimerRef = useRef<number | null>(null);
  const tipOpenRef = useRef(false);
  const toastTimerRef = useRef<number | null>(null);

  useEffect(() => {
    tipOpenRef.current = tip !== null;
  }, [tip]);

  // Refresh elapsed alert durations once a minute.
  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 60_000);
    return () => window.clearInterval(id);
  }, []);

  // Clear timers on unmount.
  useEffect(
    () => () => {
      if (tlTimerRef.current !== null) window.clearTimeout(tlTimerRef.current);
      if (tlAnimRef.current !== null) window.clearTimeout(tlAnimRef.current);
      if (tipTimerRef.current !== null) window.clearTimeout(tipTimerRef.current);
      if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current);
    },
    [],
  );

  // Close hover hint on Escape.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setTip(null);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const flash = useCallback((message: string) => {
    setToast(message);
    if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current);
    toastTimerRef.current = window.setTimeout(() => setToast(null), 2600);
  }, []);

  const toggleFold = useCallback(
    (key: string) => {
      setFolded((prev) => {
        const next = { ...prev, [key]: !prev[key] };
        writeJsonRecord(foldKey, next);
        return next;
      });
    },
    [foldKey],
  );

  const tipClose = useCallback((immediate = false) => {
    if (tipTimerRef.current !== null) window.clearTimeout(tipTimerRef.current);
    tipTimerRef.current = window.setTimeout(
      () => {
        setTip((cur) => (cur ? { ...cur, state: 'closing' } : null));
        tipTimerRef.current = window.setTimeout(() => setTip(null), 140);
      },
      immediate ? 0 : 220,
    );
  }, []);

  const tipKeep = useCallback(() => {
    if (tipTimerRef.current !== null) window.clearTimeout(tipTimerRef.current);
  }, []);

  const tipOpen = useCallback((data: ITipData, ev: MouseEvent<HTMLElement>) => {
    if (tipTimerRef.current !== null) window.clearTimeout(tipTimerRef.current);
    const row = ev.currentTarget;
    const r = row.getBoundingClientRect();
    const railEl = row.closest('.hx-dot__rail');
    const rr = railEl ? railEl.getBoundingClientRect() : r;
    const center = r.top + r.height / 2;
    const top = Math.max(8, Math.min(center - 26, window.innerHeight - 280));
    const beak = Math.max(18, Math.min(center - top, 220));
    const right = Math.max(12, window.innerWidth - rr.left + 12);
    const delay = tipOpenRef.current ? 90 : 350;
    tipTimerRef.current = window.setTimeout(() => {
      setTip({ data, top, beak, right, state: 'open' });
    }, delay);
  }, []);

  // Auto-return timeline «Сегодня» to current slot 4s after pointer leaves and hint closes.
  const tlHome = useCallback((smooth: boolean) => {
    const box = tlRef.current;
    const nowEl = tlNowRef.current;
    if (!box || !nowEl) return;
    const targetTop = nowEl.offsetTop + nowEl.offsetHeight / 2 - box.clientHeight * 0.4;
    const to = Math.max(0, Math.min(targetTop, box.scrollHeight - box.clientHeight));
    const from = box.scrollTop;
    if (tlAnimRef.current !== null) window.clearTimeout(tlAnimRef.current);
    if (!smooth || Math.abs(to - from) < 2) {
      box.scrollTop = to;
      return;
    }
    const start = performance.now();
    const duration = 700;
    const step = () => {
      const k = Math.min(1, (performance.now() - start) / duration);
      const ease = 1 - Math.pow(1 - k, 3);
      box.scrollTop = from + (to - from) * ease;
      if (k < 1 && !tlInRef.current) {
        tlAnimRef.current = window.setTimeout(step, 16);
      }
    };
    tlAnimRef.current = window.setTimeout(step, 16);
  }, []);

  const tlArm = useCallback(() => {
    const schedule = () => {
      if (tlTimerRef.current !== null) window.clearTimeout(tlTimerRef.current);
      if (tlInRef.current) return;
      tlTimerRef.current = window.setTimeout(() => {
        if (tlInRef.current || tipOpenRef.current) {
          schedule();
        } else {
          tlHome(true);
        }
      }, 4000);
    };
    schedule();
  }, [tlHome]);

  const alerts = useMemo(() => rail?.alerts ?? [], [rail]);
  // The answer for another day is not this day's: until its own comes the island says so.
  const dayLoaded = !!rail && (selectedDate ? rail.date === selectedDate : rail.isToday !== false);
  const today = useMemo(() => (dayLoaded ? (rail?.today ?? []) : []), [dayLoaded, rail]);

  // Index of the row that «Сегодня» centers on: `now` row, else first non-past row.
  const todayAnchorIndex = useMemo(() => {
    const nowIdx = today.findIndex((item) => item.kind === 'now');
    if (nowIdx >= 0) return nowIdx;
    const nextIdx = today.findIndex((item) => !item.past);
    return nextIdx >= 0 ? nextIdx : Math.max(0, today.length - 1);
  }, [today]);

  useEffect(() => {
    const t = window.setTimeout(() => tlHome(false), 80);
    return () => window.clearTimeout(t);
  }, [today.length, todayAnchorIndex, tlHome]);

  // Build «Регулярные задачи» main cards & history groups from real hub routines & runs.
  const { cronCards, cronGroups, pendingCount } = useMemo(() => {
    const ruleById = new Map<string, IDotRoutine>();
    for (const r of routines) ruleById.set(r.id, r);

    const latestByRule = new Map<string, IDotRoutineRun>();
    const activeRuns: IDotRoutineRun[] = [];
    const finishedRuns: IDotRoutineRun[] = [];

    const sortedRuns = [...runs].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt));
    for (const run of sortedRuns) {
      if (!ruleById.has(run.ruleId)) continue;
      const kind = runKind(run);
      if (!latestByRule.has(run.ruleId)) latestByRule.set(run.ruleId, run);
      if (kind === 'running' || kind === 'queued') activeRuns.push(run);
      else finishedRuns.push(run);
    }

    const cards: ICronCard[] = [];
    for (const [ruleId, run] of latestByRule.entries()) {
      const rule = ruleById.get(ruleId);
      const name = rule?.name ?? 'Регулярная задача';
      const parsed = parseRunSummary(run);
      const atMs = Date.parse(run.createdAt);
      cards.push({
        run,
        ruleId,
        name,
        line: rule?.enabled ? parsed.line : `На паузе · ${parsed.line}`,
        warn: parsed.warn,
        sub: relativeDayTime(atMs, nowMs),
        text: parsed.body,
        artifacts: parsed.artifacts,
        read:
          parsed.kind === 'running' ||
          parsed.kind === 'queued' ||
          parsed.kind === 'skipped' ||
          !!crRead[run.id],
        atMs,
      });
    }
    cards.sort((a, b) => {
      if (a.read !== b.read) return a.read ? 1 : -1;
      return b.atMs - a.atMs;
    });
    // Paused and event-driven rules can legitimately have no start time and no history.
    const unshown = routines
      .filter((r) => !latestByRule.has(r.id))
      .sort((a, b) => Number(b.enabled) - Number(a.enabled) || nextStart(a) - nextStart(b));
    for (const r of unshown) {
      const nextMs = nextStart(r);
      const nextLabel = Number.isFinite(nextMs) ? mskWeekdayTimeFmt.format(nextMs) : '';
      const words = r.routine?.words?.trim();
      const state = !r.enabled
        ? 'На паузе'
        : nextLabel
          ? `Следующий запуск: ${nextLabel}`
          : r.routine?.workflow?.listen || (r.trigger?.source && r.trigger.source !== 'schedule')
            ? 'Ждёт события'
            : 'Нет данных о следующем запуске';
      cards.push({
        ruleId: r.id,
        name: r.name,
        line: !r.enabled
          ? [state, r.pausedReason].filter(Boolean).join(' · ')
          : words
            ? [words, nextLabel].filter(Boolean).join(' · ')
            : state,
        warn: Boolean(r.pausedReason),
        sub: state,
        text: r.pausedReason || words,
        atMs: Number.isFinite(nextMs) ? nextMs : nowMs,
        read: true,
      });
    }

    // History groups: «В работе» (active runs + upcoming scheduled routines), then by Moscow day.
    const groups: ICronHistGroup[] = [];
    const inFlightRows: ICronHistRow[] = [];
    const activeRuleIds = new Set<string>();
    for (const run of activeRuns) {
      activeRuleIds.add(run.ruleId);
      const rule = ruleById.get(run.ruleId);
      const name = rule?.name ?? 'Регулярная задача';
      const atMs = Date.parse(run.createdAt) || nowMs;
      const parsed = parseRunSummary(run);
      const started = `${parsed.kind === 'queued' ? 'В очереди' : 'Идёт'} с ${mskTimeFmt.format(atMs)}`;
      inFlightRows.push({
        id: `run:${run.id}`,
        ruleId: run.ruleId,
        run,
        name,
        time: mskTimeFmt.format(atMs),
        line: parsed.line,
        warn: parsed.warn,
        read: true,
        tip: {
          id: `run:${run.id}`,
          kind: 'task',
          title: name,
          sub: started,
          text: parsed.body,
        },
      });
    }
    const scheduledRoutines = routines
      .filter((r) => r.enabled && !activeRuleIds.has(r.id) && Number.isFinite(nextStart(r)))
      .sort((a, b) => nextStart(a) - nextStart(b));
    for (const r of scheduledRoutines.slice(0, 6)) {
      const nextLabel = mskWeekdayTimeFmt.format(nextStart(r));
      inFlightRows.push({
        id: `next:${r.id}`,
        ruleId: r.id,
        name: r.name,
        time: nextLabel,
        line: r.routine?.words || 'Ждёт запуска',
        warn: false,
        read: true,
        tip: {
          id: `next:${r.id}`,
          kind: 'task',
          title: r.name,
          sub: `Запустится ${nextLabel}`,
          text: r.routine?.words || 'Регулярная задача ждёт следующего запуска по расписанию.',
        },
      });
    }
    if (inFlightRows.length > 0) {
      groups.push({ title: 'В работе', rows: inFlightRows });
    }

    const byDay = new Map<string, ICronHistRow[]>();
    for (const run of finishedRuns.slice(0, 20)) {
      const rule = ruleById.get(run.ruleId);
      const name = rule?.name ?? 'Регулярная задача';
      const parsed = parseRunSummary(run);
      // The list only has createdAt. Loading a report finished after midnight must not move this row.
      const atMs = Date.parse(run.createdAt);
      const dayTitle = dayGroupLabel(atMs, nowMs);
      const rows = byDay.get(dayTitle) ?? [];
      rows.push({
        id: `hist:${run.id}`,
        ruleId: run.ruleId,
        run,
        name,
        time: mskTimeFmt.format(atMs),
        line: parsed.line,
        warn: parsed.warn,
        read: parsed.kind === 'skipped' || !!crRead[run.id],
        tip: {
          id: `hist:${run.id}`,
          kind: parsed.warn ? 'find' : 'doc',
          title: name,
          sub: relativeDayTime(atMs, nowMs),
          text: parsed.body,
          artifacts: parsed.artifacts,
        },
      });
      byDay.set(dayTitle, rows);
    }
    for (const [title, rows] of byDay.entries()) {
      groups.push({ title, rows });
    }

    return {
      cronCards: cards.slice(0, 12),
      cronGroups: groups,
      pendingCount: inFlightRows.length,
    };
  }, [routines, runs, crRead, nowMs]);

  const showHistory = crHist && cronGroups.length > 0;
  const routineNotice = routinesFailed
    ? routines.length
      ? 'Не удалось обновить задачи. Показаны предыдущие данные.'
      : 'Не удалось загрузить регулярные задачи'
    : runsFailed
      ? 'Не удалось загрузить всю историю запусков'
      : null;
  // Keep the two-pane routines slider height synced with the active pane.
  useLayoutEffect(() => {
    const v = crvRef.current;
    if (!v) return;
    const pane = v.querySelector<HTMLElement>(showHistory ? '[data-pane="hist"]' : '[data-pane="main"]');
    if (pane) v.style.height = `${pane.offsetHeight}px`;
    const anchor = historyAnchor.current;
    const history = pane?.querySelector<HTMLElement>('.hx-dot-crh');
    if (!history || !anchor) return;
    const row = Array.from(history.querySelectorAll<HTMLElement>('[data-history-id]')).find(
      (item) => item.dataset.historyId === anchor.id,
    );
    if (row)
      history.scrollTop += row.getBoundingClientRect().top - history.getBoundingClientRect().top - anchor.top;
    else historyAnchor.current = null;
  }, [showHistory, cronCards, cronGroups, folded.cron]);

  const openArtifact = useCallback(
    (art: IRailArtifact) => {
      tipClose(true);
      const href = safeHref(art.url);
      if (href) {
        window.open(href, '_blank', 'noopener,noreferrer');
        return;
      }
      if (art.messageId) {
        onOpenMessage(art.messageId);
      }
    },
    [onOpenMessage, tipClose],
  );

  const handleAlertDrop = useCallback(
    (alert: IRailAlert, ev: MouseEvent) => {
      ev.stopPropagation();
      tipClose(true);
      void onDismissAlert(alert.caseId).then((ok) => {
        if (ok) flash('Убрал из алертов — Метис запомнит, что такое не горит');
      });
    },
    [flash, onDismissAlert, tipClose],
  );

  const handleAlertSnooze = useCallback(
    (caseId: string, minutes: number) => {
      const now = Date.now();
      const until = minutes > 0 ? now + minutes * 60_000 : nextMorningMoscowMs(now);
      const label = minutes > 0 ? `в ${mskTimeFmt.format(until)}` : 'завтра в 09:00';
      tipClose(true);
      void onSnoozeAlert(caseId, until).then((ok) => {
        if (ok) flash(`Напомню ${label}, если ещё будет гореть`);
      });
    },
    [flash, onSnoozeAlert, tipClose],
  );

  const handleCronClick = useCallback(
    ({ ruleId, run, read }: ICronTarget) => {
      tipClose(true);
      if (run && !read) {
        const v = crvRef.current;
        const before: Record<string, number> = {};
        if (v) {
          v.querySelectorAll<HTMLElement>('[data-pane="main"] .hx-dot-cr[data-id]').forEach((el) => {
            if (el.dataset.id) before[el.dataset.id] = el.getBoundingClientRect().top;
          });
        }
        const nextRead = { ...crRead, [run.id]: true };
        writeJsonRecord(readKey, nextRead);
        setCrRead(nextRead);
        requestAnimationFrame(() => {
          if (!v) return;
          v.querySelectorAll<HTMLElement>('[data-pane="main"] .hx-dot-cr[data-id]').forEach((el) => {
            const id = el.dataset.id;
            if (!id || before[id] === undefined) return;
            const delta = before[id] - el.getBoundingClientRect().top;
            if (delta && typeof el.animate === 'function') {
              el.animate([{ transform: `translateY(${delta}px)` }, { transform: 'none' }], {
                duration: 460,
                easing: 'cubic-bezier(.2,.8,.2,1)',
              });
            }
          });
        });
      }
      const artifacts = run?.result?.artifacts;
      const firstHref = Array.isArray(artifacts) && artifacts.map((a) => safeReportUrl(a.url)).find(Boolean);
      if (
        run?.machineId &&
        run.conversationId &&
        onOpenRunChat &&
        onOpenRunChat(run.machineId, run.conversationId) !== false
      )
        return;
      // A workflow session is a group of runs, not a chat id. Open the selected turn's report.
      if (firstHref && !run?.sessionId && !run?.conversationId) {
        window.open(firstHref, '_blank', 'noopener,noreferrer');
      } else {
        onOpenRoutine?.(ruleId, run?.id);
      }
    },
    [crRead, readKey, onOpenRunChat, onOpenRoutine, tipClose],
  );

  const railTZ = rail?.tz || 'Europe/Moscow';
  const todayDayKey = dayKeyInTZ(nowMs, railTZ);
  const activeDayKey = selectedDate || (dayLoaded && rail?.date) || todayDayKey;
  const isTodayView = dayLoaded
    ? (rail?.isToday ?? activeDayKey === todayDayKey)
    : activeDayKey === todayDayKey;
  const dayHeading = railDayHeading(activeDayKey, nowMs, railTZ);

  const stepDay = useCallback(
    (delta: number) => {
      if (!onChangeDate) return;
      const next = shiftDayKey(activeDayKey, delta);
      onChangeDate(next === todayDayKey ? null : next);
    },
    [activeDayKey, onChangeDate, todayDayKey],
  );

  return (
    <>
      <aside className="hx-dot__rail" aria-label="Фокус" data-testid="dot-rail">
        {alerts.length > 0 && (
          <section className="hx-dot-rw hx-dot-al" aria-label="Алерты">
            <div className="hx-dot-al__h">
              <i className="hx-dot-al__p" aria-hidden="true" />
              <b>Алерты</b>
              <span className="hx-dot-rw__n">{alerts.length}</span>
            </div>
            <div className="hx-dot-rw__b">
              {alerts.map((al) => {
                const dur = al.startedAt > 0 ? formatElapsed(nowMs - al.startedAt) : '';
                const tipData: ITipData = {
                  id: `al:${al.caseId}`,
                  kind: 'alert',
                  title: al.title,
                  sub: al.sub,
                  text: al.text,
                  artifacts: al.artifacts,
                  alertCaseId: al.caseId,
                };
                return (
                  <div
                    key={al.caseId}
                    className="hx-dot-al__r"
                    {...PRESSABLE}
                    onClick={() => {
                      tipClose(true);
                      if (al.cardMessageId) onOpenMessage(al.cardMessageId);
                    }}
                    onMouseEnter={(e) => tipOpen(tipData, e)}
                    onMouseLeave={() => tipClose(false)}
                  >
                    <span className="hx-dot-al__x">{al.title}</span>
                    {dur && <span className="hx-dot-al__d">{dur}</span>}
                    <button
                      type="button"
                      className="hx-dot-al__no"
                      title="Не так важно — убрать из алертов"
                      onClick={(e) => handleAlertDrop(al, e)}
                    >
                      Не важно
                    </button>
                  </div>
                );
              })}
            </div>
          </section>
        )}

        <section className="hx-dot-rw" data-folded={folded.day || undefined} aria-label={dayHeading}>
          <div className="hx-dot-rw__hrow">
            <button
              type="button"
              className="hx-dot-rw__h hx-dot-rw__h--flex"
              aria-expanded={!folded.day}
              onClick={() => toggleFold('day')}
            >
              <Icon name="clock" size="sm" />
              <b>{dayHeading}</b>
            </button>
            {onChangeDate && (
              <div className="hx-dot-rw__nav" role="group" aria-label="Переключить день">
                <button
                  type="button"
                  className="hx-dot-rw__navbtn"
                  title="Предыдущий день"
                  aria-label="Предыдущий день"
                  onClick={() => stepDay(-1)}
                >
                  ‹
                </button>
                {!isTodayView && (
                  <button
                    type="button"
                    className="hx-dot-rw__navbtn hx-dot-rw__navbtn--today"
                    title="Вернуться к сегодня"
                    onClick={() => onChangeDate(null)}
                  >
                    •
                  </button>
                )}
                <button
                  type="button"
                  className="hx-dot-rw__navbtn"
                  title="Следующий день"
                  aria-label="Следующий день"
                  onClick={() => stepDay(1)}
                >
                  ›
                </button>
              </div>
            )}
            <button
              type="button"
              className="hx-dot-rw__chbtn"
              aria-label={folded.day ? 'Развернуть' : 'Свернуть'}
              onClick={() => toggleFold('day')}
            >
              <Icon name="chevron-down" size="sm" className="hx-dot-rw__ch" />
            </button>
          </div>
          <div className="hx-dot-rw__b" inert={folded.day || undefined}>
            {rail?.calendarPartial && (
              <p className="hx-dot-rw__partial" data-testid="rail-calendar-partial">
                Календарь не авторизован — показаны события из чатов и дел
              </p>
            )}
            {today.length === 0 ? (
              <p className="hx-dot-rw__q">
                {railFailed && !dayLoaded
                  ? 'Не удалось загрузить день'
                  : !dayLoaded
                    ? 'Загрузка…'
                    : isTodayView
                      ? 'Сегодня пока свободно'
                      : 'На этот день ничего не записано'}
              </p>
            ) : (
              <div
                className="hx-dot-tl"
                ref={tlRef}
                onMouseEnter={() => {
                  tlInRef.current = true;
                  if (tlTimerRef.current !== null) window.clearTimeout(tlTimerRef.current);
                }}
                onMouseLeave={() => {
                  tlInRef.current = false;
                  tlArm();
                }}
                onScroll={() => {
                  if (!tlInRef.current) tlArm();
                }}
              >
                <div className="hx-dot-tl__in">
                  {today.map((item, idx) => {
                    const tipData: ITipData = {
                      id: item.id,
                      kind: item.kind === 'ev' ? 'meet' : 'task',
                      title: item.title,
                      sub: item.sub,
                      text: item.text,
                      link: item.link,
                      people: item.people,
                      artifacts: item.artifacts,
                    };
                    const isAnchor = idx === todayAnchorIndex;
                    return (
                      <div
                        key={item.id}
                        ref={isAnchor ? tlNowRef : undefined}
                        className="hx-dot-tl__r"
                        data-k={item.kind}
                        data-past={item.past || undefined}
                        data-done={item.done || undefined}
                        {...PRESSABLE}
                        onClick={() => {
                          tipClose(true);
                          if (item.messageId) {
                            onOpenMessage(item.messageId);
                          } else if (item.link) {
                            const href = safeHref(item.link.url);
                            if (href) window.open(href, '_blank', 'noopener,noreferrer');
                          }
                        }}
                        onMouseEnter={(e) => tipOpen(tipData, e)}
                        onMouseLeave={() => tipClose(false)}
                      >
                        <span className="hx-dot-tl__t">{item.time || ''}</span>
                        <i className="hx-dot-tl__m" aria-hidden="true" />
                        <span className="hx-dot-tl__x">{item.title}</span>
                        {item.duration && <span className="hx-dot-tl__d">{item.duration}</span>}
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        </section>

        <section className="hx-dot-rw" data-folded={folded.cron || undefined} aria-label="Регулярные задачи">
          <button
            type="button"
            className="hx-dot-rw__h"
            aria-expanded={!folded.cron}
            onClick={() => toggleFold('cron')}
          >
            <Icon name="history" size="sm" />
            <b>Регулярные задачи</b>
            <Icon name="chevron-down" size="sm" className="hx-dot-rw__ch" />
          </button>
          <div className="hx-dot-rw__b" inert={folded.cron || undefined}>
            {routineNotice && (
              <p className="hx-dot-rw__q" role="status">
                {routineNotice}
              </p>
            )}
            {routines.length === 0 ? (
              !routineNotice && (
                <p className="hx-dot-rw__q">{loadedRoutines ? 'Регулярных задач пока нет' : 'Загрузка…'}</p>
              )
            ) : (
              <div className="hx-dot-crv" ref={crvRef} data-hist={showHistory || undefined}>
                <div className="hx-dot-crv__track">
                  <div className="hx-dot-crv__pane" data-pane="main" inert={showHistory}>
                    {cronCards.map((c) => {
                      const tipData: ITipData = {
                        id: `cr:${c.run?.id ?? c.ruleId}`,
                        kind: c.warn ? 'find' : 'doc',
                        title: c.name,
                        sub: c.sub,
                        text: c.text,
                        artifacts: c.artifacts,
                      };
                      return (
                        <div
                          key={c.ruleId}
                          className="hx-dot-cr"
                          data-id={c.ruleId}
                          data-k={c.warn ? 'warn' : undefined}
                          data-read={c.read || undefined}
                          {...PRESSABLE}
                          onClick={() => handleCronClick(c)}
                          onMouseEnter={(e) => tipOpen(tipData, e)}
                          onMouseLeave={() => tipClose(false)}
                        >
                          <b>
                            <span className="hx-dot-cr__name">{c.name}</span>
                            {!c.read && (
                              <i className="hx-dot-cr__new" title="Не читал" aria-label="Не читал" />
                            )}
                          </b>
                          <span>{c.line}</span>
                        </div>
                      );
                    })}
                    {cronGroups.length > 0 && (
                      <button
                        type="button"
                        className="hx-dot-cr__more"
                        onClick={() => {
                          tipClose(true);
                          setCrHist(true);
                        }}
                      >
                        {pendingCount > 0 ? `В работе и ждут · ${pendingCount}` : 'История запусков'}
                        <Icon name="chevron-right" size="sm" />
                      </button>
                    )}
                  </div>
                  <div className="hx-dot-crv__pane" data-pane="hist" inert={!showHistory}>
                    <button
                      type="button"
                      className="hx-dot-crh__back"
                      onClick={() => {
                        tipClose(true);
                        setCrHist(false);
                      }}
                    >
                      <Icon name="chevron-left" size="sm" />
                      История запусков
                    </button>
                    <div
                      className="hx-dot-crh"
                      onScroll={(event) => {
                        const history = event.currentTarget;
                        const top = history.getBoundingClientRect().top;
                        const row =
                          history.scrollTop > 0 &&
                          Array.from(history.querySelectorAll<HTMLElement>('[data-history-id]')).find(
                            (item) => item.getBoundingClientRect().bottom > top,
                          );
                        historyAnchor.current = row
                          ? { id: row.dataset.historyId!, top: row.getBoundingClientRect().top - top }
                          : null;
                      }}
                    >
                      {cronGroups.map((g) => (
                        <div key={g.title}>
                          <div className="hx-dot-crh__g">{g.title}</div>
                          {g.rows.map((r) => (
                            <div
                              key={r.id}
                              className="hx-dot-cr"
                              data-history-id={r.id}
                              data-k={r.warn ? 'warn' : undefined}
                              data-read={r.read || undefined}
                              {...PRESSABLE}
                              onClick={() => handleCronClick(r)}
                              onMouseEnter={(e) => tipOpen(r.tip, e)}
                              onMouseLeave={() => tipClose(false)}
                            >
                              <b>
                                <span className="hx-dot-cr__name">{r.name}</span>
                                <em className="hx-dot-cr__t">{r.time}</em>
                              </b>
                              <span>{r.line}</span>
                            </div>
                          ))}
                        </div>
                      ))}
                    </div>
                  </div>
                </div>
              </div>
            )}
          </div>
        </section>
      </aside>

      {tip &&
        createPortal(
          <div
            className="hx-dot-tp"
            data-state={tip.state}
            role="tooltip"
            style={
              {
                '--tp-y': `${tip.top}px`,
                '--tp-r': `${tip.right}px`,
                '--tp-beak': `${tip.beak}px`,
              } as CSSProperties
            }
            onMouseEnter={tipKeep}
            onMouseLeave={() => tipClose(false)}
          >
            <div className="hx-dot-tp__h">
              <span className="hx-dot-tp__kind" data-c={KIND_META[tip.data.kind].tone}>
                {KIND_META[tip.data.kind].label}
                {tip.data.sub ? ` · ${tip.data.sub}` : ''}
              </span>
              <b>{tip.data.title}</b>
            </div>

            {tip.data.link && safeHref(tip.data.link.url) && (
              <a
                className="hx-dot-tp__link"
                href={safeHref(tip.data.link.url) ?? undefined}
                target="_blank"
                rel="noopener noreferrer"
                onClick={() => tipClose(true)}
              >
                <Icon name="link" size="sm" />
                <span>{tip.data.link.label}</span>
                <small>Подключиться</small>
              </a>
            )}

            {tip.data.people && tip.data.people.length > 0 && (
              <div className="hx-dot-tp__av">
                {tip.data.people.slice(0, 4).map((person, i) => (
                  <span key={`${person.name}-${i}`} className="hx-dot-pa" data-h={personHash(person.name)}>
                    {person.avatarUrl ? (
                      <img src={person.avatarUrl} alt={person.name} />
                    ) : (
                      person.name.slice(0, 1).toUpperCase()
                    )}
                    <span className="hx-dot-pc">
                      <b>{person.name}</b>
                      {person.role && <span>{person.role}</span>}
                      {person.nick && <span className="hx-dot-pc__nick">{person.nick}</span>}
                    </span>
                  </span>
                ))}
                {tip.data.people.length > 4 && (
                  <span className="hx-dot-pa hx-dot-pa--more">
                    +{tip.data.people.length - 4}
                    <span className="hx-dot-pc">
                      {tip.data.people.slice(4).map((person, i) => (
                        <span key={`${person.name}-${i}`}>{person.name}</span>
                      ))}
                    </span>
                  </span>
                )}
              </div>
            )}

            {tip.data.text && <p className="hx-dot-tp__p">{tip.data.text}</p>}

            {tip.data.kind === 'alert' && tip.data.alertCaseId && (
              <div className="hx-dot-tp__sn">
                <span className="hx-dot-tp__lbl">Напомнить через</span>
                <div className="hx-dot-tp__chips">
                  {(
                    [
                      ['15 мин', 15],
                      ['1 час', 60],
                      ['3 часа', 180],
                      ['Завтра', 0],
                    ] as const
                  ).map(([label, mins]) => (
                    <button
                      key={label}
                      type="button"
                      className="hx-dot-tp__chip"
                      onClick={() => handleAlertSnooze(tip.data.alertCaseId!, mins)}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {tip.data.artifacts && tip.data.artifacts.length > 0 && (
              <div className="hx-dot-tp__arts">
                {tip.data.artifacts.map((art, i) => (
                  <button
                    key={`${art.title}-${i}`}
                    type="button"
                    className="hx-dot-tp__art"
                    disabled={!art.messageId && !safeHref(art.url)}
                    onClick={() => openArtifact(art)}
                  >
                    <Icon name="file-text" size="sm" />
                    <span>{art.title}</span>
                    {art.meta && <small>{art.meta}</small>}
                    <Icon name="arrow-up-right" size="sm" className="hx-dot-tp__go" />
                  </button>
                ))}
              </div>
            )}
          </div>,
          document.body,
        )}

      {toast &&
        createPortal(
          <div className="hx-dot-rail__toast" role="status">
            {toast}
          </div>,
          document.body,
        )}
    </>
  );
}
