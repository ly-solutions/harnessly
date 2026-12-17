import { useEffect, useState } from 'react';

import type { PendingMachine } from '../../../../next/workspace-ui/access';
import { useNow } from '../../../lib/hooks';
import { orgErrorText } from '../../../org/api/errors';
import { useOrg } from '../../../org/context';
import { noticeTime } from '../../notification-model';
import { useNotifications } from '../../notifications';
import { Btn } from '../../ui';

/** Only the server knows which machines this person can request, independent of the overall workspace status. */
export const useWorkspaceRequests = (enabled: boolean) => {
  const { api } = useOrg();
  const [pending, setPending] = useState<PendingMachine[]>([]);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);
  const { refresh } = useNotifications();
  const now = useNow(15_000, pending.length > 0);
  useEffect(() => {
    if (!enabled || busy) return;
    const controller = new AbortController();
    const update = () => {
      if (document.hidden) return;
      api.workspaceAccess(controller.signal).then(
        (rows) => {
          if (!controller.signal.aborted) setPending(rows);
        },
        () => {
          if (!controller.signal.aborted) setPending([]);
        },
      );
    };
    update();
    const timer = window.setInterval(update, 60_000);
    document.addEventListener('visibilitychange', update);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', update);
    };
  }, [api, enabled, busy, tick]);
  const send = async (id: string) => {
    if (!enabled || busy) return;
    setBusy(id);
    setError(null);
    try {
      setPending(await api.workspaceAccess(new AbortController().signal, id));
      refresh();
    } catch (e) {
      setError(orgErrorText(e));
    } finally {
      setBusy(null);
    }
  };
  return {
    pending,
    busy,
    error,
    now,
    send,
    refresh: () => {
      setError(null);
      setTick((n) => n + 1);
    },
  };
};

export const WorkspaceRequest = ({
  machine,
  requests,
}: {
  machine: PendingMachine;
  requests: ReturnType<typeof useWorkspaceRequests>;
}) => {
  const { now, busy, send } = requests;
  const wait = !!machine.retryAt && Date.parse(machine.retryAt) > now;
  const blocked = machine.state === 'blocked';
  const when = machine.requestedAt && noticeTime(machine.requestedAt, now);
  const retry = machine.retryAt && noticeTime(machine.retryAt, now);
  return (
    <div className="mx-request">
      <span className="sm" role="status">
        {blocked ? 'Нужно подключение администратором установки.' : 'Машина ждёт подтверждения.'}
        {when && (
          <>
            {' '}
            Заявка отправлена <time dateTime={when.dateTime}>{when.exact}</time>.
          </>
        )}
        {wait && retry && (
          <>
            {' '}
            Повторить можно после{' '}
            <time dateTime={retry.dateTime} title={retry.exact}>
              {retry.exact}
            </time>
            .
          </>
        )}
      </span>
      <Btn
        variant="outline"
        size="sm"
        busy={busy === machine.id}
        disabled={wait || busy !== null}
        onClick={() => void send(machine.id)}
      >
        {when ? 'Напомнить' : blocked ? 'Запросить подключение' : 'Запросить подтверждение'}
      </Btn>
    </div>
  );
};
