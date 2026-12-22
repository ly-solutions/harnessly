// Harnessly Desktop with several servers or machines: the start page says, under its question, which server and which
// machine of it the new chat goes to, and lets the person pick another (features/desktop-sidebar/hub-menu.tsx). In a
// browser, or a desktop with one server and one machine, nothing is drawn.
import { useEffect, useMemo, useState } from 'react';
import { nativeShell } from '@/next/lib/native/native';
import HubMenu, { type IHubChoice } from '@/next/features/desktop-sidebar/hub-menu';
import { parseDesktopState, SERVER_STATE, type IDesktopState } from '@/next/features/desktop-sidebar/model';
import type { IMachinesShared } from '@/next/features/desktop-sidebar/merge';
import { t } from '@/next/i18n';

const call = (op: string, args: Record<string, unknown> = {}) =>
  nativeShell()
    .then((native) => (native?.has('desktop.call') ? native.call('desktop.call', { op, args }) : undefined))
    .catch(() => undefined);

/** The desktop's servers, as it says them; null in a browser. */
const useDesktopServers = (): IDesktopState | null => {
  const [state, setState] = useState<IDesktopState | null>(null);
  useEffect(() => {
    let gone = false;
    let stop = () => {};
    void nativeShell().then((native) => {
      if (gone || !native?.has('desktop.call')) return;
      if (native.has('desktop.state'))
        stop = native.on('desktop.state', (raw) => {
          if (!gone) setState(parseDesktopState(raw));
        });
      native
        .call('desktop.call', { op: 'state', args: {} })
        .then((raw) => {
          if (!gone) setState((was) => was ?? parseDesktopState(raw));
        })
        .catch(() => undefined);
    });
    return () => {
      gone = true;
      stop();
    };
  }, []);
  return state;
};

const STATE_NOTE = {
  connecting: 'next.desktopSidebar.state.connecting',
  offline: 'next.desktopSidebar.state.offline',
  auth: 'next.desktopSidebar.state.auth',
  incompatible: 'next.desktopSidebar.state.incompatible',
} as const;

const DesktopWhere = ({ machines }: { machines: IMachinesShared }) => {
  const state = useDesktopServers();
  const servers = useMemo<IHubChoice[]>(
    () =>
      (state?.servers ?? []).map((s) => ({
        id: s.id,
        name: s.name,
        note: s.state === SERVER_STATE.online ? '' : t(STATE_NOTE[s.state]),
      })),
    [state],
  );
  if (!state || (servers.length < 2 && machines.list.length < 2)) return null;
  return (
    <HubMenu
      variant="chip"
      servers={servers}
      server={state.active.server}
      machines={machines.list}
      machine={machines.current}
      onServer={(id) => void call('newChat', { server: id })}
      onMachine={machines.onPick}
      onAdd={() => void call('navigate', { path: 'settings/desktop' })}
    />
  );
};

export default DesktopWhere;
