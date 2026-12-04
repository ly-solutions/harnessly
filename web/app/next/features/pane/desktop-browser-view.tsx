import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { t } from '@/next/i18n';
import { nativeShell, nativeShellNow, type INativeShell } from '@/next/lib/native/native';
import type { NativeMethods } from '@/next/lib/native/schema.gen';
import Icon from '@/next/ui/icon';
import { useChatPaneView } from '@/next/stores/pane-state';
import {
  BROWSER_LOCATION_VIEW,
  OPEN_URL_VIEW,
  supportsNativePane,
  type IOpenUrlAsk,
} from '@/next/features/browser/open-in-agent-browser';
import type { MachineId } from '@/next/protocol/v2';
import AgentBrowserView from './agent-browser-view';

type Bounds = NativeMethods['browser.pane.bounds']['params']['bounds'];
const HIDDEN: Bounds = { x: 0, y: 0, width: 0, height: 0 };
const BUSY_BOUNDS_BACKOFF_MS = [50, 100, 200, 400, 800, 1600];
const MODALS = '[aria-modal="true"], dialog[open]';
const OVERLAYS = '[role="dialog"], [role="menu"], [role="listbox"], [popover]:popover-open, .hx-pop-pos';
const label = (key: string) => t(`next.agentBrowser.${key}`);

const paneIsMoving = (element: HTMLElement): boolean =>
  element.closest('.hx-pane[data-panim], .hx-pane[data-resizing]') !== null;

function contentBounds(element: HTMLElement): Bounds {
  const box = element.getBoundingClientRect();
  const x = Math.max(0, Math.ceil(box.left));
  const y = Math.max(0, Math.ceil(box.top));
  return {
    x,
    y,
    width: Math.max(0, Math.floor(Math.min(box.right, window.innerWidth)) - x),
    height: Math.max(0, Math.floor(Math.min(box.bottom, window.innerHeight)) - y),
  };
}

// A native child sits above the page. Put it away when the page puts a dialog
// or a menu over the browser, and keep it clipped to the content slot.
function canShow(element: HTMLElement, bounds: Bounds): boolean {
  if (
    document.hidden ||
    !bounds.width ||
    !bounds.height ||
    getComputedStyle(element).visibility !== 'visible'
  )
    return false;
  if (
    Array.from(document.querySelectorAll(MODALS)).some(
      (dialog) => dialog.getClientRects().length > 0 && getComputedStyle(dialog).visibility === 'visible',
    )
  )
    return false;
  const { x, y, width, height } = bounds;
  for (const layer of document.querySelectorAll(OVERLAYS)) {
    if (layer.contains(element)) continue;
    for (const rect of layer.getClientRects()) {
      const left = Math.max(x, rect.left);
      const top = Math.max(y, rect.top);
      const right = Math.min(x + width, rect.right);
      const bottom = Math.min(y + height, rect.bottom);
      if (left >= right || top >= bottom) continue;
      // Check the overlap itself, including menus that fall between the slot's sample points.
      if (layer.contains(document.elementFromPoint((left + right) / 2, (top + bottom) / 2))) return false;
    }
  }
  const insetX = Math.min(8, width / 2);
  const insetY = Math.min(8, height / 2);
  return [
    [x + insetX, y + insetY],
    [x + width - insetX, y + insetY],
    [x + width / 2, y + height / 2],
    [x + insetX, y + height - insetY],
    [x + width - insetX, y + height - insetY],
  ].every(([px, py]) => {
    const overlay = document.elementFromPoint(px, py)?.closest(OVERLAYS);
    return !overlay || overlay.contains(element);
  });
}

function paneAddress(raw: string): string | null {
  const input = raw.trim();
  if (!input) return null;
  try {
    const url = new URL(/^([a-z][a-z0-9+.-]*:)?\/\//i.test(input) ? input : `https://${input}`);
    if ((url.protocol === 'http:' || url.protocol === 'https:') && !url.username && !url.password)
      return url.href;
  } catch {
    // Words entered in the address bar can be searched on the web.
  }
  return /[\s]/.test(input) ? `https://duckduckgo.com/?q=${encodeURIComponent(input)}` : null;
}

function DesktopBrowser({
  native,
  conv,
  page,
}: {
  native: INativeShell;
  conv: string;
  page: { url: string; loading: boolean } | null;
}) {
  const slot = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const [draft, setDraft] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [openAsk, setOpenAsk] = useChatPaneView<IOpenUrlAsk | null>(conv, OPEN_URL_VIEW, null);

  useEffect(() => {
    const element = slot.current;
    if (!element) return;
    let frame = 0;
    let retry: number | undefined;
    let failures = 0;
    let disposed = false;
    let last = '';
    const update = () => {
      frame = 0;
      const moving = paneIsMoving(element);
      const bounds = moving ? HIDDEN : contentBounds(element);
      const visible = !moving && canShow(element, bounds);
      const params = { tab: conv, bounds, visible };
      const key = visible ? JSON.stringify(params) : 'hidden';
      if (key === last) return;
      last = key;
      window.clearTimeout(retry);
      void native.call('browser.pane.bounds', params).then(
        () => {
          if (last === key) failures = 0;
        },
        (failure: unknown) => {
          if (disposed || last !== key) return;
          last = '';
          // Navigation holds the native pane briefly. Re-read the current slot once it can accept bounds.
          const pause = BUSY_BOUNDS_BACKOFF_MS[failures];
          if (pause !== undefined && String(failure).includes('the browser pane is busy')) {
            failures += 1;
            retry = window.setTimeout(schedule, pause);
          }
        },
      );
    };
    const schedule = () => {
      if (!disposed && !frame) frame = requestAnimationFrame(update);
    };
    // Bounds sent before the native tab exists are ignored. Its first loaded page
    // must get the current slot even if the rectangle did not change.
    const stopPage = native.on('browser.pane', (event) => {
      if (event.tab !== conv || event.loading) return;
      last = '';
      failures = 0;
      schedule();
    });
    const size = new ResizeObserver(schedule);
    size.observe(element);
    const layers = new MutationObserver(schedule);
    layers.observe(document.body, {
      subtree: true,
      childList: true,
      attributes: true,
      attributeFilter: [
        'aria-modal',
        'open',
        'hidden',
        'role',
        'class',
        'style',
        'data-state',
        'data-panim',
        'data-resizing',
      ],
    });
    window.addEventListener('resize', schedule);
    window.addEventListener('scroll', schedule, true);
    document.addEventListener('animationend', schedule, true);
    document.addEventListener('transitionend', schedule, true);
    document.addEventListener('toggle', schedule, true);
    document.addEventListener('visibilitychange', schedule);
    schedule();
    return () => {
      disposed = true;
      window.clearTimeout(retry);
      stopPage();
      cancelAnimationFrame(frame);
      size.disconnect();
      layers.disconnect();
      window.removeEventListener('resize', schedule);
      window.removeEventListener('scroll', schedule, true);
      document.removeEventListener('animationend', schedule, true);
      document.removeEventListener('transitionend', schedule, true);
      document.removeEventListener('toggle', schedule, true);
      document.removeEventListener('visibilitychange', schedule);
      void native
        .call('browser.pane.bounds', { tab: conv, bounds: HIDDEN, visible: false })
        .catch(() => undefined);
    };
  }, [conv, native]);

  const open = async (target: string) => {
    if (!slot.current || pending) return;
    const url = paneAddress(target);
    if (!url) {
      setError(label('desktopAddressError'));
      return;
    }
    const bounds = paneIsMoving(slot.current) ? HIDDEN : contentBounds(slot.current);
    setPending(true);
    setError(null);
    try {
      if (page) await native.call('browser.pane.go', { tab: conv, url });
      else await native.call('browser.pane.open.v2', { tab: conv, url, bounds });
      setDraft(null);
      input.current?.blur();
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : String(failure));
    } finally {
      setPending(false);
    }
  };

  const followAsk = useEffectEvent((request: IOpenUrlAsk) => {
    setOpenAsk(null);
    void open(request.url);
  });
  useEffect(() => {
    if (!openAsk || pending) return;
    const frame = requestAnimationFrame(() => followAsk(openAsk));
    return () => cancelAnimationFrame(frame);
  }, [openAsk, pending]);

  return (
    <div className="hx-tbrowser hx-agent-browser">
      <form
        className="hx-tbrowser__bar"
        onSubmit={(event) => {
          event.preventDefault();
          void open(draft ?? page?.url ?? '');
        }}
      >
        {(
          [
            { step: -1, icon: 'arrow-left', action: 'back' },
            { step: 1, icon: 'arrow-right', action: 'forward' },
            { step: 0, icon: 'rotate-cw', action: 'reload' },
          ] as const
        ).map(({ step, icon, action }) => (
          <button
            key={step}
            type="button"
            className="hx-head-btn"
            aria-label={t(`next.site.${action}`)}
            disabled={!page || pending}
            onClick={() => {
              void native.call('browser.pane.history', { tab: conv, step }).catch((failure) => {
                setError(failure instanceof Error ? failure.message : String(failure));
              });
            }}
          >
            <Icon name={icon} size="sm" />
          </button>
        ))}
        <input
          ref={input}
          className="hx-tbrowser__url"
          aria-label={t('next.pane.addressLabel')}
          placeholder={t('next.pane.address')}
          value={draft ?? page?.url ?? ''}
          spellCheck={false}
          autoComplete="off"
          onChange={(event) => setDraft(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Escape') setDraft(null);
          }}
        />
      </form>
      {error && (
        <p className="hx-native-browser__error" role="alert">
          {error}
        </p>
      )}
      <div
        className="hx-agent-browser__view hx-native-browser__surface"
        ref={slot}
        aria-label={label('screen')}
        aria-busy={pending || page?.loading}
      >
        {!page && <div className="hx-agent-browser__note">{label('desktopEmpty')}</div>}
      </div>
    </div>
  );
}

export default function DesktopBrowserView({
  url,
  machine,
  conv,
  machineBrowser,
}: {
  url: string;
  machine: MachineId;
  conv: string;
  machineBrowser: boolean;
}) {
  const [native, setNative] = useState<INativeShell | undefined>(() => {
    const shell = nativeShellNow();
    return supportsNativePane(shell) ? shell : undefined;
  });
  const [page, setPage] = useState<{ url: string; loading: boolean } | null>(null);
  const [location, setLocation] = useChatPaneView<'mac' | 'machine' | null>(
    conv,
    BROWSER_LOCATION_VIEW,
    null,
  );

  useEffect(() => {
    let dispose: (() => void) | undefined;
    let gone = false;
    void nativeShell().then((shell) => {
      if (gone || !supportsNativePane(shell)) return;
      dispose = shell.on('browser.pane', (event) => {
        if (event.tab === conv && typeof event.url === 'string') {
          setPage({ url: event.url, loading: event.loading === true });
        }
      });
      setNative(shell);
    });
    return () => {
      gone = true;
      dispose?.();
    };
  }, [conv]);

  const onMac =
    native !== undefined && (!machineBrowser || location === 'mac' || (location === null && page !== null));
  if (!native) return <AgentBrowserView url={url} machine={machine} conv={conv} />;
  return (
    <div className="hx-native-browser">
      {machineBrowser && (
        <div className="hx-native-browser__locations" role="group" aria-label={label('name')}>
          <button
            type="button"
            className="hx-head-btn"
            aria-pressed={!onMac}
            onClick={() => setLocation('machine')}
          >
            {label('onMachine')}
          </button>
          <button
            type="button"
            className="hx-head-btn"
            aria-pressed={onMac}
            onClick={() => setLocation('mac')}
          >
            {label('onMac')}
          </button>
        </div>
      )}
      <div className="hx-native-browser__body">
        {onMac ? (
          <DesktopBrowser native={native} conv={conv} page={page} />
        ) : (
          <AgentBrowserView url={url} machine={machine} conv={conv} />
        )}
      </div>
    </div>
  );
}
