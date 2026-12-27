import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { MainFieldArea, OneFieldRoot } from '@/next/features/composer/one-field';
import { PortalContext } from '@/next/ui/portal';
import useDrawerSwipe from '@/next/features/shell/use-drawer-swipe';
import useSideMotion from '@/next/features/shell/use-side-motion';
import useRailPeek, { RailPeekContext } from '@/next/features/shell/use-rail-peek';
import useSidebarResize, {
  paintSidebarWidth,
  readSidebarWidth,
  writeSidebarWidth,
} from '@/next/features/shell/use-sidebar-width';
import { PRESENCE } from '@/next/ui/presence';
import { useCssTips } from '@/next/ui/css-tips';
import { usePhone } from '@/next/ui/use-media';
import { drawerState } from '@/next/features/shell/drawer-state';
import { t } from '@/next/i18n';
import DesktopWorkspaceSwitch from '@/next/features/shell/desktop-workspace-switch';

export interface IAppFrameProps {
  /** The desktop sidebar is folded to its rail. */
  rail: boolean;
  /** A screen that takes the whole window (an app, a design): the phone drawer is narrower there. */
  full?: boolean;
  /** The phone drawer is out. */
  drawerOpen: boolean;
  onDrawerChange: (open: boolean) => void;
  sidebar: ReactNode;
  /** Harnessly Desktop draws the sidebar beside the page (its shared sidebar): the window takes the whole width. */
  sidebarless?: boolean;
  /** The strip of tabs over the window (null: none, the window takes the whole height). */
  tabs?: ReactNode;
  /** The main window: header, stage. */
  children: ReactNode;
  /** The right pane: it stands on the window's body beside the stage (null: closed). */
  aside?: ReactNode;
  /** Layers over everything: dialogs, the search, toasts. */
  overlays?: ReactNode;
  /** The person's text size (Settings): the chat's messages and field are scaled by it, see chat.css. */
  textSize?: 's' | 'm' | 'l';
}

const PLAY = { wait: '0', on: '1', done: 'done' } as const;
type TPlay = (typeof PLAY)[keyof typeof PLAY];
/** The longest cascade of the entrance: the last day-group row starts at 560 + 24 × 45 ms and runs 560 ms. */
const ENTRANCE_MS = 2400;

/**
 * The page of the new interface: one dark surface, as the design has it. The sidebar lies on the page itself, the
 * window beside it is set apart by its tone only (no frames), and the right pane stands in the window. On the phone
 * the sidebar is a drawer over a full-screen window, pulled by a finger and dimmed behind, and the pane is a sheet.
 * Popups mount into its own portal, inside `.hx-root`.
 */
const AppFrame = ({
  rail: wantRail,
  full = false,
  drawerOpen,
  onDrawerChange,
  sidebar,
  sidebarless = false,
  tabs = null,
  children,
  aside = null,
  overlays,
  textSize = 'm',
}: IAppFrameProps) => {
  const phone = usePhone();
  const { drawer, inert, rail } = drawerState(drawerOpen, phone, wantRail);
  const appRef = useRef<HTMLDivElement>(null);
  const scrimRef = useRef<HTMLDivElement>(null);
  const portalRef = useRef<HTMLDivElement>(null);
  const mainRef = useRef<HTMLElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const stripRef = useRef<HTMLDivElement>(null);
  useDrawerSwipe({ app: appRef, scrim: scrimRef }, drawer === 'open', onDrawerChange);
  // The width the person dragged the sidebar's edge to, kept on this device (null: the design's).
  const [sideWidth, setSideWidth] = useState<number | null>(readSidebarWidth);
  useLayoutEffect(() => paintSidebarWidth(appRef.current, sideWidth), [sideWidth]);
  const resize = useSidebarResize(appRef, {
    onCommit: (width) => {
      writeSidebarWidth(width);
      setSideWidth(width);
    },
  });
  useSideMotion({ app: appRef, main: mainRef, body: bodyRef, strip: stripRef }, rail, sideWidth);
  // The folded sidebar opens over the window under a resting pointer: it is drawn open (data-side) while the grid
  // keeps the rail's column (data-peek); folding back, it is the rail again, narrowing over the window.
  const peek = useRailPeek(appRef, rail);
  // The CSS hints of the whole interface: one delay, no wait along a row, never over their control.
  useCssTips(appRef);
  const side = rail && peek !== PRESENCE.open ? 'closed' : 'open';
  // The entrance plays once the first frame is painted: sidebar from the left, the window, then the cascade inside.
  // Once it has played, what mounts later (another chat, a new row) has its own motion and does not replay it.
  const [play, setPlay] = useState<TPlay>(PLAY.wait);
  const [hidden, setHidden] = useState(() => document.hidden);
  useEffect(() => {
    const id = requestAnimationFrame(() => setPlay(PLAY.on));
    const onVis = () => setHidden(document.hidden);
    document.addEventListener('visibilitychange', onVis);
    return () => {
      cancelAnimationFrame(id);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, []);
  useEffect(() => {
    if (play !== PLAY.on || hidden) return;
    const timer = setTimeout(() => setPlay(PLAY.done), ENTRANCE_MS);
    return () => clearTimeout(timer);
  }, [play, hidden]);

  return (
    <PortalContext value={portalRef}>
      <div
        ref={appRef}
        className="hx-root hx-app"
        data-drawer={drawer}
        data-side={side}
        data-peek={peek ?? undefined}
        data-tabs={tabs ? 'on' : undefined}
        data-text={textSize}
        data-full={full || undefined}
        data-play={play}
        data-hidden={hidden || undefined}
        data-sidebar={sidebarless ? 'none' : undefined}
      >
        {/* Under the desktop's shared sidebar the servers are listed there: no switcher of the page's own. */}
        {!sidebarless && (
          <DesktopWorkspaceSwitch
            label={(name) => t('next.desktop.workspaces', { name })}
            failed={t('next.desktop.workspacesFailed')}
          />
        )}
        <div ref={scrimRef} className="hx-scrim" aria-hidden="true" onClick={() => onDrawerChange(false)} />
        <RailPeekContext.Provider value={peek === PRESENCE.open}>{sidebar}</RailPeekContext.Provider>
        {!sidebarless && (
          <div
            className="hx-side-split"
            aria-hidden="true"
            onPointerDown={resize.onPointerDown}
            onDoubleClick={resize.onDoubleClick}
          />
        )}
        {tabs && (
          <div ref={stripRef} className="hx-app__tabs">
            {tabs}
          </div>
        )}
        <main
          ref={mainRef}
          className="hx-main hx-enter"
          data-eb="120"
          data-ed="700"
          inert={inert || undefined}
        >
          <div ref={bodyRef} className="hx-main__body">
            <MainFieldArea>{children}</MainFieldArea>
            {aside}
          </div>
        </main>
        {overlays}
        <OneFieldRoot />
        <div ref={portalRef} className="hx-portal" />
      </div>
    </PortalContext>
  );
};

export default AppFrame;
