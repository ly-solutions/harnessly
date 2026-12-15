// The new hub (the board «Хаб» one to one) for an organization that has `ui.hx` on. One chunk with its styles; every
// section is a chunk of its own, so the first screen does not wait for the others.
import './styles';

import { lazy, Suspense } from 'react';

import { Redirect } from '../lib/router';
import { useOrg } from '../org/context';
import type { Section } from '../org/types';
import { useHostUI } from './ext/host';
import { hxSectionsOf } from './nav';
import { NotificationsProvider, useNotifications } from './notifications';
import { HxShell } from './shell';

const SCREENS: Record<Section, ReturnType<typeof lazy>> = {
  notifications: lazy(() => import('./screens/notifications')),
  overview: lazy(() => import('./screens/overview')),
  analytics: lazy(() => import('./screens/analytics')),
  machines: lazy(() => import('./screens/machines')),
  teams: lazy(() => import('./screens/teams')),
  team: lazy(() => import('./screens/team')),
  env: lazy(() => import('./screens/env')),
  accounts: lazy(() => import('./screens/accounts')),
  efficiency: lazy(() => import('./screens/efficiency')),
  tools: lazy(() => import('./screens/tools')),
  settings: lazy(() => import('./screens/settings')),
  capabilities: lazy(() => import('./screens/capabilities')),
  extensions: lazy(() => import('./screens/extensions')),
  map: lazy(() => import('./screens/map')),
  profile: lazy(() => import('./screens/profile')),
};

const Screen = () => {
  const { section, shell, base, scope } = useOrg();
  const ui = useHostUI();
  const notifications = useNotifications();
  if (section === 'notifications' && !notifications.enabled) return <Redirect to={`${base}/overview`} />;
  const first = shell.tenants[0];
  if (scope.kind === 'org' && shell.viewer.role !== 'admin' && first) {
    return <Redirect to={`/o/${shell.org.slug}/${first.slug}/${section}`} />;
  }
  // The extensions' section waits for the answer: a link to it is not thrown away before the views are known.
  if (section === 'extensions' && ui === null)
    return <div className="hxh-wait" role="status" aria-label="Загрузка" />;
  if (
    !hxSectionsOf(
      shell.viewer.role,
      shell.features ?? [],
      (ui?.views.length ?? 0) > 0,
      shell.viewer.adminScope,
    ).includes(section)
  ) {
    return <Redirect to={`${base}/overview`} />;
  }
  const S = SCREENS[section];
  return (
    <Suspense fallback={<div className="hxh-wait" role="status" aria-label="Загрузка" />}>
      <S key={section} />
    </Suspense>
  );
};

const HxApp = () => (
  <NotificationsProvider>
    <HxShell>
      <Screen />
    </HxShell>
  </NotificationsProvider>
);

export default HxApp;
