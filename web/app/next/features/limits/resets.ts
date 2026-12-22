// The news of Codex resets as the server tells it (GET /api/v2/codex-resets, internal/resetnews): OpenAI sometimes
// gives everybody their limits back outside the schedule. It comes from an independent site, so it is read with care:
// text is text, a link is https, and nothing here touches the limits themselves. Pure: the reader, what the news comes
// to now, and which of it is still to be told in a notice.

export const RESET_KIND = { full: 'full', partial: 'partial', banked: 'banked' } as const;
export type TResetKind = (typeof RESET_KIND)[keyof typeof RESET_KIND];

/** One reset or its announcement; times are epoch ms. */
export interface IReset {
  id: string;
  kind: TResetKind;
  /** When it was announced, or happened when nobody announced it. */
  at: number;
  /** When an announced one should come; null when no time was given. */
  due: number | null;
  /** The post's own words. */
  text: string | null;
  url: string | null;
  /** Seen in the accounts and never announced. */
  observed: boolean;
}

/** The site's guess that a reset is near: never told as an announcement. */
export interface IResetForecast {
  until: number | null;
  percent: number | null;
  text: string | null;
  url: string | null;
}

export interface IResetNews {
  announced: IReset | null;
  last: IReset | null;
  forecast: IResetForecast | null;
  /** Whose data it is; no link for an installation's own mirror without https. */
  source: { name: string; url: string | null } | null;
  /** When a source last answered; null when none has. */
  checkedAt: number | null;
  /** The last check got no answer. */
  failed: boolean;
}

const TEXT_MAX = 300;

type Rec = Record<string, unknown>;
const rec = (v: unknown): Rec | null =>
  typeof v === 'object' && v !== null && !Array.isArray(v) ? (v as Rec) : null;
const time = (v: unknown): number | null =>
  typeof v === 'number' && Number.isFinite(v) && v > 0 && v < 8e15 ? v : null;
const text = (v: unknown): string | null => (typeof v === 'string' && v ? v.slice(0, TEXT_MAX) : null);
const https = (v: unknown): string | null =>
  typeof v === 'string' && v.startsWith('https://') && URL.canParse(v) ? v : null;

const readReset = (v: unknown): IReset | null => {
  const r = rec(v);
  const id = text(r?.id);
  const at = time(r?.at);
  if (!r || id === null || at === null) return null;
  return {
    id,
    kind: Object.values(RESET_KIND).find((k) => k === r.kind) ?? RESET_KIND.full,
    at,
    due: time(r.for),
    text: text(r.text),
    url: https(r.url),
    observed: r.observed === true,
  };
};

const readForecast = (v: unknown): IResetForecast | null => {
  const f = rec(v);
  if (!f) return null;
  const percent = time(f.percent);
  return {
    until: time(f.until),
    percent: percent !== null && percent <= 100 ? percent : null,
    text: text(f.text),
    url: https(f.url),
  };
};

/** Null when the installation asks nobody, or its server knows no such news. */
export const readResetNews = (doc: unknown): IResetNews | null => {
  const n = rec(doc);
  if (n?.on !== true) return null;
  const source = rec(n.source);
  const name = text(source?.name);
  return {
    announced: readReset(n.announced),
    last: readReset(n.last),
    forecast: readForecast(n.forecast),
    source: name ? { name, url: https(source?.url) } : null,
    checkedAt: time(n.checkedAt),
    failed: n.failed === true,
  };
};

// ---- what it comes to now

export const NEWS = {
  announced: 'announced',
  happened: 'happened',
  none: 'none',
  unknown: 'unknown',
} as const;
export type TNews = (typeof NEWS)[keyof typeof NEWS];

const HOUR_MS = 3_600_000;
/** A reset is the news for this long; after it the news is that nothing new is announced. */
const HAPPENED_FOR_MS = 72 * HOUR_MS;

/** News read longer ago says nothing of what is announced now: the sources have been silent for a day. */
const STALE_MS = 24 * HOUR_MS;

export const newsOf = (news: IResetNews, now: number): TNews => {
  const stale = news.checkedAt === null || now - news.checkedAt > STALE_MS;
  if (news.announced && !stale) return NEWS.announced;
  if (news.last && now - news.last.at < HAPPENED_FOR_MS) return NEWS.happened;
  return stale ? NEWS.unknown : NEWS.none;
};

// ---- the notice

/** What was told in this browser, by the news' id: when, and whether it was an announcement of a reset to come. */
export type TResetMemory = Readonly<Record<string, { at: number; ahead: boolean; banked: boolean }>>;

/** A reset older than this is not told any more: the person has seen their limits by then. */
const TELL_FOR_MS = 24 * HOUR_MS;
/** A reset this soon after a told announcement (or its time) is the announced one. */
const LANDS_WITHIN_MS = 48 * HOUR_MS;
/** The sources name one event by different posts now and then: news this close to a told one is that one again. */
const SAME_WITHIN_MS = 12 * HOUR_MS;
const FORGET_MS = 90 * 24 * HOUR_MS;

/**
 * The one notice due now, and the memory with it told. An announcement is told once, whatever its time does later; the
 * reset it promised is not told again. What nobody announced, a forecast and an old reset make no notice.
 */
export const resetDue = (
  news: IResetNews,
  memory: TResetMemory,
  now: number,
): { due: { reset: IReset; ahead: boolean } | null; memory: TResetMemory } => {
  const kept: Record<string, TResetMemory[string]> = {};
  for (const [id, told] of Object.entries(memory)) if (now - told.at < FORGET_MS) kept[id] = told;
  const { announced, last } = news;
  const toldNear = (at: number, ahead: boolean, banked: boolean, within: number): boolean =>
    Object.values(kept).some(
      (told) => told.ahead === ahead && told.banked === banked && Math.abs(at - told.at) < within,
    );
  let due: { reset: IReset; ahead: boolean } | null = null;
  if (announced && !kept[announced.id]) {
    const at = Math.max(announced.at, announced.due ?? 0);
    const banked = announced.kind === RESET_KIND.banked;
    if (!toldNear(at, true, banked, SAME_WITHIN_MS)) due = { reset: announced, ahead: true };
    kept[announced.id] = { at, ahead: true, banked };
  }
  // One nobody announced is not told and not kept: the post that may follow it is.
  if (last && !last.observed && !kept[last.id]) {
    const banked = last.kind === RESET_KIND.banked;
    const known =
      toldNear(last.at, true, banked, LANDS_WITHIN_MS) || toldNear(last.at, false, banked, SAME_WITHIN_MS);
    kept[last.id] = { at: last.at, ahead: false, banked };
    if (!due && !known && now - last.at < TELL_FOR_MS) due = { reset: last, ahead: false };
  }
  return { due, memory: kept };
};
