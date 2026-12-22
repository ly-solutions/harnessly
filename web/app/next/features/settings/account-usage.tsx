// What one account has left, spelled out under its card: every window with the share used and left, when it resets (in
// how long, and the date on the person's clock), when the provider was last read, and «not known» where there is
// nothing to tell. No figure is made up: a window the provider does not name is not here.
import type { ReactNode } from 'react';
import { useNow } from '@/next/features/limits/use-now';
import {
  ASKED,
  leftOf,
  levelOf,
  span,
  stamp,
  windowName,
  windowsOf,
  WINDOW,
  type IAsked,
  type LimitWindow,
  type ProviderLimits,
} from '@/next/features/limits/model';
import { SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';

/** Asking the provider again; absent where nobody can (a machine that is off). */
export interface IUsageRefresh {
  busy: boolean;
  /** What became of the last press: an answer of the machine, or `failed` when the machine did not take it. */
  said: IAsked | 'failed' | null;
  onRefresh: () => void;
}

interface IAccountUsageProps {
  limits: ProviderLimits | null;
  /** Whose the plan's own windows are where an account has several pools («Gemini»). */
  pool?: string;
  /** The machine has not answered yet: nothing is known, and nothing is said about it. */
  loading?: boolean;
  refresh?: IUsageRefresh;
  children?: ReactNode;
}

interface IRow {
  key: string;
  name: string;
  window: LimitWindow;
}

const rowsOf = (limits: ProviderLimits | null, pool?: string): IRow[] => [
  ...windowsOf(limits).map(({ kind, window }) => ({
    key: kind,
    name: pool ? `${pool} · ${windowName(kind)}` : windowName(kind),
    window,
  })),
  ...(limits?.extra ?? []).map(({ id, title, kind, window }) => ({
    key: id,
    name: `${title} · ${windowName(kind ?? WINDOW.sevenDay)}`,
    window,
  })),
];

const resetText = (window: LimitWindow, now: number): string => {
  if (window.resetUnknown) return t('next.limits.resetUnknown');
  if (window.resetsAt * 1000 <= now) return t('next.limits.resetDue');
  return t('next.limits.resets', {
    span: span(window.resetsAt - now / 1000),
    at: stamp(window.resetsAt * 1000),
  });
};

/** Why a press brought nothing new; null when it did, or when the error under the windows says it. */
const saidText = (said: IUsageRefresh['said'], now: number): string | null => {
  if (said === null) return null;
  if (said === 'failed') return t('next.limits.ask.failed');
  if (said.state === ASKED.expired) return t('next.limits.ask.expired');
  if (said.state === ASKED.none) return t('next.limits.ask.none');
  if (said.nextAt === null || said.nextAt <= now) {
    return said.state === ASKED.failed ? t('next.limits.ask.noAnswer') : null;
  }
  const wait = span(Math.max(60, (said.nextAt - now) / 1000));
  if (said.state === ASKED.failed) return t('next.limits.ask.noAnswerWait', { span: wait });
  return said.state === ASKED.wait ? t('next.limits.ask.wait', { span: wait }) : null;
};

export const AccountUsage = ({ limits, pool, loading = false, refresh, children }: IAccountUsageProps) => {
  const now = useNow();
  const rows = rowsOf(limits, pool);
  const said = refresh ? saidText(refresh.said, now) : null;
  const known = rows.length > 0 || (limits?.balance ?? null) !== null;
  return (
    <div className="hx-usage">
      {limits?.plan && <strong>{limits.plan}</strong>}
      {rows.map(({ key, name, window }) => {
        const left = leftOf(window);
        // Its reset has passed: what was used then says nothing of now.
        const over = !window.resetUnknown && window.resetsAt * 1000 <= now;
        return (
          <div key={key} className="hx-usage__window" data-level={over ? undefined : levelOf(left)}>
            <span>
              {over ? name : t('next.limits.usageDetail', { window: name, left, used: 100 - left })}
            </span>
            <span>{resetText(window, now)}</span>
          </div>
        );
      })}
      {!known && !loading && <span>{t('next.limits.unknown')}</span>}
      {limits?.updatedAt && (
        <span>
          {t(limits.error ? 'next.limits.readStale' : 'next.limits.readAt', {
            at: stamp(limits.updatedAt),
          })}
        </span>
      )}
      {limits?.error && <span role="status">{limits.error}</span>}
      {(refresh || children) && (
        <div className="hx-usage__actions">
          {refresh && (
            <SetButton tone="ghost" icon="refresh-cw" busy={refresh.busy} onClick={refresh.onRefresh}>
              {t('next.limits.ask.do')}
            </SetButton>
          )}
          {children}
        </div>
      )}
      {said && <span role="status">{said}</span>}
    </div>
  );
};
