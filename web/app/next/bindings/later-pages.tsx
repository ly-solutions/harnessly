// The pages the shell opens by address, each in its own chunk. Imported directly they all came with the
// first frame: Sinopia Studio, the review with CodeMirror, the settings and the apps' pages were 2.2 of the 3.7 MB of
// the shell's chunk an iPhone parses before it draws the chat. Now a page comes the first time it is opened, with a
// skeleton while it does, and a chunk that does not come says so with a retry (LazyView).
import { LaunchPending } from '@/next/ui/launch-window';
import PackageLaunch from '@/next/ui/package-launch';
import { keptInstalledApps } from '@/next/features/app-views/api';
import AppLaunch from '@/next/ui/app-launch';
import type { ComponentType, JSX, ReactNode } from 'react';
import LazyView, { preloadView } from '@/next/ui/lazy-view';
import { Delayed, Skeleton } from '@/next/ui/skeleton';
import { t } from '@/next/i18n';
import type * as AppMainPageModule from '@/next/bindings/app-main';
import type * as ReviewAppPageModule from '@/next/bindings/review-app';
import type * as AppAboutPageModule from '@/next/bindings/app-page';
import type * as AppDocPageModule from '@/next/bindings/app-doc';
import type * as RoutinesPageModule from '@/next/features/routines/routines-page';
import type * as AppsListPageModule from '@/next/bindings/apps-list';
import type * as HelpPageModule from '@/next/bindings/help';
import type * as AppsScreenModule from '@/next/bindings/apps';
import type * as SettingsScreenModule from '@/next/bindings/settings';
import type * as DesignlyViewModule from '@/next/bindings/designly';
import type * as DesignlySiteModule from '@/next/bindings/designly-site';
import type * as KitPageModule from '@/next/bindings/kit-page';
import type * as InviteAcceptModule from '@/next/features/designly/access/invite-accept';

const FALLBACK = (
  <Delayed>
    <Skeleton className="hx-lscreen__sk" />
  </Delayed>
);

// A page's type names its module (tsc -b writes declarations, and the pages' props interfaces are not exported).
type Later<M extends { default: (props: never) => unknown }> = (
  props: Parameters<M['default']>[0],
) => JSX.Element;

const loadSettings = () => import('@/next/bindings/settings');
const loadDesignly = () => import('@/next/bindings/designly');
const loadDesignlySite = () => import('@/next/bindings/designly-site');
// The load is made once per page, outside the component: LazyView keeps its lazy component per this function.
const later =
  <P extends object>(load: () => Promise<{ default: ComponentType<P> }>, splash?: ReactNode) =>
  (props: P) => (
    <LazyView
      load={load}
      props={props}
      launch={!!splash}
      fallback={splash ? <LaunchPending>{splash}</LaunchPending> : FALLBACK}
      title={t('next.load.screen')}
      size="page"
    />
  );

const loadAppMain = () => import('@/next/bindings/app-main');

// Read cached art only if Suspense actually needs its fallback.
const AppMainWait = ({ machine, id }: Pick<AppMainPageModule.IAppMainPageProps, 'machine' | 'id'>) => {
  const app = keptInstalledApps(machine)?.apps.find((item) => item.id === id);
  return app?.loadingImage ? (
    <LaunchPending>
      <PackageLaunch name={app.name} image={app.loadingImage} fallback={FALLBACK} />
    </LaunchPending>
  ) : (
    FALLBACK
  );
};
export const AppMainPage: Later<typeof AppMainPageModule> = (props) => (
  <LazyView
    load={loadAppMain}
    launch
    props={props}
    fallback={<AppMainWait machine={props.machine} id={props.id} />}
    title={t('next.load.screen')}
    size="page"
  />
);
export const ReviewAppPage: Later<typeof ReviewAppPageModule> = later(
  () => import('@/next/bindings/review-app'),
);
export const AppAboutPage: Later<typeof AppAboutPageModule> = later(() => import('@/next/bindings/app-page'));
export const AppDocPage: Later<typeof AppDocPageModule> = later(() => import('@/next/bindings/app-doc'));
export const AppsListPage: Later<typeof AppsListPageModule> = later(
  () => import('@/next/bindings/apps-list'),
);
export const RoutinesPage: Later<typeof RoutinesPageModule> = later(
  () => import('@/next/features/routines/routines-page'),
  <AppLaunch app="routines" />,
);
export const HelpPage: Later<typeof HelpPageModule> = later(() => import('@/next/bindings/help'));
export const AppsScreen: Later<typeof AppsScreenModule> = later(() => import('@/next/bindings/apps'));
export const SettingsScreen: Later<typeof SettingsScreenModule> = later(loadSettings);
export const DesignlyView: Later<typeof DesignlyViewModule> = later(
  loadDesignly,
  <AppLaunch app="designly" />,
);
export const DesignlySite: Later<typeof DesignlySiteModule> = (props) => (
  <LazyView
    load={loadDesignlySite}
    props={props}
    fallback={
      <div data-sinopia-loading="" style={{ display: 'contents' }}>
        {FALLBACK}
      </div>
    }
    title={t('next.load.screen')}
    size="page"
  />
);
export const KitPage: Later<typeof KitPageModule> = later(() => import('@/next/bindings/kit-page'));
export const InviteAccept: Later<typeof InviteAcceptModule> = later(
  () => import('@/next/features/designly/access/invite-accept'),
);

/** The pages fetched ahead of their first opening (bindings/shell.tsx): Settings and Sinopia Studio, the two the sidebar
 *  opens most. */
const WARM = {
  settings: () => preloadView(loadSettings),
  designly: () => preloadView(loadDesignly),
  site: () => preloadView(loadDesignlySite),
} as const;
export type TWarmPage = keyof typeof WARM;
export const isWarmPage = (name: string | undefined): name is TWarmPage => name !== undefined && name in WARM;

/** Fetches a page's chunk now; a failure is left to the page's own opening, which says it with a retry. */
export const warmPage = (name: TWarmPage): void => {
  WARM[name]().catch(() => undefined);
};
