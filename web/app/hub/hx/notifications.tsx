import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

import { orgErrorText, refusedAccess } from '../org/api/errors';
import type { OrgApi } from '../org/api';
import type { AdminNotification, AdminNotifications } from '../org/api/notifications';
import { useOrg } from '../org/context';
import { inScope } from './notification-model';

interface FeedProps {
  api: Pick<OrgApi, 'adminNotifications' | 'setNotificationsRead' | 'trustMachine'>;
  staff: boolean;
  include: (n: AdminNotification) => boolean;
}

const useFeed = ({ api, staff, include }: FeedProps) => {
  const [data, setData] = useState<AdminNotifications | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const sequence = useRef(0);
  const invalidate = useCallback(() => ++sequence.current, []);

  // The org provider remounts on scope changes. Store only this session's responses in memory.
  // A slow poll started before a read/decision must not bring the previous badge back.
  const refresh = useCallback(() => {
    if (!staff) return;
    const generation = invalidate();
    api.adminNotifications().then(
      (next) => {
        if (sequence.current !== generation) return;
        setData(next);
        setError(null);
      },
      (e: unknown) => {
        if (sequence.current !== generation) return;
        setData(null);
        setError(orgErrorText(e));
      },
    );
  }, [api, staff, invalidate]);

  useEffect(() => {
    if (!staff) return;
    refresh();
    const update = () => {
      if (!document.hidden) refresh();
    };
    const timer = window.setInterval(update, 60_000);
    document.addEventListener('visibilitychange', update);
    return () => {
      invalidate();
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', update);
    };
  }, [staff, refresh, invalidate]);

  const mark = async (ids: string[], read: boolean) => {
    if (!staff || busy || !ids.length) return;
    setBusy(true);
    setError(null);
    const generation = invalidate();
    try {
      for (let i = 0; i < ids.length; i += 500) {
        const next = await api.setNotificationsRead(ids.slice(i, i + 500), read);
        if (sequence.current === generation) setData(next);
      }
      if (sequence.current !== generation) refresh();
    } catch (e) {
      if (refusedAccess(e)) setData(null);
      setError(orgErrorText(e));
    } finally {
      setBusy(false);
    }
  };

  const enabled = staff && (data === null || data.enabled);
  const items = useMemo(() => (enabled ? (data?.items ?? []).filter(include) : []), [data, enabled, include]);
  return {
    api,
    enabled,
    items,
    unread: items.filter((n) => !n.read).length,
    error,
    busy,
    loading: !data && !error,
    refresh,
    mark,
  };
};

const Notifications = createContext<ReturnType<typeof useFeed> | null>(null);

export const FeedProvider = ({ children, ...props }: FeedProps & { children: ReactNode }) => {
  const feed = useFeed(props);
  return <Notifications.Provider value={feed}>{children}</Notifications.Provider>;
};

export const NotificationsProvider = ({ children }: { children: ReactNode }) => {
  const { api, shell, scope } = useOrg();
  const staff = shell.viewer.role !== 'member' || shell.viewer.adminScope === 'instance';
  const include = useCallback((n: AdminNotification) => inScope(n, shell, scope), [shell, scope]);
  return (
    <FeedProvider api={api} staff={staff} include={include}>
      {children}
    </FeedProvider>
  );
};

export const useNotifications = () => {
  const feed = useContext(Notifications);
  if (!feed) throw new Error('NotificationsProvider is missing');
  return feed;
};
