import { LaunchFailed, useFrameLaunch } from '@/next/ui/launch-window';
import PackageLaunch from '@/next/ui/package-launch';
import { remoteObjectReport } from './space-context';
// An app's view in a sandboxed frame: shown through a preview slot (so it runs on an origin of its own, never the
// page's, and the preview's DevTools see it), and talked to only through the bridge (bridge.ts).
import { WIDGETS_APP } from '@/next/features/app-views/widgets';
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { watchQuickEdits } from '@/next/features/app-views/quick-edit-flash';
import { slotLeases } from '@/next/features/pane/slot-lease';
import { appStamp, watchAppUpdate } from '@/next/features/app-views/app-updates';
import { openPreview } from '@/next/core/net/preview';
import {
  callFiles,
  callFilesMore,
  callGit,
  callRun,
  callTerminalRead,
  callAgentsRun,
  callConnections,
  callAI,
  callSecretsPut,
  callBrowser,
  callSettings,
  callNotice,
  callSinopia,
  callStorage,
  callUpload,
  callWorkflow,
  callTool,
  APP_STATE,
  createViewSession,
  renewViewSession,
  type IAppView,
  type IInstalledApp,
} from '@/next/features/app-views/api';
import { watchChatEvents } from '@/next/features/app-views/chat-events';
import { subscribeFileChanges } from '@/next/features/app-views/file-events';
import { askFile } from '@/next/features/app-views/file-pick';
import { useMe } from '@/next/stores/me';
import {
  AppBridge,
  BridgeError,
  type IBridgeHandlers,
  type IBridgeLogEntry,
  type IViewContext,
  type TTarget,
  viewUser,
} from '@/next/features/app-views/bridge';
import AppFail from '@/next/features/app-views/app-fail';
import { logCall, logKey } from '@/next/features/app-views/bridge-log';
import { queueViewConsole, viewConsoleOf } from '@/next/features/app-views/view-console-report';
import { bridgeLine, consoleLine, queueViewLog } from '@/next/features/app-views/view-log-report';
import { cleanUrl, followTrace, journal, newTrace } from '@/next/core/journal';
import {
  frameReason,
  journalReason,
  journalSource,
  withTraceParam,
  type IFrameSeen,
} from '@/next/features/app-views/view-journal';
import {
  FAIL_REASON,
  HANDSHAKE_WAIT_MS,
  LOADING,
  SESSION_WAIT_MS,
  classifySessionError,
  failureOfViewError,
  keepTelling,
  nextFrameState,
  autoRetryable,
  AUTO_RETRY_MAX,
  AUTO_RETRY_MS,
  SLOW_HINT_MS,
  viewErrorOf,
  watchHandshake,
  withTimeout,
  type IFailure,
  type TFrameEvent,
  type TFrameState,
} from '@/next/features/app-views/frame-health';
import { pageOffer } from '@/next/features/app-views/page-tools';
import { askConfirm } from '@/next/features/app-views/confirm';
import {
  confirmText,
  connectText,
  consentText,
  runConnection,
  type IConnectionConnect,
} from '@/next/features/app-views/connections';
import { addMcp, loadMcp, startMcpSignIn } from '@/next/features/connections/mcp-api';
import { isConnRefusal } from '@/next/features/connections/api';
import { MESSAGE_TYPE, POPUP_FEATURES, POPUP_NAME } from '@/next/features/connections/mcp-signin';
import { routinesHandler } from '@/next/features/app-views/routines';
import { hostKeys } from '@/next/features/app-views/host-keys';
import { isBlankDocument, watchLoads } from '@/next/features/app-views/frame-loads';
import { isSpaceApp } from '@/next/features/app-views/service-health';
import { chatOf, useHostHandlers } from '@/next/features/app-views/host-handlers';
import { conversationsStore, useConversation } from '@/next/stores/conversations';
import { openAppTerminal } from '@/next/features/app-views/app-terminal';
import { openAddressTab, openAppTab } from '@/next/features/app-views/open';
import { agentRows, chatTarget, openConversation, watchAgents } from '@/next/features/app-views/agents';
import { objectTarget, shareTarget } from '@/next/features/app-views/target';
import { APP_OBJECT_RE } from '@/next/routes/app-object';
import { reaches, subscribeStorageChanges } from '@/next/features/app-views/storage-events';
import { viewTheme } from '@/next/features/app-views/theme';
import { sendMessage } from '@/next/commands/messages';
import { toast } from '@/next/ui/toast';
import { useTheme } from '@/platform/theme';
import Icon from '@/next/ui/icon';
import { t, locale } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';

/**
 * The frame: scripts and forms, no top navigation, and no allow-same-origin, so the view's origin is opaque: it cannot
 * reach the slot's storage or another app's view. What it keeps goes through the bridge. (The view server's CSP says
 * the same, for a frame made some other way.)
 */
/** The action an elevation dialog names, in the person's words. */
const elevationAction = (method: string): string => {
  if (method === 'harnessly/terminal.run') return t('next.appview.elevate.run');
  if (method === 'harnessly/process.start') return t('next.appview.elevate.start');
  if (method === 'harnessly/process.stop') return t('next.appview.elevate.stop');
  if (method === 'harnessly/preview.open') return t('next.appview.elevate.preview');
  if (method === 'harnessly/terminal.open') return t('next.appview.elevate.terminalOpen');
  if (method === 'harnessly/terminal.write') return t('next.appview.elevate.terminalWrite');
  if (method === 'harnessly/terminal.read') return t('next.appview.elevate.terminalRead');
  if (method === 'harnessly/browser.read') return t('next.appview.elevate.browserRead');
  if (method === 'harnessly/browser.drive') return t('next.appview.elevate.browserDrive');
  if (method === 'harnessly/ai.complete') return t('next.appview.elevate.ai');
  if (method === 'harnessly/agents.run') return t('next.appview.elevate.agentsRun');
  if (method === 'harnessly/pane.open') return t('next.appview.elevate.paneOpen');
  if (method === 'harnessly/secrets.put') return t('next.appview.elevate.secretsPut');
  if (method === 'harnessly/connections.call' || method === 'harnessly/connections.api')
    return t('next.appview.elevate.connections');
  return t('next.appview.elevate.other');
};
export const APP_FRAME_SANDBOX = 'allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox';
/**
 * A view the app's own server hosts runs on that server's origin (its own sign-in and storage work), which is never the
 * page's: frameSrc refuses the page's origin, so allow-same-origin gives it nothing of the host.
 */
export const REMOTE_FRAME_SANDBOX = `${APP_FRAME_SANDBOX} allow-same-origin allow-downloads`;
export const REMOTE_FRAME_ALLOW = 'clipboard-read; clipboard-write; fullscreen';

/** The remote view's address with the nonce in its fragment (never sent to its server; the shim takes it out). */
export const withNonce = (src: string, nonce: string): string => {
  const u = new URL(src);
  const rest = u.hash.replace(/^#/, '');
  u.hash = rest === '' ? `hl-nonce=${nonce}` : `${rest}&hl-nonce=${nonce}`;
  return u.href;
};
/**
 * Whether the frame's document that shook hands is still the one shown: a bridge made for it now would never hear a
 * handshake (the view sends one per document), so the frame must load the view anew instead.
 */
export const shookAlready = <F,>(
  shook: { frame: F; src: string } | null,
  frame: F,
  src: string | null,
): boolean => shook !== null && src !== null && shook.frame === frame && shook.src === src;
/** A sandboxed frame's messages carry this origin. */
const OPAQUE = 'null';
const MIN_HEIGHT = 48;
const MAX_HEIGHT = 640;
const HOST_VERSION = '1';
/** A view session lives an hour unused (the runtime's SessionIdle); a mounted view renews well inside that. */
const RENEW_MS = 10 * 60 * 1000;

/**
 * What a view's message to the chat says: always the real name of the app first, so the person sees who wrote. The view
 * supplies no name of its own, and what it supplies cannot start another line (a second «[App]» line would pass for
 * another writer).
 */
export const fromApp = (name: string, text: string): string =>
  `[${name.replace(/[[\]\r\n]+/g, ' ').trim()}] ${text.replace(/\s*[\r\n]+\s*/g, ' ').trim()}`;

/** A view at an address of the app's own server: https, another origin than the page's, no credentials; else null. */
export const frameSrc = (url: string, page: string): string | null => {
  try {
    const u = new URL(url);
    return u.protocol === 'https:' && u.origin !== page && u.username === '' && u.password === ''
      ? u.href
      : null;
  } catch {
    return null;
  }
};

/** A remote view may declare `{object}` in its entry; only a validated app object fills it. */
export const remoteViewUrl = (entry: string | undefined, data: unknown): string | undefined => {
  if (entry === undefined) return undefined;
  const template = entry.replace(/%7Bobject%7D/gi, '{object}');
  if (!template.includes('{object}')) return entry;
  const object =
    typeof data === 'object' && data !== null && 'object' in data
      ? (data as { object?: unknown }).object
      : null;
  if (typeof object !== 'string' || !APP_OBJECT_RE.test(object)) return undefined;
  return template.replaceAll('{object}', encodeURIComponent(object));
};

/** A failed host session never reloads a remote document; only a package view mounts anew. */
export const recoverViewSession = (remote: boolean, renew: () => void, reload: () => void): void => {
  if (remote) renew();
  else reload();
};

export interface IAppFrameProps {
  machine: MachineId;
  app: IInstalledApp;
  view: IAppView;
  target: TTarget;
  /** The port of the view server (installed apps' `viewPort`). */
  viewPort: number;
  conversation: ConvId | null;
  /** The chat shown beside the view when it is not the one the view's session is for; defaults to conversation. */
  shownChat?: ConvId | null;
  /** For a card: the data its tool returned. */
  data?: unknown;
  /** What the host adds or replaces: the chat's reading, a flow, a confirm dialog… */
  handlers?: IBridgeHandlers;
  /** A card grows to its content (up to a limit); a pane tab fills its room. */
  fit?: boolean;
  /** A new value mounts the view anew (the inspector's reload). */
  reloadToken?: number;
  onBridgeCall?: (entry: IBridgeLogEntry) => void;
  /** For a view of target `sinopia.<kind>`: the document it is shown in. */
  document?: string;
  /** The document may only be read: the view is told (`hl.context.readOnly`) and the bridge refuses what would change it. */
  readOnly?: boolean;
  /** A notification to send the view when `seq` changes (the Sinopia selection): the host's word, not the view's. */
  notice?: IViewNotice | null;
  /** The view belongs to the chat whatever its apps (an agent's own widget): it gets the chat without being turned on. */
  inChat?: boolean;
  /** A pane opened for an object, rather than to turn the app on in the chat. */
  objectPane?: boolean;
  /** What stands in the view's place while it starts, in place of its icon and name (a space's own shape). */
  skeleton?: ReactNode;
  /**
   * What the view published (context.publish), with the frame's place on screen, for the page around it: a space's
   * open board and selection. With it the view may publish before a chat exists: the page reads it.
   */
  onPublish?: (data: unknown, frame: DOMRect | null) => void;
  /** A Document API call of the view that went through (the host may do more: a comment also goes to the chat). */
  onSinopiaCall?: (method: string, params: Record<string, unknown>) => void;
  /** Where the app is the main thing: `hl.pane.open('object:<slug>')` opens one of its objects, `object:` its home. */
  onOpenObject?: (object: string | null) => void;
  /** Where the app is the main thing: `hl.pane.open('share:<slug>')` opens «Поделиться» of one of its objects. */
  onShareObject?: (object: string) => void;
}

export interface IViewNotice {
  seq: number;
  method: string;
  params: unknown;
}

interface IOpened {
  key: string;
  src: string | null;
  /** The view's session; null for a view the app's own server hosts. */
  session: string | null;
  /** The nonce of the view's pages; null for a view the app's own server hosts. */
  nonce: string | null;
  /** The preview slot the view is shown in, as the runtime names it. */
  slotOrigin?: string;
}

const isSlotTarget = (target: string) =>
  target === 'settings' ||
  target === 'onboarding' ||
  target === 'object-action' ||
  target === 'hub-settings' ||
  target === 'home';

const AppFrame = ({
  machine,
  app,
  view,
  target,
  viewPort,
  conversation,
  shownChat,
  data,
  handlers,
  fit = false,
  reloadToken = 0,
  onBridgeCall,
  document: doc,
  readOnly = false,
  notice = null,
  onSinopiaCall,
  onOpenObject,
  onShareObject,
  inChat = false,
  objectPane = false,
  skeleton,
  onPublish,
}: IAppFrameProps) => {
  const publishTo = useRef(onPublish);
  useEffect(() => {
    publishTo.current = onPublish;
  });
  const { resolvedTheme } = useTheme();
  const meState = useMe();
  const person = meState.k === 'ready' ? meState.me : null;
  const [frame, setFrame] = useState<HTMLIFrameElement | null>(null);
  const [opened, setOpened] = useState<IOpened | null>(null);
  const [height, setHeight] = useState(MIN_HEIGHT * 3);
  const [reload, setReload] = useState(0);
  // The view's own tries again after a failure that may pass (frame-health.ts autoRetryable); a manual retry starts
  // the count anew.
  const [autoTries, setAutoTries] = useState(0);
  // The key of the mount that has waited longer than SLOW_HINT_MS: the skeleton then says so.
  const [slowKey, setSlowKey] = useState('');
  // Is the view up? Only the handshake says so (frame-health.ts): the frame's `load` also fires for a 404 page.
  const [health, setHealth] = useState<{ key: string; state: TFrameState }>({ key: '', state: LOADING });
  // The most telling thing the view said about its failure before it was up; the timeout then says it.
  const seen = useRef<{ key: string; failure: IFailure } | null>(null);
  const bridge = useRef<AppBridge | null>(null);
  // A view on the app's own server is a site: its frame is shown at once, and the machine's session (which only the
  // bridge's calls need) is asked for beside it. A bridge call waits for it; the page never does.
  const heldSession = useRef<{ key: string; made: Promise<string> } | null>(null);
  const [lateSession, setLateSession] = useState<{ key: string; session: string } | null>(null);
  const [sessionRetry, setSessionRetry] = useState(0);
  // The chat the site's session was asked for; undefined until the first one.
  const sessionChat = useRef<string | null | undefined>(undefined);
  // This frame among the views of the chat that offer page tools.
  const frameId = useId();
  // A slot view holds a slot of its own: two views of one app on a page would share one cookie, and the second
  // one's session would replace the first one's.
  const lease = isSlotTarget(target) ? `app:${app.id}/${view.id}` : `app:${app.id}`;
  // An app that waits (for permission, a secret…) has no view to start: the card says so at once, and the key changes
  // when it stops waiting, so the view then starts anew.
  const waits = app.state === APP_STATE.waiting;
  // A new version of the app starts the view anew; it reopens what it had open from `data`.
  // A widget whose script did not change keeps its frame through an update of its markup: the page hands the new one in
  // as data.
  const installStamp = view.widget?.shell ? `shell:${view.widget.shell}` : appStamp(app);
  const key = `${machine}|${app.id}|${installStamp}|${view.id}|${viewPort}|${reload}|${reloadToken}|${waits ? 'w' : ''}`;
  const state: TFrameState = health.key === key ? health.state : LOADING;
  // The frame's key, by a name the bridge's effect does not shadow.
  const frameKey = key;
  // One trace for everything of this mount, from the page's ask for a session through the slot and the view server
  // to the view's calls, so `harnessly logs` reads one chain.
  const mountRef = useRef<{ key: string; trace: string; at: number } | null>(null);
  // Read in effects only: the first effect of a mount makes it.
  const mountOf = useCallback((k: string) => {
    if (mountRef.current?.key !== k) mountRef.current = { key: k, trace: newTrace('v-'), at: Date.now() };
    return mountRef.current;
  }, []);
  const send = useCallback(
    (event: TFrameEvent) =>
      setHealth((h) => {
        const was = h.key === key ? h.state : LOADING;
        return {
          key,
          state: nextFrameState(was, event, seen.current?.key === key ? seen.current.failure : null),
        };
      }),
    [key],
  );
  // Opening the app's pane window can turn it on. Opening one of its objects does not: the runtime also checks
  // activation for its session, in case the app was turned off after this frame last read the chat.
  const turnedOn = useConversation(conversation)?.apps?.includes(app.id) ?? false;
  const on = inChat || turnedOn || (conversation !== null && target === 'pane' && !objectPane);
  const chat = on ? conversation : null;
  // The chat beside the view, on in the app or not: only an app that may see the person's chats is told it.
  const next = shownChat === undefined ? conversation : shownChat;
  const beside = app.permissions.includes('agents.read') ? next : null;
  const work = useHostHandlers(machine, conversation, app, on);
  // The bridge is rebuilt only when the set of the chat's handlers changes, never for another chat.
  const workKeys = Object.keys(work).sort().join(',');

  // What the frame was last opened for, and on which slot: a view shown again after waiting out of sight (a kept screen
  // under Activity) runs the effect below again, and must not open a new session and load the view anew
  // while the one it shows is still its own.
  const remoteUrl = remoteViewUrl(view.url, data);
  const openedFor = useRef<{ sign: string; slot: number | null } | null>(null);
  // Whether the view needs the slot it opened in to stay its own: a widget does not.
  const slotKeepsCookie = target !== 'side';
  const openedNow = useRef(opened);
  useEffect(() => {
    openedNow.current = opened;
  });
  // Each app holds a slot of its own: a slot is one origin, and two apps on one would share it.
  useEffect(() => {
    let live = true;
    // A view on the app's own server does not start anew for another chat: its frame holds no session, the page asks
    // the session for the new chat beside it (below). A view the machine serves has its session in its address.
    const sign = [key, remoteUrl, view.path, lease, target, view.url ? '' : chat, doc, waits].join('|');
    const was = openedFor.current;
    if (
      openedNow.current?.key === key &&
      openedNow.current.src !== null &&
      was?.sign === sign &&
      (was.slot === null || !slotKeepsCookie || slotLeases.slotOf(lease) === was.slot)
    )
      return () => {
        live = false;
      };
    const fail = (failure: IFailure) => {
      if (live) send({ k: 'session-failed', failure });
    };
    const failText = (text: string) => fail({ reason: FAIL_REASON.refused, detail: text });
    const failError = (e: Error) => fail(classifySessionError(e.message));
    const slow = t('next.appfail.sessionTimeout', { s: SESSION_WAIT_MS / 1000 });
    // The session's request carries the mount's trace; the runtime keeps it with the session.
    const mount = mountOf(key);
    followTrace(mount.trace);
    journal(
      {
        level: 'info',
        src: journalSource(app.id),
        ev: 'view.open',
        app: app.id,
        view: view.id,
        trace: mount.trace,
        ...(chat === null ? {} : { chat }),
        ...(waits ? { text: `waiting: ${app.reason ?? ''}` } : {}),
      },
      machine,
    );
    if (waits) {
      fail({ reason: FAIL_REASON.waiting, detail: app.reason ?? '' });
      return () => {
        live = false;
      };
    }
    // A view the app's own server hosts needs no slot: the frame goes there directly, with a session the page holds.
    if (view.url) {
      const direct = frameSrc(remoteUrl ?? '', window.location.origin);
      if (direct === null) {
        failText(t('next.appview.badAddressWhy'));
        return;
      }
      const made = createViewSession(machine, {
        app: app.id,
        view: view.id,
        target,
        conversation: chat,
        ...(objectPane ? { noActivate: true } : {}),
        ...(doc === undefined ? {} : { document: doc }),
      }).then((m) => m.session);
      heldSession.current = { key, made };
      sessionChat.current = chat;
      made.then(
        (sid) => {
          if (live) setLateSession({ key, session: sid });
        },
        () => undefined,
      );
      // The nonce is the page's own here: it only ties the bridge to the document this frame was given.
      const pageNonce = (newTrace('n') + newTrace('')).replace(/[^A-Za-z0-9_-]/g, '');
      queueMicrotask(() => {
        if (!live) return;
        openedFor.current = { sign, slot: null };
        setOpened({ key, src: withNonce(direct, pageNonce), session: null, nonce: pageNonce });
      });
      return () => {
        live = false;
      };
    }
    if (view.path) {
      const slot = slotLeases.lease('port', lease);
      // The view server serves a view's files only under the token of a session the runtime issued for this mount.
      withTimeout(
        createViewSession(machine, {
          app: app.id,
          view: view.id,
          target,
          conversation: chat,
          ...(objectPane ? { noActivate: true } : {}),
          ...(doc === undefined ? {} : { document: doc }),
        }),
        SESSION_WAIT_MS,
        slow,
      )
        .then(async (made) => {
          if (made.path === undefined) throw new Error(t('next.appview.noEntry'));
          const o = await withTimeout(
            openPreview(machine, { kind: 'port', port: viewPort }, slot, made.path, [], 'path'),
            SESSION_WAIT_MS,
            slow,
          );
          // The address carries the mount's trace: a gateway in front of the machine logs a refusal with it.
          if (!live) return;
          openedFor.current = { sign, slot };
          setOpened({
            key,
            src: withTraceParam(o.enterUrl, mount.trace),
            session: made.session,
            nonce: made.nonce,
            slotOrigin: o.origin,
          });
        })
        .catch(failError);
    } else failText(t('next.appview.noEntry'));
    return () => {
      live = false;
    };
  }, [
    key,
    mountOf,
    send,
    waits,
    app.reason,
    machine,
    view.url,
    remoteUrl,
    view.path,
    view.id,
    viewPort,
    lease,
    app.id,
    target,
    objectPane,
    slotKeepsCookie,
    chat,
    doc,
  ]);

  // A new version of the app reaches the machine by itself: while the view is up, the page looks for it.
  // The install the frame stands on: a widget's update that leaves its script alone is not a new one.
  const stamp = installStamp;
  const latestApp = useRef(app);
  useEffect(() => {
    latestApp.current = app;
  });
  useEffect(() => watchAppUpdate(machine, { ...latestApp.current }), [machine, app.id, stamp]);

  // A site's frame stays when the chat changes (the first message made it): only its session follows the chat.
  useEffect(() => {
    if (!view.url || waits || sessionChat.current === undefined || sessionChat.current === chat) return;
    sessionChat.current = chat;
    const made = createViewSession(machine, {
      app: app.id,
      view: view.id,
      target,
      conversation: chat,
      ...(objectPane ? { noActivate: true } : {}),
      ...(doc === undefined ? {} : { document: doc }),
    }).then((m) => m.session);
    heldSession.current = { key, made };
    let live = true;
    made.then(
      (sid) => {
        if (live) setLateSession({ key, session: sid });
      },
      () => undefined,
    );
    return () => {
      live = false;
    };
  }, [view.url, view.id, waits, chat, machine, app.id, target, doc, key, sessionRetry, objectPane]);

  // The slot went to a page used less recently: ask again, and get another. Not for a widget: its page and its files are
  // loaded (a view's files go to the view server with no cookie), so a slot taken from it changes nothing, and asking again
  // made a stack of more widgets than slots take them from each other without end.
  useEffect(
    () =>
      slotKeepsCookie
        ? slotLeases.onTaken((taken) => {
            if (taken === lease) setReload((n) => n + 1);
          })
        : undefined,
    [lease, slotKeepsCookie],
  );

  const context = useMemo<IViewContext>(
    () => ({
      app: { id: app.id, version: app.version },
      target,
      view: view.id,
      theme: viewTheme(resolvedTheme === 'dark' ? 'dark' : 'light'),
      locale: locale(),
      chat: chat ? { id: chat } : null,
      ...(beside ? { shown: { chat: beside } } : {}),
      user: viewUser(person, doc !== undefined, readOnly),
      ...(readOnly ? { readOnly } : {}),
      ...(data === undefined ? {} : { data }),
    }),
    [app.id, app.version, target, view.id, resolvedTheme, chat, beside, data, readOnly, person, doc],
  );
  const latest = useRef({ context, onBridgeCall, onSinopiaCall, onOpenObject, onShareObject });
  useEffect(() => {
    latest.current = { context, onBridgeCall, onSinopiaCall, onOpenObject, onShareObject };
  });

  const slotted = opened?.key === key ? opened : null;
  const remote = view.url !== undefined;
  const shown = slotted;
  const ready = shown?.src != null;
  const session = shown?.session ?? null;
  const nonce = shown?.nonce ?? null;
  const src = shown?.src ?? null;
  const slotOrigin = shown?.slotOrigin ?? null;

  // A mounted view keeps its session while nobody uses it (a pane tab left open); if the runtime lost it, mount anew.
  const renewed = session ?? (lateSession?.key === key ? lateSession.session : null);
  useEffect(() => {
    if (renewed === null) return;
    const timer = window.setInterval(() => {
      renewViewSession(machine, renewed).catch(() =>
        recoverViewSession(
          remote,
          () => {
            sessionChat.current = undefined;
            setSessionRetry((n) => n + 1);
          },
          () => setReload((n) => n + 1),
        ),
      );
    }, RENEW_MS);
    return () => window.clearInterval(timer);
  }, [machine, renewed, remote]);

  // What the page sees of the frame itself: when its first document loaded, and a refusal of the page's own
  // policy. When the machine never saw the view's request, these are what the card can tell.
  const frameSeen = useRef<IFrameSeen | null>(null);
  useEffect(() => {
    if (!frame || src === null) return;
    const seenNow: IFrameSeen = { src, at: Date.now(), loadedAt: null, csp: null };
    frameSeen.current = seenNow;
    const mount = mountOf(key);
    const tags = { app: app.id, view: view.id, trace: mount.trace, ...(chat === null ? {} : { chat }) };
    const onLoad = () => {
      // The empty document is not the site: a site «up» on it would leave a white frame and no card.
      if (seenNow.loadedAt !== null || isBlankDocument(frame)) return;
      seenNow.loadedAt = Date.now();
      // A site is up when its page loaded: it shows its own states, and owes the host no handshake to be seen. A built-in
      // service's view (Доски, Документы) always shakes hands through its bridge shim: a load is not enough for it, since
      // a frame the site refused (frame-ancestors, a gateway's error page) loads too, white, and the card never came.
      if (remote && !isSpaceApp(app.id)) send({ k: 'handshake' });
      journal(
        {
          level: 'info',
          src: journalSource(app.id),
          ev: 'frame.load',
          url: cleanUrl(seenNow.src),
          dur: seenNow.loadedAt - seenNow.at,
          ...tags,
        },
        machine,
      );
    };
    let origin = '';
    try {
      origin = new URL(src, window.location.href).origin;
    } catch {
      origin = '';
    }
    const onCsp = (e: SecurityPolicyViolationEvent) => {
      if (origin === '' || !e.blockedURI.startsWith(origin)) return;
      if (!/^(frame-src|child-src|default-src)/.test(e.effectiveDirective)) return;
      seenNow.csp = e.effectiveDirective;
    };
    frame.addEventListener('load', onLoad);
    document.addEventListener('securitypolicyviolation', onCsp);
    return () => {
      frame.removeEventListener('load', onLoad);
      document.removeEventListener('securitypolicyviolation', onCsp);
    };
  }, [frame, src, machine, app.id, view.id, chat, key, mountOf, remote, send]);

  // The first document the frame loads is the view; any later load is a navigation, which ends the bridge. It is kept
  // apart from the bridge's effect so that a bridge made afresh later does not take the navigated page for the first.
  const navigated = useRef(false);
  useEffect(() => {
    navigated.current = false;
    if (!frame || src === null) return;
    return watchLoads(
      frame,
      () => {
        navigated.current = true;
        bridge.current?.dispose();
        bridge.current = null;
      },
      () => isBlankDocument(frame),
    );
  }, [frame, src]);

  // What depends on the chat lives beside the bridge, not in it: a view that shook hands keeps its bridge's
  // port, so the chat made by the first message, or another chat, must not make the bridge (and with it the frame) anew.
  // The bridge reads these refs when it is called.
  const chatNow = useRef({ chat, conversation, on, work });
  useLayoutEffect(() => {
    chatNow.current = { chat, conversation, on, work };
  });
  const offerRef = useRef<ReturnType<typeof pageOffer> | null>(null);
  // What the view offered the chat last: given again to the chat that comes later.
  const offered = useRef<{
    tools?: Parameters<ReturnType<typeof pageOffer>['tools']>[0];
    hooks?: boolean;
    context?: unknown;
  }>({});
  useEffect(() => {
    if (!frame || !ready) return;
    // Page tools and the published context reach the agent of the chat the app is on in; elsewhere they are refused.
    const offer =
      chat === null
        ? null
        : pageOffer(
            machine,
            chat,
            frameId,
            app.id,
            (id, name, args) => {
              bridge.current?.agentCall(id);
              bridge.current?.notify('harnessly/notifications/tool-call', { id, name, arguments: args });
            },
            (tool, shown) =>
              askConfirm(
                app.name,
                t('next.appview.pageToolConfirm', {
                  tool: tool.name,
                  action: tool.description || tool.name,
                  args: shown,
                }),
              ),
            (id, call) => {
              // The view decides in the agent's turn: its loud calls meanwhile are asked about, as a tool's are.
              bridge.current?.agentCall(id);
              bridge.current?.notify('harnessly/notifications/hook', {
                id,
                ...(typeof call === 'object' && call !== null ? call : {}),
              });
            },
          );
    offerRef.current = offer;
    if (offer) {
      const was = offered.current;
      if (was.tools) void Promise.resolve(offer.tools(was.tools)).catch(() => undefined);
      if (was.hooks !== undefined) void Promise.resolve(offer.hooks(was.hooks)).catch(() => undefined);
      if (was.context !== undefined) void Promise.resolve(offer.publish(was.context)).catch(() => undefined);
    }
    // The chat's events reach the view only for the kinds it subscribed to and holds events:<kind> for.
    const offChat =
      chat === null ? null : watchChatEvents(chat, (kind, params) => bridge.current?.event(kind, params));
    // A voice quick edit of the app's object: the view lights up what changed.
    const offEdits = watchQuickEdits(app.id, (flash) => bridge.current?.quickEdit(flash));
    return () => {
      offChat?.();
      offEdits();
      if (offerRef.current === offer) offerRef.current = null;
      offer?.drop();
    };
  }, [frame, ready, machine, chat, frameId, app.id, app.name]);

  // The document that shook hands, and where: a bridge made anew for it would wait for a handshake it never sends again.
  const shook = useRef<{ frame: HTMLIFrameElement; src: string } | null>(null);
  useEffect(() => {
    if (!frame || !ready || navigated.current) return;
    // The app as it is now: a fresh object of the same app (the list read again) is no reason for a new bridge.
    const app = latestApp.current;
    // The view's document already shook hands with a bridge of this frame and lives on: its port went with that bridge.
    // A new bridge for it would be dead (a comment's @harnessly never reached the agent), so the frame loads
    // the view anew, and the new document shakes hands with the new bridge.
    if (shookAlready(shook.current, frame, src)) {
      shook.current = null;
      journal(
        {
          level: 'warn',
          src: journalSource(app.id),
          ev: 'bridge.rebuilt',
          app: app.id,
          view: view.id,
          text: 'reload',
        },
        machine,
      );
      setReload((n) => n + 1);
      return;
    }
    let offFiles: { stop: () => void; sid: string } | null = null;
    const noChat = () => {
      throw new BridgeError('host_unavailable', 'page tools work in a chat the app is on in');
    };
    // The session of a bridge call: the mount's, or the one a site's frame did not wait for.
    const need = async (): Promise<string> => {
      if (session !== null) return session;
      const held = heldSession.current;
      if (held?.key !== frameKey) throw new BridgeError('host_unavailable', 'this view has no host session');
      try {
        return await held.made;
      } catch (e) {
        throw new BridgeError(
          'host_unavailable',
          e instanceof Error ? e.message : 'this view has no host session',
        );
      }
    };
    const host: IBridgeHandlers = {
      pageTools: (tools) => {
        offered.current.tools = tools;
        const offer = offerRef.current;
        return offer ? offer.tools(tools) : noChat();
      },
      pageToolResult: (id, answer) => offerRef.current?.result(id, answer),
      hooks: (want) => {
        offered.current.hooks = want;
        const offer = offerRef.current;
        return offer ? offer.hooks(want) : noChat();
      },
      publish: (data) => {
        const page = publishTo.current;
        page?.(data, frame.getBoundingClientRect());
        offered.current.context = data;
        const offer = offerRef.current;
        if (offer) return offer.publish(data);
        // The page around the view took it: nothing to refuse while there is no chat yet.
        if (page) return undefined;
        return noChat();
      },
      // The runtime reads the app, the target and the chat from the session; none of them is sent again.
      tool: async (name, args) => {
        const sid = await need();
        return callTool(machine, sid, name, args);
      },
      storage: async (op, scope, k, value, ifVersion) => {
        const sid = await need();
        return callStorage(machine, {
          session: sid,
          op,
          scope,
          key: k,
          value,
          ...(ifVersion === undefined ? {} : { ifVersion }),
        });
      },
      settings: async () => {
        const sid = await need();
        return callSettings(machine, sid);
      },
      upload: async (path, data) => {
        const sid = await need();
        return callUpload(machine, sid, path, data);
      },
      workflow: async (op, move) => {
        const sid = await need();
        return callWorkflow(machine, sid, op, move);
      },
      notice: async (op, params) => {
        const sid = await need();
        return callNotice(machine, sid, op, params);
      },
      files: async (op, path, text) => {
        const sid = await need();
        return callFiles(machine, sid, op, path, text);
      },
      filesMore: async (op, params) => {
        const sid = await need();
        const out = await callFilesMore(machine, sid, op, params);
        // The names of the changed files come by the machine's stream, to this view's sid only.
        if (op === 'watch' && offFiles === null)
          offFiles = {
            sid,
            stop: subscribeFileChanges(machine, sid, (paths) => bridge.current?.filesChanged(paths)),
          };
        if (op === 'unwatch') {
          offFiles?.stop();
          offFiles = null;
        }
        return out;
      },
      git: async (op, params) => {
        const sid = await need();
        return callGit(machine, sid, op, params);
      },
      run: async (op, params) => {
        const sid = await need();
        return callRun(machine, sid, op, params);
      },
      terminal: async (params, events) => {
        const sid = await need();
        return openAppTerminal(machine, sid, params, events);
      },
      browser: async (params) => {
        const sid = await need();
        return callBrowser(machine, sid, params);
      },
      ai: async (params) => {
        const sid = await need();
        return callAI(machine, sid, params);
      },
      secretsPut: async (params) => {
        const sid = await need();
        return callSecretsPut(machine, sid, params);
      },
      agentsRun: async (params) => {
        const sid = await need();
        return callAgentsRun(machine, sid, params);
      },
      connections: async (op, params) => {
        const sid = await need();
        return runConnection(op, params, {
          call: (body) => callConnections(machine, sid, { ...body, session: sid }),
          ask: (q) =>
            askConfirm(
              app.name,
              q.kind === 'consent'
                ? consentText(q.card, t)
                : q.kind === 'connect'
                  ? connectText(q.card, t)
                  : confirmText(q.change, t),
            ),
          connect: async (spec: IConnectionConnect) => {
            let popup: Window | null = null;
            if (spec.authMode === 'oauth') {
              try {
                popup = window.open('', POPUP_NAME, POPUP_FEATURES);
              } catch {
                popup = null;
              }
            }
            const added = await addMcp(machine, {
              url: '',
              name: spec.accountName ?? '',
              catalogId: spec.anotherAccountOf ? '' : spec.catalog,
              transport: null,
              header: null,
              ...(spec.anotherAccountOf ? { anotherAccountOf: spec.anotherAccountOf } : {}),
              authMode: spec.authMode,
            });
            if (!('ok' in added) || isConnRefusal(added.value)) {
              try {
                popup?.close();
              } catch {
                // ignore
              }
              return null;
            }
            const srv = added.value.server;
            if (srv.state === 'ok') {
              try {
                popup?.close();
              } catch {
                // ignore
              }
              return srv.id;
            }
            const started = await startMcpSignIn(
              machine,
              srv.id,
              window.location.origin,
              window.location.pathname,
              spec.extraScopes ? { extraScopes: true } : undefined,
            );
            if (!('ok' in started) || isConnRefusal(started.value)) {
              try {
                popup?.close();
              } catch {
                // ignore
              }
              return null;
            }
            const authUrl = started.value;
            if (popup && !popup.closed) {
              try {
                popup.location.href = authUrl;
                popup.focus();
              } catch {
                // ignore
              }
            } else {
              try {
                popup = window.open(authUrl, POPUP_NAME, POPUP_FEATURES);
              } catch {
                popup = null;
              }
            }
            return new Promise<string | null>((resolve) => {
              let settled = false;
              const finish = (id: string | null) => {
                if (settled) return;
                settled = true;
                window.removeEventListener('message', onMsg);
                window.clearInterval(poll);
                window.clearTimeout(timeout);
                resolve(id);
              };
              const onMsg = (ev: MessageEvent) => {
                if (ev.origin !== window.location.origin) return;
                const d = ev.data;
                if (typeof d !== 'object' || d === null) return;
                const m = d as Record<string, unknown>;
                if (m.type !== MESSAGE_TYPE || m.id !== srv.id) return;
                finish(m.ok === true ? srv.id : null);
              };
              window.addEventListener('message', onMsg);
              const poll = window.setInterval(async () => {
                const res = await loadMcp(machine, { serversOnly: true });
                if ('ok' in res && !isConnRefusal(res.value)) {
                  const found = res.value.servers.find((s) => s.id === srv.id);
                  if (found?.state === 'ok') finish(srv.id);
                }
              }, 2000);
              const timeout = window.setTimeout(() => finish(null), 5 * 60_000);
            });
          },
        });
      },
      routines: routinesHandler(machine),
      terminalRead: async (params) => {
        const sid = await need();
        return callTerminalRead(machine, sid, params);
      },
      previewOpen: async (port, path) => {
        if (!openAddressTab(`localhost:${port}${path === '/' ? '' : path}`))
          throw new BridgeError('host_unavailable', 'the right pane is not on this page');
      },
      elevate: (method, detail) =>
        askConfirm(app.name, t('next.appview.agentElevate', { action: elevationAction(method), detail })),
      pick: (accept) => {
        const chat = chatNow.current.chat;
        if (chat === null)
          throw new BridgeError('host_unavailable', 'a file is picked in a chat the app is on in');
        return askFile(app.name, machine, chat, accept);
      },
      chatSend: async (text) => {
        const { conversation, on } = chatNow.current;
        sendMessage(machine, { conversationId: chatOf(conversation, on), text: fromApp(app.name, text) });
      },
      agents: async () => agentRows(machine),
      paneOpen: async (to) => {
        const object = objectTarget(to);
        const openObject = latest.current.onOpenObject;
        if (object !== undefined) {
          if (!openObject)
            throw new BridgeError('invalid_params', 'objects open where the app is the main thing');
          openObject(object);
          return;
        }
        const shared = shareTarget(to);
        if (shared !== null) {
          const shareObject = latest.current.onShareObject;
          if (!shareObject)
            throw new BridgeError('invalid_params', 'objects are shared where the app is the main thing');
          shareObject(shared);
          return;
        }
        const chatId = chatTarget(to);
        if (chatId !== null) {
          // The bridge has checked agents.read. A conversation of another machine of the person opens too, when the
          // page holds it (its machine's sidebar group): a run the app started on that machine is opened in place.
          if (conversationsStore.get(chatId) === undefined)
            throw new BridgeError('invalid_params', 'no such conversation on this page');
          openConversation(chatId);
          return;
        }
        if (/^(beside|resume|new|stop!?):/.test(to)) {
          // Loaded on use, so the routes (which read the base path on load) stay out of the cards' imports.
          const { openWork } = await import('@/next/features/app-views/chat-handoff');
          if (await openWork(to, app.id, machine)) return;
        }
        if (!openAppTab(to))
          throw new BridgeError(
            'invalid_params',
            'only app:<id>[/<view>], chat:<id>, beside:<id>, resume:<id>, new:<provider>:<project>, stop:<id>, object:<slug> and share:<slug> open from a view',
          );
      },
      sinopia: async (method, params) => {
        const sid = await need();
        const result = await callSinopia(machine, sid, method, params);
        latest.current.onSinopiaCall?.(method, params);
        return result;
      },
      // A frame's toast is signed with the app's name: its words are the second line, never the host's own title.
      toast: (text, { tone, description }) =>
        void toast(app.name, { tone, description: description ? `${text} — ${description}` : text }),
      ...hostKeys(() => document.activeElement === frame),
      resize: (h) => setHeight(Math.min(MAX_HEIGHT, Math.max(MIN_HEIGHT, h))),
      // The chat's own (read, cards): the chat of the moment, through the ref.
      ...(Object.fromEntries(
        workKeys
          .split(',')
          .map((name) => [
            name,
            (...args: unknown[]) =>
              (chatNow.current.work as Record<string, ((...a: unknown[]) => unknown) | undefined>)[name]?.(
                ...args,
              ),
          ]),
      ) as IBridgeHandlers),
      // The host's own come last: the chat binding may read the chat or run a flow where a default has no way to.
      ...handlers,
    };
    // A remote view speaks from its own origin, and is answered only there.
    const remoteOrigin = remote && src !== null ? new URL(src).origin : null;
    // The chat is read when a line is written: the bridge outlives a change of it.
    const keyNow = () => logKey(app.id, chatNow.current.chat);
    // What the view reports goes to the debug section here and to the machine, where the CLI reads it.
    const report = (line: ReturnType<typeof bridgeLine>) =>
      line && queueViewLog(machine, app.id, view.id, line);
    const jsrc = journalSource(app.id);
    const mount = mountOf(frameKey);
    const tagsNow = () => {
      const c = chatNow.current.chat;
      return { app: app.id, view: view.id, trace: mount.trace, ...(c === null ? {} : { chat: c }) };
    };
    host.debugLog = (level, text) => {
      const at = Date.now();
      logCall(keyNow(), { method: `console.${level}`, permission: '', ok: false, message: text, at });
      report(consoleLine(level, text, at));
      if (level === 'error' || level === 'warn')
        journal({ at, level, src: jsrc, ev: 'view.console', text, ...tagsNow() }, machine);
    };
    const b = new AppBridge({
      frame: () => frame.contentWindow,
      origin: remoteOrigin ?? OPAQUE,
      replyTo: remoteOrigin ?? '*',
      app,
      context: latest.current.context,
      handlers: host,
      hostVersion: HOST_VERSION,
      onReady: () => {
        if (src !== null) shook.current = { frame, src };
        journal(
          { level: 'info', src: jsrc, ev: 'ui.initialize', dur: Date.now() - mount.at, ...tagsNow() },
          machine,
        );
        send({ k: 'handshake' });
      },
      ...(nonce === null ? {} : { nonce }),
      onCall: (entry) => {
        logCall(keyNow(), entry);
        report(bridgeLine(entry));
        if (!entry.ok && !entry.method.startsWith('console.'))
          journal(
            {
              at: entry.at,
              level: entry.code === 'host_unavailable' ? 'error' : 'warn',
              src: jsrc,
              ev: 'bridge',
              tool: entry.method,
              text: [entry.code, entry.message].filter(Boolean).join(': '),
              ...tagsNow(),
            },
            machine,
          );
        latest.current.onBridgeCall?.(entry);
      },
    });
    bridge.current = b;
    const onMessage = (event: MessageEvent) => void b.onMessage(event);
    window.addEventListener('message', onMessage);
    // A view that never connects shows nothing of why: the debug section says so, with the cause the machine's journal
    // knows (a file the slot refused, a request the preview blocked), and the card shows that cause too.
    const watchdog = window.setTimeout(() => {
      if (b.ready || bridge.current !== b) return;
      const known = seen.current?.key === mount.key ? seen.current.failure.detail : '';
      const asked =
        known === ''
          ? journalReason(machine, app.id, chatNow.current.chat, mount.at, mount.trace)
          : Promise.resolve(known);
      // The machine saw nothing of the view: the page says what it saw of the frame (a gateway, its own policy).
      const told = asked.then(async (why) => {
        // A site's page never passes the machine: «the machine did not see the request» would be about nothing there.
        if (why !== '' || b.ready || bridge.current !== b || remote) return why;
        const shownFrame = frameSeen.current;
        const r = await frameReason(shownFrame, mount.trace);
        if (r.text !== '')
          journal(
            {
              level: 'error',
              src: jsrc,
              ev: 'frame.gateway',
              url: cleanUrl(shownFrame?.src ?? ''),
              text: r.text,
              ...(r.status === undefined ? {} : { status: r.status }),
              ...tagsNow(),
            },
            machine,
          );
        return r.text;
      });
      void told.then((why) => {
        if (b.ready || bridge.current !== b) return;
        const base = `ui/initialize — host_unavailable: no handshake in ${HANDSHAKE_WAIT_MS / 1000} s`;
        const message =
          t('next.inspector.noHandshake', { s: HANDSHAKE_WAIT_MS / 1000 }) + (why === '' ? '' : ` — ${why}`);
        logCall(keyNow(), {
          method: 'ui/initialize',
          permission: '',
          ok: false,
          code: 'host_unavailable',
          message,
          at: Date.now(),
        });
        report({ level: 'bridge', text: why === '' ? base : `${base} — ${why}`, at: Date.now() });
        journal(
          {
            level: 'error',
            src: jsrc,
            ev: 'ui.initialize',
            text: why === '' ? base : `${base} — ${why}`,
            dur: Date.now() - mount.at,
            ...tagsNow(),
          },
          machine,
        );
        if (why !== '' && known === '')
          send({ k: 'session-failed', failure: { reason: FAIL_REASON.silent, detail: why } });
      });
    }, HANDSHAKE_WAIT_MS);
    return () => {
      window.clearTimeout(watchdog);
      window.removeEventListener('message', onMessage);
      if (offFiles !== null) {
        offFiles.stop();
        void callFilesMore(machine, offFiles.sid, 'unwatch', {}).catch(() => undefined);
      }
      b.dispose();
      bridge.current = null;
    };
  }, [
    frame,
    ready,
    session,
    nonce,
    machine,
    app.id,
    stamp,
    target,
    handlers,
    workKeys,
    frameId,
    remote,
    src,
    view.id,
    send,
    mountOf,
    frameKey,
  ]);

  // The view has HANDSHAKE_WAIT_MS from the moment its address is given to the frame; no handshake, no view. The wait
  // ends the moment the handshake comes (`state` leaves `loading`).
  const waiting = ready && state.k === 'loading';
  useEffect(() => {
    if (!waiting) return;
    const watch = watchHandshake(() => send({ k: 'timeout' }));
    return () => watch.cancel();
  }, [waiting, send, src]);

  // Slower than usual: the skeleton says so before anything has failed.
  useEffect(() => {
    if (state.k !== 'loading') return;
    const id = setTimeout(() => setSlowKey(key), SLOW_HINT_MS);
    return () => clearTimeout(id);
  }, [state.k, key]);

  // A failure that may pass is tried again once, under the skeleton, before the card.
  const retrying = state.k === 'failed' && autoTries < AUTO_RETRY_MAX && autoRetryable(state.failure);
  useEffect(() => {
    if (!retrying) return;
    const id = setTimeout(() => {
      setAutoTries((n) => n + 1);
      setReload((n) => n + 1);
    }, AUTO_RETRY_MS);
    return () => clearTimeout(id);
  }, [retrying]);

  const reportAllowed = app.permissions.includes('context.publish');
  useEffect(() => {
    const config = view.objectReport;
    if (!config || !reportAllowed || !view.url || !frame || !ready) return;
    const origin = new URL(view.url).origin;
    const publish = (object: string | null) => {
      const data = { object };
      publishTo.current?.(data, null);
      offered.current.context = data;
      void Promise.resolve(offerRef.current?.publish(data)).catch(() => undefined);
    };
    const clear = () => publish(null);
    const receive = (event: MessageEvent) => {
      const id = remoteObjectReport(event, frame.contentWindow, origin, config);
      if (id !== undefined) publish(id);
    };
    window.addEventListener('message', receive);
    frame.addEventListener('load', clear);
    return () => {
      window.removeEventListener('message', receive);
      frame.removeEventListener('load', clear);
      clear();
    };
  }, [reportAllowed, view.url, view.objectReport, frame, ready]);

  // What the view says before the SDK is up (the shim of every page, or the server's page of refusal): a file that did
  // not load, an exception, a blocked request. It goes to the journal, and the most telling of it is the card's reason.
  useEffect(() => {
    if (!frame || !ready) return;
    const logKeyOfApp = logKey(app.id, chat);
    const onMessage = (event: MessageEvent) => {
      if (event.source !== frame.contentWindow) return;
      const logged = viewConsoleOf(event.data);
      if (logged !== null && slotOrigin !== null) queueViewConsole(machine, slotOrigin, logged);
      const said = viewErrorOf(event.data);
      if (said === null) return;
      const failure = failureOfViewError(said, app.id);
      const mount = mountOf(key);
      seen.current = {
        key,
        failure: keepTelling(seen.current?.key === key ? seen.current.failure : null, failure),
      };
      const at = Date.now();
      const message = said.src === '' ? said.text : `${said.text} ${failure.detail || said.src}`.trim();
      logCall(logKeyOfApp, {
        method: said.kind === 'resource' ? 'view.file' : `view.${said.kind}`,
        permission: '',
        ok: false,
        message,
        at,
      });
      // The same line goes to the machine, where `harnessly app logs` reads it, and to the machine's
      // journal with the file's address and the mount's trace, where `harnessly logs` reads it.
      queueViewLog(machine, app.id, view.id, { level: 'error', text: message, at });
      journal(
        {
          at,
          level: 'error',
          src: journalSource(app.id),
          ev: said.kind === 'resource' ? 'resource' : `view.${said.kind}`,
          text: said.text,
          ...(said.src === '' ? {} : { url: cleanUrl(said.src) }),
          ...(said.status === null ? {} : { status: said.status }),
          app: app.id,
          view: view.id,
          trace: mount.trace,
          ...(chat === null ? {} : { chat }),
        },
        machine,
      );
      // A refusal of the view server is the answer, not a guess: the card needs no more waiting.
      if (said.kind === 'refused') send({ k: 'session-failed', failure });
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [frame, ready, machine, app.id, view.id, chat, key, send, mountOf, slotOrigin]);

  // `storage`: a key of the app's storage was written (by the agent, another view of the app, the view itself), told at
  // once from the runtime's stream. It names the scope and the key, never the value; the view reads the key again.
  // Only this app's, and an area of a chat or document only to the views of that chat or document.
  useEffect(() => {
    if (!ready) return;
    return subscribeStorageChanges(machine, (change) => {
      if (!reaches(change, { app, chat, document: doc })) return;
      // The person's connections changed: the view lists them again (hl.on('connections')).
      if (change.scope === 'connections') bridge.current?.notify('harnessly/notifications/connections', {});
      else
        bridge.current?.notify('harnessly/notifications/storage', { scope: change.scope, key: change.key });
    });
  }, [ready, machine, app, chat, doc]);

  // `agents`: the list of the person's conversations on this machine, or the status of one, changed. Told only to a
  // view that holds agents.read, with the rows themselves (no text); the view need not ask again.
  const readsAgents = app.permissions.includes('agents.read');
  useEffect(() => {
    if (!ready || !readsAgents) return;
    return watchAgents(machine, (agents) =>
      bridge.current?.notify('harnessly/notifications/agents', { agents }),
    );
  }, [ready, readsAgents, machine]);

  // `visibility`: the view is shown or hidden (its pane tab left, the pane folded, the page in the background).
  useEffect(() => {
    if (!frame || !ready) return;
    let inView = true;
    let told = true;
    const report = () => {
      const visible = inView && !document.hidden;
      if (visible === told) return;
      told = visible;
      bridge.current?.notify('harnessly/notifications/visibility', { visible });
    };
    const observer = new IntersectionObserver((entries) => {
      const last = entries[entries.length - 1];
      if (last) inView = last.isIntersecting;
      report();
    });
    observer.observe(frame);
    document.addEventListener('visibilitychange', report);
    return () => {
      observer.disconnect();
      document.removeEventListener('visibilitychange', report);
    };
  }, [frame, ready]);

  // The host's notice to the view (a new Sinopia selection); a view not up yet reads the selection when it starts.
  const noticed = useRef(notice?.seq ?? 0);
  useEffect(() => {
    if (notice === null || notice.seq === noticed.current) return;
    noticed.current = notice.seq;
    bridge.current?.notify(notice.method, notice.params);
  }, [notice]);

  // The page's tokens are read a frame later: the theme provider repaints the page in its own effect, after this one,
  // so read now they would still be the old theme's.
  useEffect(() => {
    const b = bridge.current;
    if (!b) return;
    const id = requestAnimationFrame(() =>
      b.setContext({ ...context, theme: viewTheme(context.theme.mode) }),
    );
    return () => cancelAnimationFrame(id);
  }, [context]);

  const holdLaunch = useFrameLaunch(key, state.k === 'loading', !!app.loadingImage);
  const showing = state.k === 'ready' && !holdLaunch;
  let skeletonText = t('next.appfail.loading', { name: app.name });
  if (retrying || (autoTries > 0 && state.k === 'loading'))
    skeletonText = t('next.appfail.retrying', { name: app.name });
  else if (slowKey === key) skeletonText = t('next.appfail.slow', { name: app.name });

  // `load` is not «up»: a 404 page loads too. The frame is shown once the view says it is ready; until then the skeleton
  // is over it, and when it did not start the card takes its place (the frame stays, hidden, in case it connects late).
  return (
    <div className="hx-appview__box" data-fit={fit || undefined} data-state={state.k}>
      {/* A frame of its own for each mount (HRN-1498): the same frame given the view's address again with only another
          #hl-nonce does not load a new document, and Chromium leaves it on about:blank — a white frame, no handshake. */}
      <iframe
        key={frameKey}
        ref={setFrame}
        className="hx-appview"
        data-state={state.k}
        inert={holdLaunch}
        title={view.title ?? app.name}
        sandbox={
          readOnly && app.id === WIDGETS_APP
            ? 'allow-scripts'
            : remote
              ? REMOTE_FRAME_SANDBOX
              : APP_FRAME_SANDBOX
        }
        referrerPolicy="no-referrer"
        allow={remote ? REMOTE_FRAME_ALLOW : ''}
        src={shown?.src ?? undefined}
        data-fit={fit || undefined}
        height={fit ? height : undefined}
      />
      {(state.k !== 'failed' || retrying) && (
        <div
          className="hx-appview__skeleton"
          data-state={retrying || holdLaunch ? 'loading' : state.k}
          aria-hidden={showing}
          aria-busy={!showing}
        >
          <PackageLaunch
            image={showing ? undefined : app.loadingImage}
            name={app.name}
            status={skeletonText}
            fallback={
              skeleton ??
              (target === 'side' ? (
                <>
                  <span className="hx-appview__skeleton-bar" />
                  <span className="hx-appview__skeleton-bar" />
                </>
              ) : (
                <>
                  <Icon name={app.icon || 'layout-grid'} />
                  <span className="hx-appview__skeleton-name">{skeletonText}</span>
                  <span className="hx-appview__skeleton-bar" />
                  <span className="hx-appview__skeleton-bar" />
                </>
              ))
            }
          />
        </div>
      )}
      {state.k === 'failed' && !retrying && <LaunchFailed />}
      {state.k === 'failed' && !retrying && (
        <AppFail
          machine={machine}
          app={app}
          failure={state.failure}
          logKey={logKey(app.id, chat)}
          conversation={conversation}
          compact={target === 'side'}
          onRetry={() => {
            setAutoTries(0);
            setReload((n) => n + 1);
          }}
        />
      )}
    </div>
  );
};

export default AppFrame;
