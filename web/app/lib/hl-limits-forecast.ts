/**
 * When a subscription window runs out. Pure: samples and spend history in, verdict out.
 *
 * With the person's transcript history the forecast follows their usual hours: the current pace fades within about an
 * hour into what they usually spend at those hours, nights and weekends included. Percent per dollar is calibrated on
 * the window itself. The range is the quieter and the busier quartile of the same hours in the past. A backtest on
 * our own history chose the details: a five-hour window is one stretch of work and follows the typical (median) hour,
 * a week adds up many hours and follows the average one; scaling by how busy the last day was only made it worse.
 *
 * Without that history it falls back to the pace alone. Percentages arrive as whole numbers, so the rate is the median
 * of pairwise slopes (Theil–Sen): one-point steps do not throw it off, and the quartiles of the slopes give a range.
 * Everything the samples cannot support is reported as `insufficient_data`, never guessed.
 */

import { t } from '@/lib/i18n';

export const FORECAST_STATUS = {
  exhaustsBeforeReset: 'exhausts_before_reset',
  lastsUntilReset: 'lasts_until_reset',
  insufficientData: 'insufficient_data',
  stale: 'stale',
  exhausted: 'exhausted',
} as const;

export type TForecastStatus = (typeof FORECAST_STATUS)[keyof typeof FORECAST_STATUS];

export const FORECAST_CONFIDENCE = { high: 'high', medium: 'medium', low: 'low' } as const;

export type TForecastConfidence = (typeof FORECAST_CONFIDENCE)[keyof typeof FORECAST_CONFIDENCE];

export interface IForecast {
  status: TForecastStatus;
  /** Median burn rate, percentage points per hour. */
  ratePctPerHour: number | null;
  /** Epoch seconds. */
  exhaustAt: number | null;
  /** Earliest and latest exhaustion (fast and slow quartile); the latest is null when the slow pace never runs out. */
  exhaustRange: [number, number | null] | null;
  usedAtReset: number | null;
  confidence: TForecastConfidence | null;
  samples: number;
  spanSec: number;
  /** Why there is no forecast, in Russian; null otherwise. */
  reason: string | null;
  /** Time of the last sample, epoch seconds; null without samples. */
  lastAt: number | null;
  resetsAt: number | null;
  /**
   * Absent on older runtimes: `profile` follows the person's usual hours, `pace` extends the last samples.
   */
  method?: TForecastMethod;
  /** Days of transcript history behind a `profile` forecast. */
  historyDays?: number;
  /** Projected use of a `profile` forecast, `[epoch seconds, percent]` from the last sample to the reset or to 100%. */
  path?: [number, number][];
}

export const FORECAST_METHOD = { profile: 'profile', pace: 'pace' } as const;

export type TForecastMethod = (typeof FORECAST_METHOD)[keyof typeof FORECAST_METHOD];

// --- Texts ------------------------------------------------------------------------------------------------------

export type TForecastWindowKind = 'five_hour' | 'seven_day';

/** Formats epoch seconds in the viewer's time zone; `withDay` adds a short weekday ("Sat 13:30"). */
export type TFormatClock = (epochSec: number, withDay: boolean) => string;

const ROUND_SEC: Record<TForecastWindowKind, number> = { five_hour: 5 * 60, seven_day: 3600 };

const CONFIDENCE_TEXT: Record<TForecastConfidence, string> = {
  high: t('lib.hlLimitsForecast.confidenceHigh'),
  medium: t('lib.hlLimitsForecast.confidenceMedium'),
  low: t('lib.hlLimitsForecast.confidenceLow'),
};

export const FORECAST_TONE = { neutral: 'neutral', warning: 'warning', danger: 'danger' } as const;
export type TForecastTone = (typeof FORECAST_TONE)[keyof typeof FORECAST_TONE];

export interface IForecastText {
  tone: TForecastTone;
  text: string;
  /** Range and confidence, or null. */
  detail: string | null;
}

const roundTo = (epochSec: number, step: number) => Math.round(epochSec / step) * step;

/** The forecast line for one window, e.g. "Claude limit (5 h) runs out ≈ by 16:50". */
export const describeForecast = (
  forecast: IForecast,
  kind: TForecastWindowKind,
  providerName: string,
  clock: TFormatClock,
): IForecastText => {
  const weekly = kind === 'seven_day';
  const at = (epochSec: number) => clock(roundTo(epochSec, ROUND_SEC[kind]), weekly);
  const reset = forecast.resetsAt === null ? null : clock(forecast.resetsAt, weekly);
  const confidence = forecast.confidence
    ? t('lib.hlLimitsForecast.confidence', { level: CONFIDENCE_TEXT[forecast.confidence] })
    : null;
  const basis = forecast.method === FORECAST_METHOD.profile ? t('lib.hlLimitsForecast.basisProfile') : null;
  switch (forecast.status) {
    case FORECAST_STATUS.exhaustsBeforeReset: {
      const exhaustAt = forecast.exhaustAt ?? 0;
      const range = forecast.exhaustRange;
      const rangeText = range ? `${at(range[0])}–${range[1] === null ? '…' : at(range[1])}` : null;
      const text = weekly
        ? reset
          ? t('lib.hlLimitsForecast.weeklyRunsOutBeforeReset', {
              provider: providerName,
              at: at(exhaustAt),
              reset,
            })
          : t('lib.hlLimitsForecast.weeklyRunsOut', { provider: providerName, at: at(exhaustAt) })
        : t('lib.hlLimitsForecast.fiveHourRunsOut', { provider: providerName, at: at(exhaustAt) });
      return {
        tone: FORECAST_TONE.warning,
        text,
        detail: [rangeText, confidence, basis].filter(Boolean).join(' · ') || null,
      };
    }
    case FORECAST_STATUS.lastsUntilReset: {
      const used =
        forecast.usedAtReset === null
          ? ''
          : ` · ${t('lib.hlLimitsForecast.usedAtReset', { percent: Math.round(forecast.usedAtReset) })}`;
      return {
        tone: FORECAST_TONE.neutral,
        text: `${reset ? t('lib.hlLimitsForecast.lastsUntilResetAt', { reset }) : t('lib.hlLimitsForecast.lastsUntilReset')}${used}`,
        detail: [confidence, basis].filter(Boolean).join(' · ') || null,
      };
    }
    case FORECAST_STATUS.exhausted:
      return {
        tone: FORECAST_TONE.danger,
        text: reset
          ? t('lib.hlLimitsForecast.exhaustedResetAt', { reset })
          : t('lib.hlLimitsForecast.exhausted'),
        detail: null,
      };
    case FORECAST_STATUS.stale:
      return {
        tone: FORECAST_TONE.neutral,
        text:
          forecast.lastAt === null
            ? t('lib.hlLimitsForecast.stale')
            : t('lib.hlLimitsForecast.staleSince', { at: clock(forecast.lastAt, weekly) }),
        detail: null,
      };
    default:
      return {
        tone: FORECAST_TONE.neutral,
        text: t('lib.hlLimitsForecast.insufficient', {
          reason: forecast.reason ?? t('lib.hlLimitsForecast.reasonFewSamples'),
        }),
        detail: null,
      };
  }
};

/** "2 h 5 min", "14 h 44 min", "3 d 4 h". */
export const formatDuration = (seconds: number): string => {
  const total = Math.max(0, Math.round(seconds / 60));
  const days = Math.floor(total / 1440);
  const hours = Math.floor((total % 1440) / 60);
  const minutes = total % 60;
  if (days) return t('lib.hlLimitsForecast.daysHours', { days, hours });
  if (hours) return t('lib.hlLimitsForecast.hoursMinutes', { hours, minutes });
  return t('lib.hlLimitsForecast.minutes', { minutes });
};

/** codexbar's window average: "Window average: 44% over pace, runs out in 14 h 44 min". */
export const describePace = (pace: {
  deltaPercent: number;
  willLastToReset: boolean;
  etaSeconds: number | null;
}): string => {
  const delta = Math.round(Math.abs(pace.deltaPercent));
  const balance =
    pace.deltaPercent > 0
      ? t('lib.hlLimitsForecast.paceDeficit', { delta })
      : t('lib.hlLimitsForecast.paceReserve', { delta });
  if (pace.willLastToReset || pace.etaSeconds === null)
    return t('lib.hlLimitsForecast.paceLasts', { balance });
  return t('lib.hlLimitsForecast.paceRunsOut', { balance, eta: formatDuration(pace.etaSeconds) });
};
