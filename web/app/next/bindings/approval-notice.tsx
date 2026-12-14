import { useEffect, useState } from 'react';
import { appConfig } from '@/platform/config';
import { t } from '@/next/i18n';
import { useMachines } from '@/next/stores/machines';
import Icon from '@/next/ui/icon';

type Waiting = { id: string; name: string };

export const ApprovalNotice = () => {
  const { hubUrl, basePath } = appConfig();
  const machines = useMachines();
  const [waiting, setWaiting] = useState<Waiting[]>([]);
  useEffect(() => {
    if (!hubUrl || !basePath.endsWith('/agents')) return;
    const controller = new AbortController();
    const check = async () => {
      const response = await fetch(hubUrl + '/api/me/machines?approval=1', {
        credentials: 'include',
        signal: controller.signal,
        cache: 'no-store',
      });
      if (!response.ok) return;
      const data = (await response.json()) as { awaitingApproval?: Waiting[] };
      if (!controller.signal.aborted) setWaiting(data.awaitingApproval ?? []);
    };
    void check().catch(() => undefined);
    return () => controller.abort();
  }, [hubUrl, basePath]);
  const pending = waiting.filter((item) => !machines?.some((m) => m.machine.id === item.id));
  if (!pending.length) return null;
  return (
    <div className="hx-approval" role="status">
      <Icon name="clock" size="sm" />
      <div>
        <strong>{t('next.approval.title')}</strong>
        <div>{pending.map((m) => m.name).join(', ')}</div>
        <div>{t('next.approval.note')}</div>
      </div>
      <button type="button" className="hx-hello__resume" onClick={() => window.location.reload()}>
        {t('next.approval.check')}
      </button>
    </div>
  );
};
