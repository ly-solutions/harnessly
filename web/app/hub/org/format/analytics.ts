// How the analytics numbers are written (Russian: decimal comma, «2 ч 10 мин», «23K») and how a change is told.
import type { KpiFormat } from '../api/analytics';

const num = (n: number, digits: number): string =>
  new Intl.NumberFormat('ru-RU', { minimumFractionDigits: 0, maximumFractionDigits: digits }).format(n);

export const minutesText = (m: number): string => {
  const total = Math.round(m);
  if (total < 60) return `${total} мин`;
  const h = Math.floor(total / 60);
  const rest = total % 60;
  return rest === 0 ? `${h} ч` : `${h} ч ${rest} мин`;
};

export const formatValue = (format: KpiFormat, v: number | null): string => {
  if (v === null) return '—';
  switch (format) {
    case 'usd':
      return `$${num(v, v < 100 ? 1 : 0)}`;
    case 'pct':
      return `${num(v, v < 10 ? 1 : 0)}%`;
    case 'minutes':
      return minutesText(v);
    case 'count':
      return num(v, 1);
    case 'tokens':
      return v >= 1000 ? `${num(v / 1000, 0)}K` : num(v, 0);
    case 'perMonth':
    case 'perWeek':
      return num(v, 1);
  }
};
