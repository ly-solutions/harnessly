// What is left of an agent's subscription, as the machine says it (the platform route `…/machines`, the one the current
// interface reads): the five-hour and the weekly window of each agent, with the machine's own forecast. Pure: the
// answer goes through a reader that takes nothing it cannot read as a number, and the words and levels come from it.
// No figure is ever made up: a window the machine does not report is not there, and the view says so.
import { locale, t } from '@/next/i18n';
import type { Provider } from '@/next/protocol/v2';

/** Whose quota a chat's chip shows: the agent's own account, or the account of a vendor's profile (Kimi Code, GLM…). */
export interface LimitsOwner {
  provider: Provider;
  /** Null for the CLI's own account. */
  profile: string | null;
}

/** The profiles that spend another owner's quota, or none that can be told. */
const PROFILE_GPT = 'gpt';
const PROFILE_AUTO = 'auto';

/**
 * The owner of the quota a chat spends. A chat on the GPT profile spends the ChatGPT subscription, whose limits are
 * Codex's; the router over several subscriptions has no quota of its own.
 */
export const limitsOwnerOf = (
  chat: { provider: Provider; profile?: string | null } | null | undefined,
): LimitsOwner | null => {
  if (!chat || chat.profile === PROFILE_AUTO) return null;
  if (chat.profile?.startsWith('gpt-cx-')) return { provider: 'codex', profile: chat.profile.slice(4) };
  if (chat.profile === PROFILE_GPT) return { provider: 'codex', profile: null };
  return { provider: chat.provider, profile: chat.profile ?? null };
};

const PROFILE_NAMES: Record<string, string> = {
  kimi: 'Kimi',
  'kimi-code': 'Kimi Code',
  glm: 'GLM',
  'glm-cn': 'GLM',
  xai: 'Grok',
  deepseek: 'DeepSeek',
  openrouter: 'OpenRouter',
};

/** The prefix of the profile of a provider added by API (the machine's limits.APIProfile): `api:deepseek`. */
export const API_PROFILE = 'api:';

/** The name the chip calls a profile by; its id when it is not one of the known. */
export const profileName = (profile: string): string => {
  const base = profile.startsWith(API_PROFILE) ? profile.slice(API_PROFILE.length) : profile;
  return PROFILE_NAMES[base] ?? base;
};

export const WINDOW = { fiveHour: 'five_hour', sevenDay: 'seven_day', month: 'month' } as const;
export type WindowKind = (typeof WINDOW)[keyof typeof WINDOW];

export const FORECAST = {
  exhausts: 'exhausts_before_reset',
  lasts: 'lasts_until_reset',
  insufficient: 'insufficient_data',
  stale: 'stale',
  exhausted: 'exhausted',
} as const;
export type ForecastStatus = (typeof FORECAST)[keyof typeof FORECAST];

export const CONFIDENCE = ['high', 'medium', 'low'] as const;
export type Confidence = (typeof CONFIDENCE)[number];

/** How much is left: plenty, running low (a quarter), out (a twentieth). */
export const LEVEL = { ok: 'ok', low: 'low', out: 'out' } as const;
export type Level = (typeof LEVEL)[keyof typeof LEVEL];
const LOW_AT = 25;
const OUT_AT = 5;

export interface LimitForecast {
  status: ForecastStatus;
  /** Epoch seconds. */
  exhaustAt: number | null;
  exhaustRange: [number, number | null] | null;
  usedAtReset: number | null;
  confidence: Confidence | null;
  /** The machine's words for why there is no forecast. */
  reason: string | null;
  lastAt: number | null;
  resetsAt: number | null;
  /** Follows the person's usual hours, not only the last pace. */
  profile: boolean;
}

export interface LimitWindow {
  resetUnknown?: boolean;
  /** Last read before this window began: the machine carried the old one over its reset, so the share is its guess. */
  carried?: boolean;
  usedPct: number;
  /** Epoch seconds. */
  resetsAt: number;
  forecast: LimitForecast | null;
}

/** Money left on an account that is paid by the token. */
export interface Balance {
  amount: number;
  /** ISO 4217. */
  currency: string;
}

export interface ProviderLimits {
  fiveHour: LimitWindow | null;
  sevenDay: LimitWindow | null;
  /** The monthly pool some vendors have. */
  month: LimitWindow | null;
  balance: Balance | null;
  /** The figures are the machine's own count, not the vendor's word. */
  estimate: boolean;
  /** The figures come by the vendor's internal request, not one it documents. */
  unofficial: boolean;
  /** Epoch ms of the machine's last reading. */
  updatedAt: number | null;
  plan: string | null;
  /** The last failure of the machine's own reading, shown beside the values it did not refresh. */
  error: string | null;
  /** The vendor refused the key at that reading. */
  rejected: boolean;
  /** A model's own limit beside the plan's windows («Fable», a week), HRN-1538; absent from older machines. */
  extra?: ExtraWindow[];
}

/** One model's own window: its id, the name it goes by, the window. */
export interface ExtraWindow {
  kind?: WindowKind;
  id: string;
  title: string;
  window: LimitWindow;
}

/** How Claude Code is paid on the machine, as its own files say. */
export const BILLING = { subscription: 'subscription', api: 'api' } as const;
export type Billing = (typeof BILLING)[keyof typeof BILLING];

/** One hour of Claude's cost: USD by the model family («opus», «sonnet», «haiku», or a model's own id). */
export interface SpendHour {
  /** Epoch seconds of the hour's start. */
  start: number;
  byModel: Record<string, number>;
}

/** Claude's cost on the machine by the hour over the last day (API prices, from its transcripts). */
export interface ClaudeSpend {
  hours: SpendHour[];
  /** Epoch seconds the transcripts were read up to. */
  asOf: number;
  /** Null when the machine cannot tell. */
  billing: Billing | null;
}

/** One account of a vendor's profile. */
export interface ProfileLimits extends ProviderLimits {
  profile: string;
  /** Empty for the only account of the profile. */
  account: string;
}

export interface MachineLimits {
  claude: ProviderLimits | null;
  codex: ProviderLimits | null;
  antigravity?: ProviderLimits | null;
  /** By the machine's key: the profile, with «/account» when it has several. */
  profiles: Record<string, ProfileLimits>;
  claudeSpend: ClaudeSpend | null;
}

/** What became of asking for an account's limits (the machine's POST …/limits/refresh). */
export const ASKED = {
  read: 'read',
  wait: 'wait',
  failed: 'failed',
  expired: 'expired',
  none: 'none',
} as const;
export type TAsked = (typeof ASKED)[keyof typeof ASKED];

export interface IAsked {
  key: string;
  state: TAsked;
  /** When a press asks the provider again, epoch ms; null when the machine does not say. */
  nextAt: number | null;
}

// ---- the reader

type Rec = Record<string, unknown>;

const rec = (v: unknown): Rec | null =>
  typeof v === 'object' && v !== null && !Array.isArray(v) ? (v as Rec) : null;
const finite = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const text = (v: unknown): string | null => (typeof v === 'string' && v !== '' ? v : null);

const STATUSES: readonly string[] = Object.values(FORECAST);

const readForecast = (v: unknown): LimitForecast | null => {
  const f = rec(v);
  if (!f || typeof f.status !== 'string' || !STATUSES.includes(f.status)) return null;
  const range = Array.isArray(f.exhaustRange) ? f.exhaustRange : null;
  const first = range ? finite(range[0]) : null;
  const confidence = CONFIDENCE.find((level) => level === f.confidence) ?? null;
  return {
    status: f.status as ForecastStatus,
    exhaustAt: finite(f.exhaustAt),
    exhaustRange: range && first !== null ? [first, finite(range[1])] : null,
    usedAtReset: finite(f.usedAtReset),
    confidence,
    reason: text(f.reason),
    lastAt: finite(f.lastAt),
    resetsAt: finite(f.resetsAt),
    profile: f.method === 'profile',
  };
};

const PERIOD_SEC: Record<WindowKind, number> = {
  five_hour: 5 * 3600,
  seven_day: 7 * 86400,
  month: 31 * 86400,
};
/** A reading and the reset it names are of clocks that differ a little. */
const CARRIED_SLACK_SEC = 300;

/** A window without a reading or a reset is not a window. */
const readWindow = (v: unknown, kind: WindowKind): LimitWindow | null => {
  const w = rec(v);
  if (!w) return null;
  const usedPct = finite(w.usedPct);
  const resetsAt = finite(w.resetsAt);
  if (usedPct === null || resetsAt === null) return null;
  const readAt = finite(w.sampledAt);
  const carried = readAt !== null && readAt < resetsAt - PERIOD_SEC[kind] - CARRIED_SLACK_SEC;
  return {
    usedPct,
    resetsAt,
    ...(carried && w.resetUnknown !== true ? { carried } : {}),
    ...(w.resetUnknown === true ? { resetUnknown: true } : {}),
    forecast: w.resetUnknown === true ? null : readForecast(w.forecast),
  };
};

const readProvider = (v: unknown): ProviderLimits | null => {
  const p = rec(v);
  if (!p) return null;
  const updated = finite(p.updatedAt);
  return {
    fiveHour: readWindow(p.fiveHour, WINDOW.fiveHour),
    sevenDay: readWindow(p.sevenDay, WINDOW.sevenDay),
    month: readWindow(p.month, WINDOW.month),
    balance: readBalance(p.balance),
    estimate: p.estimate === true,
    unofficial: p.unofficial === true,
    updatedAt: updated === null ? null : updated > 1e11 ? updated : updated * 1000,
    plan: text(p.plan),
    error: text(p.error),
    rejected: p.rejected === true,
    extra: readExtra(p.extra),
  };
};

const readExtra = (v: unknown): ExtraWindow[] =>
  Array.isArray(v)
    ? v.flatMap((item) => {
        const e = rec(item);
        const id = text(e?.id);
        const title = text(e?.title);
        const window = readWindow(e, e?.kind === WINDOW.fiveHour ? WINDOW.fiveHour : WINDOW.sevenDay);
        return id && title && window
          ? [{ id, title, window, ...(e?.kind === WINDOW.fiveHour ? { kind: WINDOW.fiveHour } : {}) }]
          : [];
      })
    : [];

const readBalance = (v: unknown): Balance | null => {
  const b = rec(v);
  const amount = finite(b?.amount);
  const currency = text(b?.currency);
  return amount === null || currency === null ? null : { amount, currency };
};

/** A vendor's window has no forecast: the machine keeps the history of Claude and Codex only. */
const bare = (window: LimitWindow | null): LimitWindow | null => window && { ...window, forecast: null };

const readProfiles = (v: unknown): Record<string, ProfileLimits> => {
  const out: Record<string, ProfileLimits> = {};
  for (const [key, raw] of Object.entries(rec(v) ?? {})) {
    const limits = readProvider(raw);
    const profile = text(rec(raw)?.profile);
    if (!limits || profile === null) continue;
    out[key] = {
      ...limits,
      fiveHour: bare(limits.fiveHour),
      sevenDay: bare(limits.sevenDay),
      month: bare(limits.month),
      profile,
      account: text(rec(raw)?.account) ?? '',
    };
  }
  return out;
};

/** The answer of the machine to a refresh, by the account's key. */
export const readAsked = (doc: unknown): IAsked[] => {
  const list = rec(doc)?.accounts;
  if (!Array.isArray(list)) return [];
  return list.flatMap((item) => {
    const a = rec(item);
    const key = text(a?.key);
    const state = Object.values(ASKED).find((s) => s === a?.state);
    return key && state ? [{ key, state, nextAt: finite(a?.nextAt) }] : [];
  });
};

/** The limits of a profile's account: the named one, else the profile's only (or first) account. */
export const profileLimitsOf = (
  limits: MachineLimits,
  profile: string,
  account?: string | null,
): ProfileLimits | null => {
  const all = Object.values(limits.profiles).filter((p) => p.profile === profile);
  if (account) return all.find((p) => p.account === account) ?? null;
  return all.find((p) => p.account === '') ?? all[0] ?? null;
};

/** The profile of a provider's account the person added starts so, then the account's id (cmd/runtime/ext_profiles.go). */
const ACCOUNT_PROFILE = 'x-';

/** The limits of a provider's account added by API, by the account's id: that account's alone, never another's. */
export const apiLimitsOf = (limits: MachineLimits, account: string): ProfileLimits | null =>
  Object.values(limits.profiles).find((p) => p.profile.startsWith(API_PROFILE) && p.account === account) ??
  null;

/** The machine's key of an account added by API: what its limits are asked and kept by. */
export const apiAccountKey = (profile: string, account: string): string => `${profile}/${account}`;

/** What the owner of a chat's quota has left on the machine; null when the machine does not say. */
export const limitsOfOwner = (limits: MachineLimits, owner: LimitsOwner): ProviderLimits | null => {
  if (owner.profile === null) return limits[owner.provider] ?? null;
  if (owner.profile.startsWith(ACCOUNT_PROFILE)) {
    return apiLimitsOf(limits, owner.profile.slice(ACCOUNT_PROFILE.length));
  }
  return profileLimitsOf(limits, owner.profile);
};

const readHour = (v: unknown): SpendHour | null => {
  const h = rec(v);
  const start = finite(h?.start);
  const by = rec(h?.byModel);
  if (start === null || !by) return null;
  const byModel: Record<string, number> = {};
  for (const [model, usd] of Object.entries(by)) {
    const n = finite(usd);
    if (n !== null && n > 0) byModel[model] = n;
  }
  return { start, byModel };
};

const readSpend = (v: unknown): ClaudeSpend | null => {
  const s = rec(v);
  const asOf = finite(s?.asOf);
  if (!s || asOf === null || !Array.isArray(s.hours)) return null;
  const billing = Object.values(BILLING).find((b) => b === s.billing) ?? null;
  return { hours: s.hours.map(readHour).filter((h) => h !== null), asOf, billing };
};

/**
 * The limits of the machine in the answer of `…/machines`. The runtime answers for itself; a gateway lists every machine
 * of the person, so the machine is found by its id, or is the only one listed. Throws on an answer that is not a list.
 */
export const readMachineLimits = (doc: unknown, machine: string): MachineLimits | null => {
  const list = rec(doc)?.machines;
  if (!Array.isArray(list)) throw new Error('no machines in the answer');
  const mine = list.find((m) => rec(m)?.id === machine) ?? (list.length === 1 ? list[0] : undefined);
  return readLimitsOf(rec(mine)?.limits);
};

/** One machine's `limits` of that answer (the hub keeps it as the machine last gave it); null when none. */
export const readLimitsOf = (doc: unknown): MachineLimits | null => {
  const limits = rec(doc);
  if (!limits) return null;
  return {
    claude: readProvider(limits.claude),
    codex: readProvider(limits.codex),
    antigravity: readProvider(limits.antigravity),
    profiles: readProfiles(limits.profiles),
    claudeSpend: readSpend(limits.claudeSpend),
  };
};

// ---- what to draw

/** Antigravity bills Claude and GPT against a shared pool independent of Gemini. */
export const thirdPartyLimits = (limits: ProviderLimits | null): ProviderLimits | null => {
  if (!limits) return null;
  const pool = limits.extra?.filter((e) => e.id.startsWith('3p-') || /claude|anthropic/i.test(e.title));
  if (!pool?.length) return null;
  return {
    ...limits,
    extra: [],
    fiveHour: pool.find((e) => e.kind === WINDOW.fiveHour)?.window ?? null,
    sevenDay: pool.find((e) => e.kind !== WINDOW.fiveHour)?.window ?? null,
    month: null,
    balance: null,
  };
};

export const modelLimits = (
  limits: ProviderLimits | null | undefined,
  provider: Provider,
  model?: string | null,
): ProviderLimits | null => {
  if (provider !== 'antigravity' || !limits) return limits ?? null;
  if (model && /claude|opus|sonnet|haiku|gpt/i.test(model)) return thirdPartyLimits(limits);
  return { ...limits, extra: [] };
};

/**
 * The windows to draw. Given the time (seconds), a window whose reset has passed is left out: it is an old copy (a
 * hub's cache, a machine that stopped answering), and its last «used» is not what is left now. The time is
 * passed, not read, so a memoized caller recomputes when it moves.
 */
export const windowsOf = (
  limits: ProviderLimits | null,
  nowSec?: number,
): { kind: WindowKind; window: LimitWindow }[] => {
  if (!limits) return [];
  const all = [
    { kind: WINDOW.fiveHour, window: limits.fiveHour },
    { kind: WINDOW.sevenDay, window: limits.sevenDay },
    { kind: WINDOW.month, window: limits.month },
  ];
  return all.flatMap(({ kind, window }) =>
    window && (nowSec === undefined || window.resetsAt > nowSec) ? [{ kind, window }] : [],
  );
};

/** The outline of the model pill: how much of the five-hour window is spent, whole per cent, and its level;
 *  null when the chat's agent reports no five-hour window (or it has passed). */
export const ringOf = (view: LimitsView | null, nowSec: number): { used: number; level: Level } | null => {
  if (view?.state !== 'ready') return null;
  const five = windowsOf(view.limits, nowSec).find((w) => w.kind === WINDOW.fiveHour);
  if (!five) return null;
  const left = leftOf(five.window);
  return { used: 100 - left, level: levelOf(left) };
};

/** What is left of a window, whole per cent. */
export const leftOf = (window: LimitWindow): number =>
  Math.max(0, Math.min(100, Math.round(100 - window.usedPct)));

export const levelOf = (left: number): Level => {
  if (left <= OUT_AT) return LEVEL.out;
  if (left <= LOW_AT) return LEVEL.low;
  return LEVEL.ok;
};

/** What the forecast says will be left at the reset, whole per cent; null when it does not say. */
export const leftAtReset = (window: LimitWindow): number | null => {
  const used = window.forecast?.usedAtReset;
  return used === null || used === undefined ? null : Math.max(0, Math.min(100, Math.round(100 - used)));
};

const WINDOW_SHORT_KEY = {
  [WINDOW.fiveHour]: 'next.limits.fiveShort',
  [WINDOW.sevenDay]: 'next.limits.sevenShort',
  [WINDOW.month]: 'next.limits.monthShort',
} as const;
const WINDOW_NAME_KEY = {
  [WINDOW.fiveHour]: 'next.limits.fiveHour',
  [WINDOW.sevenDay]: 'next.limits.sevenDay',
  [WINDOW.month]: 'next.limits.month',
} as const;
export const windowShort = (kind: WindowKind): string => t(WINDOW_SHORT_KEY[kind]);
export const windowName = (kind: WindowKind): string => t(WINDOW_NAME_KEY[kind]);

// ---- time and words

const MINUTE = 60;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** «2 ч 5 мин», «2 ч», «3 д 4 ч»: a unit that is zero is not told. */
export const span = (seconds: number): string => {
  const total = Math.max(0, Math.round(seconds / MINUTE));
  const d = Math.floor(total / (DAY / MINUTE));
  const h = Math.floor((total % (DAY / MINUTE)) / (HOUR / MINUTE));
  const m = total % (HOUR / MINUTE);
  if (d > 0 && h > 0) return t('next.limits.dur.days', { d, h });
  if (d > 0) return t('next.limits.dur.daysOnly', { d });
  if (h > 0 && m > 0) return t('next.limits.dur.hours', { h, m });
  if (h > 0) return t('next.limits.dur.hoursOnly', { h });
  return t('next.limits.dur.minutes', { m });
};

/** The span to the chip's precision, its largest unit alone and never rounded up: «2 ч», «6 д», «45 мин». */
export const spanShort = (seconds: number): string => {
  const s = Math.max(0, seconds);
  if (s >= DAY) return t('next.limits.dur.daysOnly', { d: Math.floor(s / DAY) });
  if (s >= HOUR) return t('next.limits.dur.hoursOnly', { h: Math.floor(s / HOUR) });
  return t('next.limits.dur.minutes', { m: Math.floor(s / MINUTE) });
};

/** «16:50», and with the weekday «сб 13:30» for the weekly window. */
export const clockOf = (epochSec: number, withDay: boolean): string => {
  if (!Number.isFinite(epochSec)) return '';
  const sec = epochSec > 1e14 ? epochSec / 1e6 : epochSec > 1e11 ? epochSec / 1e3 : epochSec;
  const date = new Date(sec * 1000);
  if (!Number.isFinite(date.getTime())) return '';
  const hm = new Intl.DateTimeFormat(locale(), { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  if (!withDay) return hm.format(date);
  return `${new Intl.DateTimeFormat(locale(), { weekday: 'short' }).format(date)} ${hm.format(date)}`;
};

/** «21 дек., 18:40 GMT+3»: a moment (epoch ms) in full, on the person's clock with its zone named. */
export const stamp = (ms: number): string =>
  new Intl.DateTimeFormat(locale(), {
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
    timeZoneName: 'short',
  }).format(ms);

/** When a window resets, as the card tells it: the time, with the weekday for a week and the date for a month. */
export const resetClock = (kind: WindowKind, epochSec: number): string => {
  if (kind !== WINDOW.month) return clockOf(epochSec, kind === WINDOW.sevenDay);
  if (!Number.isFinite(epochSec)) return '';
  const sec = epochSec > 1e14 ? epochSec / 1e6 : epochSec > 1e11 ? epochSec / 1e3 : epochSec;
  const date = new Date(sec * 1000);
  if (!Number.isFinite(date.getTime())) return '';
  return new Intl.DateTimeFormat(locale(), { day: 'numeric', month: 'short' }).format(date);
};

/** «$49.58», «¥120.00». */
export const money = (balance: Balance): string => {
  try {
    return new Intl.NumberFormat(locale(), { style: 'currency', currency: balance.currency }).format(
      balance.amount,
    );
  } catch {
    return `${balance.amount.toFixed(2)} ${balance.currency}`;
  }
};

export const FORECAST_TONE = { neutral: 'neutral', warning: 'warning', danger: 'danger' } as const;
export type ForecastTone = (typeof FORECAST_TONE)[keyof typeof FORECAST_TONE];

export interface ForecastText {
  tone: ForecastTone;
  text: string;
  /** The range, the confidence and the basis; null when there is none. */
  detail: string | null;
}

/** The forecast is told to this precision: a guess to the minute is a lie. */
const ROUND: Record<WindowKind, number> = { five_hour: 5 * MINUTE, seven_day: HOUR, month: HOUR };

const join = (parts: (string | null)[]): string | null => parts.filter(Boolean).join(' · ') || null;

const runsOutText = (kind: WindowKind, provider: string, at: string, reset: string | null): string => {
  if (kind === WINDOW.fiveHour) return t('next.limits.fc.runsOutFive', { provider, at });
  if (reset === null) return t('next.limits.fc.runsOutWeek', { provider, at });
  return t('next.limits.fc.runsOutWeekReset', { provider, at, reset });
};

/** The forecast line of one window: when it runs out, that it lasts, that it is out, or why there is nothing yet. */
export const describeForecast = (
  forecast: LimitForecast,
  kind: WindowKind,
  provider: string,
): ForecastText => {
  const weekly = kind !== WINDOW.fiveHour;
  const at = (epochSec: number) => clockOf(Math.round(epochSec / ROUND[kind]) * ROUND[kind], weekly);
  const reset = forecast.resetsAt === null ? null : clockOf(forecast.resetsAt, weekly);
  const confidence = forecast.confidence
    ? t('next.limits.fc.confidence', { level: t(`next.limits.fc.${forecast.confidence}`) })
    : null;
  const basis = forecast.profile ? t('next.limits.fc.profile') : null;

  switch (forecast.status) {
    case FORECAST.exhausts: {
      const range = forecast.exhaustRange;
      const rangeText = range ? `${at(range[0])}–${range[1] === null ? '…' : at(range[1])}` : null;
      return {
        tone: FORECAST_TONE.warning,
        text: runsOutText(kind, provider, at(forecast.exhaustAt ?? 0), reset),
        detail: join([rangeText, confidence, basis]),
      };
    }
    case FORECAST.lasts: {
      const lasts = reset === null ? t('next.limits.fc.lasts') : t('next.limits.fc.lastsAt', { reset });
      const used =
        forecast.usedAtReset === null
          ? null
          : t('next.limits.fc.usedAtReset', { percent: Math.round(forecast.usedAtReset) });
      return {
        tone: FORECAST_TONE.neutral,
        text: join([lasts, used]) ?? lasts,
        detail: join([confidence, basis]),
      };
    }
    case FORECAST.exhausted:
      return {
        tone: FORECAST_TONE.danger,
        text: reset === null ? t('next.limits.fc.exhausted') : t('next.limits.fc.exhaustedAt', { reset }),
        detail: null,
      };
    case FORECAST.stale:
      return {
        tone: FORECAST_TONE.neutral,
        text:
          forecast.lastAt === null
            ? t('next.limits.fc.stale')
            : t('next.limits.fc.staleSince', { at: clockOf(forecast.lastAt, weekly) }),
        detail: null,
      };
    default:
      return {
        tone: FORECAST_TONE.neutral,
        text: t('next.limits.fc.insufficient', { reason: forecast.reason ?? t('next.limits.fc.fewSamples') }),
        detail: null,
      };
  }
};

/** Claude's spend with the Moscow hour the person's day starts at (Settings). */
export interface SpendView {
  spend: ClaudeSpend;
  dayStartHour: number;
}

/** Another subscription of the machine, by the name the card calls it. */
export interface OtherLimits {
  key: string;
  /** The profile's name; null for an agent, which the card names itself. */
  name: string | null;
  provider: Provider | null;
  limits: ProviderLimits;
}

const AGENTS = ['claude', 'codex', 'antigravity'] as const satisfies readonly Provider[];

/** Every subscription or API-provider quota/balance of the machine that has something to show, except the owner's own. */
export const otherLimitsOf = (limits: MachineLimits, owner: LimitsOwner): OtherLimits[] => {
  const shown = (l: ProviderLimits | null): l is ProviderLimits =>
    l !== null && (windowsOf(l).length > 0 || l.balance !== null);
  const out: OtherLimits[] = [];
  for (const provider of AGENTS) {
    const own = owner.profile === null && owner.provider === provider;
    const l = limits[provider] ?? null;
    if (!own && shown(l)) out.push({ key: provider, name: null, provider, limits: l });
  }
  const seenBase = new Set<string>();
  if (owner.profile && !owner.profile.startsWith(ACCOUNT_PROFILE)) seenBase.add(owner.profile);
  for (const [key, l] of Object.entries(limits.profiles)) {
    if (l.profile.startsWith(API_PROFILE) || !shown(l)) continue;
    seenBase.add(l.profile);
    if (l.profile === owner.profile) continue;
    out.push({ key, name: profileName(l.profile), provider: null, limits: l });
  }
  for (const [key, l] of Object.entries(limits.profiles)) {
    if (!l.profile.startsWith(API_PROFILE) || !shown(l)) continue;
    if (owner.profile === `${ACCOUNT_PROFILE}${l.account}`) continue;
    const base = l.profile.slice(API_PROFILE.length);
    if (seenBase.has(base) && (!l.account || l.account === base)) continue;
    const label = profileName(base);
    const name = l.account && l.account !== base ? `${label} · ${l.account}` : label;
    out.push({ key, name, provider: null, limits: l });
  }
  return out;
};

/** What the composer's chip is given: the agent's limits on the machine, or that they could not be got. */
export type LimitsView =
  | {
      state: 'ready';
      provider: Provider;
      /** The vendor's profile the limits are of; absent for the agent's own account. */
      profile?: string;
      limits: ProviderLimits | null;
      spend: SpendView | null;
      /** The person's other subscriptions on the machine, for the card: the chat spends none of them. */
      others?: OtherLimits[];
    }
  | { state: 'failed'; provider: Provider; profile?: string; onRetry?: () => Promise<void> };

// ---- the spend of a machine that pays by the API

/** Moscow is UTC+3 all year. */
const MSK_OFFSET_H = 3;

/** The start of the person's «today», epoch seconds: the last moment at or before now that is `hour`:00 in Moscow. */
export const dayStartOf = (nowMs: number, hour: number): number => {
  const utcHour = (((hour - MSK_OFFSET_H) % 24) + 24) % 24;
  const now = new Date(nowMs);
  const start = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), utcHour);
  return (start > nowMs ? start - DAY * 1000 : start) / 1000;
};

export interface SpendModel {
  model: string;
  usd: number;
}

export interface SpendToday {
  usd: number;
  /** The biggest first. */
  models: SpendModel[];
}

/** What the hours from `since` on cost (the day starts on the hour, so an hour is either in or out). */
export const spentSince = (spend: ClaudeSpend, since: number): SpendToday => {
  const by = new Map<string, number>();
  for (const h of spend.hours) {
    if (h.start < since) continue;
    for (const [model, usd] of Object.entries(h.byModel)) by.set(model, (by.get(model) ?? 0) + usd);
  }
  const models = [...by].map(([model, usd]) => ({ model, usd })).sort((a, b) => b.usd - a.usd);
  return { usd: models.reduce((sum, m) => sum + m.usd, 0), models };
};

/**
 * Whether the chip shows Claude's spend instead of its limits: the machine pays by the API, or it cannot tell and
 * reports no subscription window. A subscription is shown as it always was.
 */
export const showsSpend = (
  limits: ProviderLimits | null,
  spend: ClaudeSpend | null,
): spend is ClaudeSpend => {
  if (!spend || spend.billing === BILLING.subscription) return false;
  return spend.billing === BILLING.api || windowsOf(limits).length === 0;
};

const FAMILY_NAMES = { opus: 'Opus', sonnet: 'Sonnet', haiku: 'Haiku', fable: 'Fable' } as const;

/** «Opus», or a model's own id when it is of no known family. */
export const modelName = (model: string): string =>
  model in FAMILY_NAMES ? FAMILY_NAMES[model as keyof typeof FAMILY_NAMES] : model;
