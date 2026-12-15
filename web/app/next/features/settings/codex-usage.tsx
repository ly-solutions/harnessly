import { useNow } from '@/next/features/limits/limits-chip';
import {
  leftOf,
  levelOf,
  span,
  windowName,
  windowsOf,
  type ProviderLimits,
} from '@/next/features/limits/model';
import { locale, t } from '@/next/i18n';
import type { ReactNode } from 'react';

const stamp = (ms: number) =>
  new Intl.DateTimeFormat(locale(), {
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
    timeZoneName: 'short',
  }).format(ms);

export const CodexUsage = ({ limits, children }: { limits: ProviderLimits | null; children?: ReactNode }) => {
  const now = useNow();
  const windows = windowsOf(limits, now / 1000);
  return (
    <div className="hx-codex-usage">
      {limits?.plan && <strong>{limits.plan}</strong>}
      {windows.map(({ kind, window }) => {
        const left = leftOf(window);
        return (
          <div key={kind} className="hx-codex-usage__window" data-level={levelOf(left)}>
            <span>{t('next.limits.usageDetail', { window: windowName(kind), left, used: 100 - left })}</span>
            <span>
              {window.resetUnknown
                ? t('next.limits.resetUnknown')
                : t('next.limits.resets', {
                    span: span(window.resetsAt - now / 1000),
                    at: stamp(window.resetsAt * 1000),
                  })}
            </span>
          </div>
        );
      })}
      {windows.length === 0 && (
        <span>{windowsOf(limits).length ? t('next.limits.resetDue') : t('next.limits.noReading')}</span>
      )}
      {limits?.updatedAt && (
        <span>
          {t(limits.error ? 'next.limits.fc.staleSince' : 'next.limits.updated', {
            at: stamp(limits.updatedAt),
          })}
        </span>
      )}
      {limits?.error && <span role="status">{limits.error}</span>}
      {children}
    </div>
  );
};
