// One quiet notice when a reset of the Codex limits is announced: once per reset in this browser, only to a person who
// has Codex on one of their machines, and never of a forecast. What is due is decided in features/limits/resets.ts.
import { useEffect } from 'react';
import { stamp } from '@/next/features/limits/model';
import { resetDue, type TResetMemory } from '@/next/features/limits/resets';
import { t } from '@/next/i18n';
import { goTo, ROUTE } from '@/next/routes/routes';
import { useResetNews } from '@/next/stores/codex-resets';
import { useMachines } from '@/next/stores/machines';
import { toast } from '@/next/ui/toast';

const KEY = 'hx-codex-resets';

const readMemory = (): TResetMemory => {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(KEY) ?? '{}');
    if (typeof raw !== 'object' || raw === null) return {};
    const out: Record<string, TResetMemory[string]> = {};
    for (const [id, entry] of Object.entries(raw as Record<string, unknown>)) {
      const e = entry as { at?: unknown; ahead?: unknown; banked?: unknown } | null;
      if (typeof e?.at === 'number')
        out[id] = { at: e.at, ahead: e.ahead === true, banked: e.banked === true };
    }
    return out;
  } catch {
    return {};
  }
};

/** False when the browser keeps nothing: without the memory the notice would come back on every page. */
const writeMemory = (memory: TResetMemory): boolean => {
  try {
    localStorage.setItem(KEY, JSON.stringify(memory));
    return true;
  } catch {
    return false;
  }
};

const NOTICE_MS = 10_000;

export const useCodexResetNotice = (): void => {
  const machines = useMachines();
  const mine = (machines ?? []).some(
    (v) =>
      v.machine.mine !== false &&
      v.machine.agents.some((a) => a.provider === 'codex' && a.status === 'ready'),
  );
  const news = useResetNews(mine);
  useEffect(() => {
    if (!news) return;
    const { due, memory } = resetDue(news, readMemory(), Date.now());
    if (!writeMemory(memory) || !due) return;
    const source = news.source?.name ?? '';
    toast(t(due.ahead ? 'next.resets.notice.announced' : 'next.resets.notice.happened'), {
      tone: 'info',
      description:
        due.ahead && due.reset.due !== null && due.reset.due > Date.now()
          ? t('next.resets.notice.due', { at: stamp(due.reset.due), source })
          : t('next.resets.notice.by', { source }),
      action: {
        label: t('next.resets.notice.open'),
        onClick: () => goTo({ kind: ROUTE.settings, section: 'codex' }),
      },
      ms: NOTICE_MS,
    });
  }, [news]);
};
