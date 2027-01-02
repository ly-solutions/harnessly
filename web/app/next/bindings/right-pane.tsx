// The open chat's right pane over the machine: the header's button, the tabs and what each shows. A tab is the
// launcher, the side chat (questions about this chat, the agent is not disturbed), an own terminal of the chat (a shell
// the machine keeps until the tab closes it) or a browser tab with its own history. Only tools the machine really has are offered; the rest of the design's list waits for its API.
import { copyWriter } from '@/next/offline/client';
import { WordedError } from '@/next/core/net/worded';
import { requestFilePlace } from '@/next/features/pane/file-place';
import {
  useCallback,
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type ReactNode,
} from 'react';
import PaneDrawer from '@/next/features/shell/pane-drawer';
import { isShareable } from '@/next/features/filedoc/api';
import { FileShareButton } from '@/next/features/filedoc/file-share';
import ToolPane, { TOOLS_TAB, type IPaneTab } from '@/next/features/pane/tool-pane';
import ToolsLauncher, { type ITool, type IToolGroup } from '@/next/features/pane/tools-launcher';
import {
  LAYOUT_TAB,
  clearLayoutAsk,
  setLayoutFronted,
  setLayoutSlot,
  setPaneShows,
  useLayoutEntry,
} from '@/next/features/designly/panel/layout-tab';
import MadeBlock from '@/next/features/pane/made-block';
import { ConsentAsks } from '@/next/features/app-consent/consent-ask';
import { heldTools, quietTools, toolOfRequest } from '@/next/features/pane/tools-order';
import { useChatMade } from '@/next/bindings/chat-made';
import BrowserTab from '@/next/bindings/browser-tab';
import { KeptBrowserSlot } from '@/next/features/app-views/kept-frames';
import { isChatPlace, type IPlace } from '@/next/features/pane/place';
import { deliveredViewOf } from '@/next/features/pane/delivered-kind';
import { crumbsOf } from '@/next/features/pane/crumbs';
import { downloadHref, saveFrom } from '@/next/features/pane/download';
import { useFolderUploads } from '@/next/legacy/folder-uploads';
import FileMenu from '@/next/features/pane/file-menu';
import SideChat from '@/next/features/pane/side-chat';
import { SideFloat } from '@/next/features/pane/side-float';
import { onOpenSubagent, openSubagent } from '@/next/features/subagents/open';
import AppTab from '@/next/features/app-views/app-tab';
import PinnedAppTab, { PINNED_APP_TAB, usePinnedApp } from '@/next/features/app-views/pinned-tab';
import { useInstalledApps } from '@/next/features/app-views/api';
import { onOpenAddressTab, onOpenAppTab, openAppTab } from '@/next/features/app-views/open';
import { workflowsOf } from '@/next/features/workflows/run';
import { askBoard, onOpenNotePage } from '@/next/features/designly/open-note';
import { onOpenAttached } from '@/next/features/pane/open-attached';
import type { MadeItem, MessageRef } from '@/next/protocol/v2';
import { loadKindDocs } from '@/next/features/app-catalog/api';
import { goTo, ROUTE } from '@/next/routes/routes';
import { openPlace } from '@/next/features/pane/open-place';
import { deviceSiteOf } from '@/next/features/pane/device-site';
import { DeviceSiteView } from '@/next/features/pane/device-site-view';
import { opensOutside, openOutside } from '@/next/features/chat/pane-sites';
import { useSubagents } from '@/next/bindings/subagents';
import { AutomationPane, syncAutomationIntents } from '@/next/bindings/automation-chat';
import { setPaneOpen } from '@/next/bindings/pane-open';
import LazyFileEditor from '@/next/features/pane/editor/lazy';
import { useFileLook } from '@/next/features/pane/use-file-changes';
import {
  findFiles,
  findText,
  entryOp,
  listFolder,
  readFile,
  readGitSide,
  saveFile,
} from '@/next/features/pane/chat-files-api';
import type { ICompare } from '@/next/features/pane/editor/file-editor';
import { addQuote } from '@/next/stores/quotes';
import { useFileEdits, type IFileEdits } from '@/next/bindings/file-edits';
import Modal from '@/next/features/shell/modal';
import { Button } from '@/next/ui/button';
import type { IDraft } from '@/next/features/pane/editor/file-editor';
import { useSideChat } from '@/next/bindings/side-chat';
import { onSideAsk } from '@/next/stores/side-ask';
import Icon from '@/next/ui/icon';
import LazyView from '@/next/ui/lazy-view';
import { CLIENT_ID } from '@/next/bindings/agent-terminal';
import { openPaneShell, restorePaneShells } from '@/next/bindings/pane-shell';
import type { ChatTerminal } from '@/next/features/chat/types';
import { useOffline } from '@/next/offline/net';
import { pageText } from '@/next/bindings/outcome';
import { closeTerminal, loadOpenTarget, loadTasks } from '@/next/commands/pages';
import { machineApi, runtimeSocket } from '@/next/core/net/machine';
import { useConnection, useLinkRestored } from '@/next/stores/connection';
import { nativeShell } from '@/next/lib/native/native';
import {
  BROWSER_LOCATION_VIEW,
  OPEN_URL_VIEW,
  supportsNativePane,
} from '@/next/features/browser/open-in-agent-browser';
import { useBackground } from '@/next/stores/conversation';
import { hasFeature, useMachines } from '@/next/stores/machines';
import type {
  ConvId,
  MachineId,
  Conversation,
  DirListing,
  FileContent,
  OpenTarget,
  Task,
  TurnOutput,
} from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';
import { usePresence } from '@/next/ui/presence';
import { plural, t } from '@/next/i18n';
import {
  ChatTaskTab,
  isLegacyTab,
  legacyTaskTitle,
  useLegacyPane,
  type ILegacyPane,
  type TLegacyHandoff,
} from '@/next/legacy/pane';
import {
  MACHINE,
  browserAt,
  placeAppObject,
  placeDeviceSite,
  placeRequest,
  type IPaneTabs,
  type TTab,
} from '@/next/features/pane/pane-tabs';
import { claimedBySpace } from '@/next/features/pane/space-claim';
import { objectPlaceOf } from '@/next/features/pane/doc-link';
import {
  liftedTitle,
  endsHidden,
  requestOf,
  requestsOf,
  type IPaneIntent,
  type IPaneRequest,
} from '@/next/features/pane/intents';
import { liftedFrom, liftedFromLegacy, markLifted } from '@/next/features/pane/lifted-from';
import { usePaneIntents } from '@/next/bindings/pane-intents';
import { designWorksOf, NO_WORKS, sameWorks, useDesignFull } from '@/next/bindings/design-full';
import type { IDesignWork } from '@/next/features/designly/edit-ask';
import { usePhone } from '@/next/ui/use-media';
import { KEY_SCOPE } from '@/next/features/keys/commands';
import { useKeys } from '@/next/features/keys/use-keys';
import { useKeyHint } from '@/next/features/keys/keys-help';
import { envAppOn } from '@/next/features/app-main/chat-apps';
import {
  chatPaneOf,
  chatPanes,
  markUsed,
  paneKeyOf,
  useShownChatPane,
  type IChatPane,
} from '@/next/stores/pane-state';
import { conversationsStore, convsLoadedStore } from '@/next/stores/conversations';
import { useAppsDebug } from '@/next/features/app-views/debug-mode';
import { OPEN_PANE_TAB_EVENT, type IPaneTabRequest } from '@/next/legacy/handed';

// The views a tab shows come in their own chunk the first time that tab opens, not with the page (a shell is xterm).
const later =
  <P extends object>(load: () => Promise<{ default: ComponentType<P> }>) =>
  (props: P) => <LazyView load={load} props={props} fallback={null} title={t('next.load.screen')} />;
const ShellView = later(() => import('@/next/features/pane/shell-view'));
const PlanView = later(() => import('@/next/features/pane/plan-view'));
const SubagentView = later(() => import('@/next/features/pane/subagent-view'));
const MachineTab = later(() => import('@/next/bindings/machine-tab'));
const DesignlyPane = later(() => import('@/next/bindings/designly-pane'));

/** A design opened beside the chat, full screen: Sinopia Studio with this chat; a document of an app's type, its own page.
 *  Without a chat (the start page's pane) the design opens on its own. */
export const openDesignFull = async (machine: MachineId, design: string, chat?: ConvId, edit = false) => {
  const docs = await loadKindDocs(machine).catch(() => []);
  const editing = edit ? { edit: true } : {};
  goTo(
    docs.some((d) => d.document === design)
      ? { kind: ROUTE.appDoc, id: design, chat, ...editing }
      : { kind: ROUTE.site, id: design, chat, machine, ...editing },
  );
};
const FilesView = later(() => import('@/next/features/pane/files-view'));
const UploadsStrip = later(() => import('@/next/legacy/uploads-strip'));
const DeliveredView = later(() => import('@/next/features/pane/delivered-view'));
const DesktopBrowserView = later(() => import('@/next/features/pane/desktop-browser-view'));

/** The launcher's tools in the design's order; one not named keeps its place after them. */
const TOOL_ORDER = [
  'side',
  'plan',
  'L:changes',
  'subagents',
  'files',
  'L:gallery',
  'L:artifacts',
  'L:peers',
  'L:economics',
  'terminal',
  'shell',
  'browser',
  'agent-browser',
  'machine',
  'L:gitlab',
  'designly',
  'L:vault',
] as const;
const rankOf = (id: string): number => {
  const at = (TOOL_ORDER as readonly string[]).indexOf(id);
  return at < 0 ? TOOL_ORDER.length : at;
};

/** The side chat's window: its exit, and the pause between the tab going and the window coming. */
const FLOAT_OUT_MS = 200;
const FLOAT_SWAP_MS = 120;
/** The question about unsaved text sinks out as long as a dialog does. */
const LEAVE_EXIT_MS = 220;
/** No request is the runtime's own: all of them may bring the pane out. */
const NO_REQUESTS: ReadonlySet<IPaneRequest> = new Set();

let tabSeq = 0;
/** Unique across reloads too: a chat's pane keeps its tabs (stores/pane-state.ts). */
const nextId = () => `p${Date.now().toString(36)}${(++tabSeq).toString(36)}`;

/** One line about each tool that comes from Legacy's pane, under its name in the tools. */
const LEGACY_HINTS: Record<string, string> = {
  'L:changes': 'next.pane.hint.changes',
  'L:gallery': 'next.pane.hint.gallery',
  'L:artifacts': 'next.pane.hint.artifacts',
  'L:peers': 'next.pane.hint.peers',
  'L:economics': 'next.pane.hint.economics',
  'L:gitlab': 'next.pane.hint.gitlab',
  'L:vault': 'next.pane.hint.vault',
};

/** «Открыто: N» for the tools that can have several tabs; nothing while there are none. */
/** The id of an app's tile in the tools: the prefix, then the app's id. */
const APP_TOOL = 'app:';

const openCount = (tabs: readonly TTab[], kind: TTab['kind']): string | undefined => {
  const n = tabs.filter((x) => x.kind === kind).length;
  return n > 0 ? t('next.pane.liveOpen', { n }) : undefined;
};

const tabInfo = (
  tab: TTab,
  machine: string,
  chat: string,
  appName: (id: string) => string | null,
): IPaneTab & { sub: string } => {
  if (tab.kind === 'automation')
    return { id: tab.id, icon: 'workflow', name: t('next.automation.label'), sub: '' };
  if (tab.kind === 'task')
    return {
      id: tab.id,
      icon: 'file-text',
      name: legacyTaskTitle(tab.target),
      sub: tab.target,
    };
  if (tab.kind === 'app')
    return {
      id: tab.id,
      icon: 'app-window',
      name: appName(tab.app) ?? tab.app,
      sub: t('next.appview.tabHint'),
    };
  if (tab.kind === 'side')
    return {
      id: tab.id,
      icon: 'message-square-text',
      name: t('next.pane.side'),
      sub: t('next.pane.sideAbout', { title: chat }),
    };
  if (tab.kind === 'plan')
    return { id: tab.id, icon: 'list-checks', name: t('next.pane.plan'), sub: t('next.pane.planHint') };
  if (tab.kind === 'subagent')
    return { id: tab.id, icon: 'workflow', name: t('next.subs.pane'), sub: t('next.subs.paneHint') };
  if (tab.kind === 'machine')
    return { id: tab.id, icon: 'cpu', name: t('next.pane.machine'), sub: t('next.pane.machineHint') };
  if (tab.kind === 'designly')
    return { id: tab.id, icon: 'palette', name: t('next.pane.designly'), sub: t('next.pane.designlyHint') };
  if (tab.kind === 'files')
    return {
      id: tab.id,
      icon: 'files',
      name: (tab.file && tab.path.split('/').pop()) || t('next.pane.files'),
      sub: tab.path || t('next.pane.filesRoot'),
    };
  if (tab.kind === 'agent-browser')
    return {
      id: tab.id,
      icon: 'agent-browser',
      name: t('next.agentBrowser.name'),
      sub: t('next.agentBrowser.hint'),
    };
  if (tab.kind === 'shell') return { id: tab.id, icon: 'terminal', name: t('next.pane.shell'), sub: machine };
  if (tab.kind === 'device-site')
    return {
      id: tab.id,
      icon: 'globe',
      name: deviceSiteOf(tab.address)?.host ?? t('next.pane.browser'),
      sub: t('next.pane.deviceNetwork'),
    };
  const at = tab.hist[tab.hi];
  return {
    id: tab.id,
    icon: 'globe',
    name: at ? (at.title ?? at.text.split('/')[0]) : t('next.pane.newTab'),
    sub: at ? at.text : t('next.pane.browser'),
  };
};

/** How long the plan waits after the agent's state moved before it asks again (there is no event for the plan). */
const PLAN_DEBOUNCE_MS = 1000;

/** The plan, asked again as the agent works: on every change of its state, a second after it. */
const PlanTab = ({ conv }: { conv: Conversation }) => {
  const [tasks, setTasks] = useState<Task[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  // The link coming back asks again, quietly: the plan on screen stays until the new one is here.
  const restored = useLinkRestored(conv.machineId);
  const moved = `${conv.state.k}|${conv.state.since}|${conv.lastActivityAt}|${attempt}|${restored}`;
  useEffect(() => {
    let live = true;
    const timer = window.setTimeout(() => {
      void loadTasks(conv.machineId, conv.id).then((res) => {
        if (!live) return;
        if ('ok' in res) {
          setTasks(res.value);
          setError(null);
        } else setError(pageText(res));
      });
    }, PLAN_DEBOUNCE_MS);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [conv.machineId, conv.id, moved]);
  return (
    <PlanView
      tasks={tasks}
      error={error}
      onRetry={() => {
        setError(null);
        setAttempt((n) => n + 1);
      }}
    />
  );
};

/** The subagents the chat started, drawn off the stores; the one asked for comes open. */
const SubagentTab = ({ conv, focus }: { conv: Conversation; focus: string | null }) => {
  const tasks = useBackground(conv.id);
  const workflows = useMemo(() => workflowsOf(tasks), [tasks]);
  return <SubagentView agents={useSubagents(conv.id)} workflows={workflows} focus={focus} />;
};

/** A path of the chat's folder made absolute; an absolute one stays. */
/** The folder of the machine a tab is in: its own, or its file's; null for the chat's folder. */
const machineFolderOf = (path: string, file: boolean): string | null => {
  if (!path.startsWith('/')) return null;
  if (!file) return path;
  return path.slice(0, path.lastIndexOf('/')) || '/';
};

/** A failure asking again may cure: the link's (no answer, the network) or the machine's own; never a refusal. */
/** The biggest text, in characters, that the pane reads again every few seconds to follow the disk. */
const FOLLOW_MAX = 1_000_000;

const retryable = (failure: Error) =>
  !(failure instanceof WordedError) ||
  failure.code === 'network' ||
  failure.code === 'http' ||
  (failure.status ?? 0) >= 500;

const absIn = (cwd: string, path: string) =>
  path.startsWith('/') ? path : `${cwd.replace(/\/+$/, '')}/${path}`;

interface IShownFile {
  key: string;
  listing: DirListing | null;
  file: FileContent | null;
  /** What the editor opens with: the text an earlier visit left unsaved, or the disk's. */
  initial: IDraft | null;
  error: string | null;
  /** The failure was the link's: asking again may help; a refusal it would not change. */
  retry: boolean;
}

/** The chat's folder: the place on screen is the tab's, so the crumbs survive a switch of tabs. A file opens in the
 *  editor; leaving it with unsaved text asks first. */
export const FilesTab = ({
  conv,
  tab,
  edits,
  guard,
  onChange,
  onOpenBeside,
  tools,
}: {
  /** The chat, or the machine's own place on the start page (features/pane/place.ts). */
  conv: IPlace;
  tab: Extract<TTab, { kind: 'files' }>;
  edits: IFileEdits;
  guard: (tabs: readonly string[], run: () => void) => void;
  onChange: (tab: Extract<TTab, { kind: 'files' }>) => void;
  /** Opens a file or a folder in a tab of its own beside this one. */
  onOpenBeside: (path: string, kind: 'file' | 'directory') => void;
  /** The open text file's controls, in the folder's head row beside the crumbs. */
  tools: ReactNode;
}) => {
  const [shown, setShown] = useState<IShownFile | null>(null);
  // A zip, a picture, a PDF or a file to be saved is not read as text: the pane shows it its own way.
  const delivered = tab.file ? deliveredViewOf(tab.path) : null;
  // A new epoch is the disk's text read again over the editor's.
  const [epoch, setEpoch] = useState(0);
  // A folder is read again when the link comes back; a file is not, the text in the editor is the person's.
  const restored = useLinkRestored(conv.machineId);
  const listingAgain = tab.file ? 0 : restored;
  const key = `${tab.file ? 'f' : 'd'}:${tab.path}:${epoch}`;
  const { draftOf } = edits;
  useEffect(() => {
    const abort = new AbortController();
    const asked = `${tab.file ? 'f' : 'd'}:${tab.path}:${epoch}`;
    const done = (next: Omit<IShownFile, 'key'>) => {
      if (!abort.signal.aborted) setShown({ key: asked, ...next });
    };
    // A listing that is on screen stays when asking it again fails (the link was away); only a place with nothing to
    // show says why.
    const fail = (failure: Error) => {
      if (abort.signal.aborted) return;
      setShown((current) =>
        current?.key === asked && (current.listing || current.file)
          ? current
          : {
              key: asked,
              listing: null,
              file: null,
              initial: null,
              error: failure.message,
              retry: retryable(failure),
            },
      );
    };
    if (delivered) return undefined;
    const write = copyWriter();
    if (tab.file)
      readFile(conv.machineId, conv.id, tab.path, abort.signal).then((file) => {
        if (!abort.signal.aborted && /\.(md|markdown|txt|html?)$/i.test(tab.path)) {
          void write?.(
            ['file', conv.machineId, conv.id, tab.path],
            tab.path.split('/').pop() ?? tab.path,
            /\.html?$/i.test(tab.path) ? 'html' : 'text',
            new Blob([file.content]),
          ).catch(() => undefined);
        }
        done({
          listing: null,
          file,
          initial: draftOf(tab.id, tab.path) ?? {
            text: file.content,
            base: file.content,
            revision: file.revision,
          },
          error: null,
          retry: false,
        });
      }, fail);
    else
      listFolder(conv.machineId, conv.id, tab.path, abort.signal).then(
        (listing) => done({ listing, file: null, initial: null, error: null, retry: false }),
        fail,
      );
    return () => abort.abort();
  }, [conv.machineId, conv.id, tab.id, tab.path, tab.file, epoch, draftOf, listingAgain, delivered]);
  const now = shown?.key === key ? shown : null;
  // a text file open here follows the disk. The agent writes it, and the pane shows the new text at once, not
  // after the tab is opened again. Looked at every few seconds while the page is in view; a file too big to read that
  // often is left as it was opened.
  const [disk, setDisk] = useState<{ key: string; file: FileContent } | null>(null);
  const diskSeen = useRef({ key: '', revision: '' });
  const following = Boolean(tab.file && now?.file && now.file.content.length <= FOLLOW_MAX);
  useFileLook(() => {
    const open = now?.file;
    if (!open) return;
    if (diskSeen.current.key !== key) diskSeen.current = { key, revision: open.revision };
    void readFile(conv.machineId, conv.id, tab.path).then(
      (file) => {
        if (diskSeen.current.key !== key || file.revision === diskSeen.current.revision) return;
        diskSeen.current = { key, revision: file.revision };
        setDisk({ key, file });
      },
      // Out of reach for now: the text on screen stays until the machine answers again.
      () => undefined,
    );
  }, following);
  const diskNow = disk?.key === key ? disk.file : null;
  // «Перейти к файлу» searches the chat's folder; on the machine, the folder on screen (a file's own folder).
  const searchIn = machineFolderOf(tab.path, tab.file);
  const find = useCallback(
    async (query: string, signal: AbortSignal) => {
      const found = await findFiles(conv.machineId, searchIn ?? conv.cwd, query, signal);
      return searchIn === null ? found : found.map((p) => `${searchIn.replace(/\/+$/, '')}/${p}`);
    },
    [conv.machineId, conv.cwd, searchIn],
  );
  const findLines = useCallback(
    (query: string, signal: AbortSignal) => findText(conv.machineId, conv.id, searchIn ?? '', query, signal),
    [conv.machineId, conv.id, searchIn],
  );
  // New files, new names and the trash in the folder on screen; the list of the places has none.
  const entryOps = useMemo(
    () =>
      tab.file || tab.path === MACHINE
        ? null
        : {
            newFile: (name: string) => entryOp(conv.machineId, conv.id, 'newFile', tab.path, name),
            rename: (path: string, name: string) => entryOp(conv.machineId, conv.id, 'rename', path, name),
            trash: (path: string) => entryOp(conv.machineId, conv.id, 'trash', path),
          },
    [conv.machineId, conv.id, tab.file, tab.path],
  );
  // Files sent into the folder on screen and new folders in it: the list is read again as each arrives.
  const uploads = useFolderUploads(conv.id, tab.file ? null : absIn(conv.cwd, tab.path), () =>
    setEpoch((n) => n + 1),
  );

  // The state the file is shown against: git's revision or another file, read when the tab asks for it.
  const [compare, setCompare] = useState<{ key: string; value: ICompare } | null>(null);
  const against = tab.file ? (tab.against ?? null) : null;
  useEffect(() => {
    if (against === null) return undefined;
    const abort = new AbortController();
    const key = `${tab.path}|${against}`;
    const git = against.startsWith('git:') ? against.slice(4) : null;
    const label = git
      ? t('next.editor.diffGit', { ref: git })
      : t('next.editor.diffFile', { name: against.slice(against.lastIndexOf('/') + 1) });
    const put = (value: ICompare) => {
      if (!abort.signal.aborted) setCompare({ key, value });
    };
    put({ label, text: null, failure: null });
    const failed = (failure: Error) => put({ label, text: null, failure: failure.message });
    if (git)
      readGitSide(conv.machineId, conv.id, tab.path, git, abort.signal).then((side) => {
        if (!side.inRepo) put({ label, text: null, failure: t('next.editor.diffNoRepo') });
        else if (!side.tracked) put({ label, text: '', failure: null });
        else if (side.binary || side.truncated)
          put({ label, text: null, failure: t('next.editor.diffTooBig') });
        else put({ label, text: side.content, failure: null });
      }, failed);
    else
      readFile(conv.machineId, conv.id, against, abort.signal).then(
        (other) => put({ label, text: other.content, failure: null }),
        failed,
      );
    return () => abort.abort();
  }, [conv.machineId, conv.id, tab.path, against]);
  const shownCompare = against !== null && compare?.key === `${tab.path}|${against}` ? compare.value : null;

  // A page's neighbours (styles, scripts, pictures) read the way a download does: the same places, no secrets.
  const readAsset = useCallback(
    async (path: string) => {
      const res = await fetch(downloadHref(conv.machineId, conv.id, [path]), { credentials: 'same-origin' });
      return res.ok ? res.blob() : null;
    },
    [conv.machineId, conv.id],
  );
  const save = async (text: string, revision: string, over: boolean) => {
    // Over whatever the disk has now: the revision it has now is the one the save names.
    const current = over ? (await readFile(conv.machineId, conv.id, tab.path)).revision : revision;
    return saveFile(conv.machineId, conv.id, tab.path, { content: text, revision: current });
  };
  const editor =
    now?.file && now.initial ? (
      <LazyFileEditor
        key={key}
        onHandle={edits.attach}
        runtime={{ machine: conv.machineId, conv: conv.id }}
        path={now.file.path}
        initial={now.initial}
        onSave={save}
        onReload={() => {
          edits.discard([tab.id]);
          setEpoch((n) => n + 1);
        }}
        onLeave={(draft) => edits.onLeave(tab.id, tab.path, draft)}
        onState={(state) => edits.onState(tab.id, state)}
        readAsset={readAsset}
        readOnly={now.file.readOnly === true}
        compare={shownCompare}
        onCloseCompare={() => onChange({ ...tab, against: undefined })}
        at={tab.at ?? null}
        disk={diskNow}
        onAsk={
          isChatPlace(conv)
            ? (quote, note) => {
                addQuote(conv.id, quote, note);
                toast(t('next.editor.asked'), { tone: 'success' });
              }
            : undefined
        }
      />
    ) : null;
  if (delivered)
    return (
      <DeliveredView
        conv={conv.id}
        machine={conv.machineId}
        path={tab.path.startsWith('/') ? tab.path : `${conv.cwd.replace(/\/+$/, '')}/${tab.path}`}
        view={delivered}
        crumbs={crumbsOf(conv.cwd, tab.path, undefined, true)}
        onCrumb={(path) =>
          guard([tab.id], () => onChange({ ...tab, path, file: false, against: undefined, at: undefined }))
        }
        tools={tools}
      />
    );
  return (
    <FilesView
      root={conv.cwd}
      path={tab.path}
      listing={now?.listing ?? null}
      file={now?.file ?? null}
      editor={editor}
      tools={tools}
      error={now?.error ?? null}
      retryable={now?.retry ?? true}
      opening={tab.file ? 'file' : 'folder'}
      onRetry={() => setEpoch((n) => n + 1)}
      onOpen={(path, kind) =>
        guard([tab.id], () =>
          onChange({ ...tab, path, file: kind === 'file', against: undefined, at: undefined }),
        )
      }
      onCompare={(a, b) => guard([tab.id], () => onChange({ ...tab, path: a, file: true, against: b }))}
      onDownload={(paths) => saveFrom(downloadHref(conv.machineId, conv.id, paths))}
      take={uploads.ready ? uploads : null}
      find={find}
      findText={findLines}
      onOpenAt={(hit, size) => {
        const at = { line: hit.line, col: hit.col, size };
        const show = () => onChange({ ...tab, path: hit.path, file: true, against: undefined, at });
        if (tab.file && tab.path === hit.path) show();
        else guard([tab.id], show);
      }}
      below={<UploadsStrip uploads={uploads.uploads} queue={uploads.queue} />}
      entryOps={entryOps}
      onOpenBeside={onOpenBeside}
      menuOf={(path, kind, trigger, acts) => (
        <FileMenu
          trigger={trigger}
          machine={conv.machineId}
          conv={conv.id}
          path={path}
          abs={absIn(conv.cwd, path)}
          kind={kind}
          onOpenBeside={() => onOpenBeside(path, kind)}
          onRename={acts?.onRename}
          onTrash={acts?.onTrash}
        />
      )}
    />
  );
};

interface IPaneBodyProps {
  conv: Conversation;
  /** An address typed in the pane that an app opens (a document of the hub): true when it took it. */
  onAppAddress?: (text: string) => boolean;
  machineName: string;
  tabs: TTab[];
  /** The tabs opened behind the one on screen and not looked at yet. */
  unread: readonly string[];
  setTabs: (change: (list: TTab[]) => TTab[]) => void;
  active: string;
  setActive: (id: string) => void;
  maxed: boolean;
  onToggleMax: () => void;
  onClose: () => void;
  terminal: ChatTerminal | null;
  newShell: () => void;
  shellsOnline: boolean;
  side: ReturnType<typeof useSideChat>;
  /** The side chat opens over the window until it is docked; docked, it is a tab here. */
  sideDocked: boolean;
  onFloatSide: () => void;
  /** The tools Legacy's pane has; their tabs follow the pane's own in the strip. */
  legacy: ILegacyPane;
  /** The text being edited in the file tabs, and the question before any of it is given up. */
  edits: IFileEdits;
  guard: (tabs: readonly string[], run: () => void) => void;
  /** The header's buttons that stand in the strip while the pane is open. */
  strip: ReactNode;
  /** When each tool was last opened in this chat. */
  used: Readonly<Record<string, number>>;
  /** Tools were opened in this chat now. */
  onUsed: (ids: readonly string[]) => void;
  onOpenTask: (target: string) => void;
  /** A thing the chat made is picked in the tools home. */
  onOpenMade: (item: Pick<MadeItem, 'kind' | 'ref'>) => void;
  /** The pane stands beside an open design: its Designly tab and tool are left out (the design is the screen). */
  besideDesign: boolean;
  /** The design the pane stands beside: a document of an app's type made of a site shows that app's pinned tab. */
  design: string | null;
}

const PaneBody = (props: IPaneBodyProps) => {
  const sideKey = useKeyHint('global.sideChat');
  const { conv, machineName, setTabs, active, setActive, edits, guard } = props;
  const tabs = props.besideDesign ? props.tabs.filter((x) => x.kind !== 'designly') : props.tabs;
  const subagents = useSubagents(conv.id);
  const running =
    subagents.filter((x) => x.status === 'running').length +
    useBackground(conv.id).filter((x) => x.kind === 'workflow' && x.status === 'running').length;
  const shells = hasFeature(conv.machineId, 'terminal');
  const machineBrowser = hasFeature(conv.machineId, 'agent-browser');
  const [desktopBrowser, setDesktopBrowser] = useState(false);
  useEffect(() => {
    let gone = false;
    void nativeShell().then((native) => {
      if (!gone && supportsNativePane(native)) setDesktopBrowser(true);
    });
    return () => {
      gone = true;
    };
  }, []);
  const machineTool = hasFeature(conv.machineId, 'machine');
  const { legacy } = props;
  const installed = useInstalledApps(conv.machineId);
  const legacyTab = isLegacyTab(active) ? legacy.tabs.find((x) => x.id === active) : undefined;
  // Neither is open: the tools, the permanent first tab (it is not among the pane's own).
  const tab = legacyTab ? undefined : tabs.find((x) => x.id === active);
  // Beside a document of an app's type made of a site, that app's tab comes first and is never closed.
  const pinned = usePinnedApp(conv.machineId, props.design);
  const onPinned = pinned !== null && !legacyTab && !tab && active === PINNED_APP_TAB;
  // The pinned tab is what the pane shows first beside such a document, once for each document it stands beside.
  const pinnedShown = useRef<string | null>(null);
  useEffect(() => {
    if (pinned === null || pinnedShown.current === pinned.document) return;
    pinnedShown.current = pinned.document;
    if (active === '' || active === TOOLS_TAB) setActive(PINNED_APP_TAB);
  }, [pinned, active, setActive]);
  // «Макет» of the design open beside the chat: a tab next to the tools while the design offers it; its
  // content is the design's own, drawn into the place this tab gives.
  const layout = useLayoutEntry(conv.id);
  const onLayout = layout !== null && !legacyTab && !tab && active === LAYOUT_TAB;
  const layoutAsk = layout?.ask ?? null;
  // While a design is shown beside the chat the panel opens on «Макет», once for each showing: a tab the person picks
  // after that stands, through any redraw and any closing and opening of the panel.
  const layoutFresh = layout !== null && !layout.fronted;
  useEffect(() => {
    if (!layoutFresh) return;
    setLayoutFronted(conv.id);
    if (active === '' || active === TOOLS_TAB) setActive(LAYOUT_TAB);
  }, [layoutFresh, active, conv.id, setActive]);
  useEffect(() => {
    if (!layoutAsk) return;
    clearLayoutAsk(conv.id);
    setActive(layoutAsk.tab === 'layout' ? LAYOUT_TAB : TOOLS_TAB);
  }, [layoutAsk, conv.id, setActive]);
  // A kept Legacy tab in front waits for Legacy's pane to come, rather than the tools showing for a moment.
  const launcher = !legacyTab && !tab && !onPinned && !onLayout && !(isLegacyTab(active) && !legacy.on);
  const shows = onLayout ? 'layout' : launcher ? 'tools' : 'other';
  // Any non-browser tab (the tool launcher, files, terminal, designly, apps, legacy) replaces
  // the out-of-DOM native browser view. Hide only this conversation's surface, without closing its tab.
  const showingDesktopBrowser = tab?.kind === 'agent-browser';
  useEffect(() => {
    if (showingDesktopBrowser || !desktopBrowser) return;
    let gone = false;
    void nativeShell()
      .then((native) => {
        if (gone || !native?.has('browser.pane.bounds')) return;
        return native.call('browser.pane.bounds', {
          tab: conv.id,
          visible: false,
          bounds: { x: 0, y: 0, width: 0, height: 0 },
        });
      })
      .catch(() => undefined);
    return () => {
      gone = true;
    };
  }, [showingDesktopBrowser, desktopBrowser, conv.id]);
  const offered = layout !== null;
  useEffect(() => {
    if (offered) setPaneShows(conv.id, shows);
  }, [conv.id, shows, offered]);
  useEffect(() => () => setPaneShows(conv.id, 'shut'), [conv.id]);

  const made = useChatMade(conv, launcher);

  const groups: IToolGroup[] = [
    { id: 'chat', label: t('next.pane.chatGroup') },
    { id: 'vm', label: t('next.pane.machineGroup', { name: machineName }) },
    { id: 'apps', label: t('next.pane.appsGroup') },
    { id: 'links', label: t('next.pane.linksGroup') },
  ];
  // The apps on in this chat, and the environment's own (the boards, the documents: every chat has them since they
  // came with the organization), that have a view for the pane: a tile each, which opens its tab.
  const paneApps = (installed.list?.apps ?? []).filter(
    (a) => (conv.apps?.includes(a.id) || envAppOn(a)) && a.views.some((v) => v.targets.includes('pane')),
  );
  const tools: ITool[] = [
    // The side chat forks the conversation's Claude session: Codex has none to fork.
    ...(conv.provider === 'claude'
      ? [
          {
            id: 'side',
            group: 'chat',
            icon: 'message-square-text',
            name: t('next.pane.side'),
            hint: t('next.pane.sideHint'),
            kbd: sideKey ?? undefined,
          },
        ]
      : []),
    {
      id: 'plan',
      group: 'chat',
      icon: 'list-checks',
      name: t('next.pane.plan'),
      hint: t('next.pane.planHint'),
    },
    { id: 'files', group: 'chat', icon: 'files', name: t('next.pane.files'), hint: t('next.pane.filesHint') },
    ...(props.terminal
      ? [
          {
            id: 'terminal',
            group: 'vm',
            icon: 'square-terminal',
            name: t(props.terminal.kind === 'project' ? 'next.term.project' : 'next.pane.agentTerminal'),
            hint: t(
              props.terminal.kind === 'project' ? 'next.term.projectHint' : 'next.pane.agentTerminalHint',
            ),
            kbd: '⌃`',
          },
        ]
      : []),
    ...(shells
      ? [
          {
            id: 'shell',
            group: 'vm',
            icon: 'terminal',
            name: t('next.pane.shell'),
            hint: t('next.pane.shellHint', { name: machineName }),
            live: openCount(tabs, 'shell'),
          },
        ]
      : []),
    {
      id: 'browser',
      group: 'vm',
      icon: 'globe',
      name: t('next.pane.browser'),
      hint: t('next.pane.browserHint'),
      live: openCount(tabs, 'browser'),
    },
    ...(machineBrowser || desktopBrowser
      ? [
          {
            id: 'agent-browser',
            group: 'vm',
            icon: 'agent-browser',
            name: t('next.agentBrowser.name'),
            hint: t('next.agentBrowser.hint'),
          },
        ]
      : []),
    ...(machineTool
      ? [
          {
            id: 'machine',
            group: 'vm',
            icon: 'cpu',
            name: t('next.pane.machine'),
            hint: t('next.pane.machineHint'),
          },
        ]
      : []),
    {
      id: 'subagents',
      group: 'chat',
      icon: 'workflow',
      name: t('next.subs.pane'),
      hint: t('next.subs.paneHint'),
      live: running > 0 ? plural(running, 'next.bg.agentsRun') : undefined,
    },
    ...paneApps.map((a) => ({
      id: `${APP_TOOL}${a.id}`,
      group: 'apps',
      icon: a.icon || 'layout-grid',
      name: a.name,
      hint: a.description,
      live: openCount(
        tabs.filter((x) => x.kind === 'app' && x.app === a.id),
        'app',
      ),
    })),
    ...legacy.tools.map((x) => ({ ...x, hint: LEGACY_HINTS[x.id] ? t(LEGACY_HINTS[x.id]) : '' })),
    ...(props.besideDesign
      ? []
      : [
          {
            id: 'designly',
            group: 'links',
            icon: 'palette',
            name: t('next.pane.designly'),
            hint: t('next.pane.designlyHint'),
          },
        ]),
  ];
  // The design's order inside a group: what the chat did first, then what it made, then what it cost.
  tools.sort((a, b) => rankOf(a.id) - rankOf(b.id));
  // A chat that used some tools keeps the others in a quiet row: what it opened, and what it holds content for.
  const held = heldTools({
    subagents: subagents.length > 0,
    side: props.side.messages.length > 0,
    tabKinds: tabs.map((x) => x.kind),
    pictures: made.holds?.pictures ?? false,
    documents: made.holds?.documents ?? false,
    designs: made.holds?.designs ?? false,
  });
  const quiet = quietTools(tools, new Set([...held, ...Object.keys(props.used)]));
  // An app on in the chat is never quiet: the person turned it on to use it.
  const marked = tools.map((x) =>
    quiet.has(x.id) && !x.id.startsWith(APP_TOOL) ? { ...x, quiet: true } : x,
  );

  /** What was picked in the tools opens as a tab beside them, which the tools stay. */
  const add = (next: TTab) => {
    setTabs((list) => [...list, next]);
    setActive(next.id);
  };

  const openTool = (id: string) => {
    props.onUsed([id]);
    if (id.startsWith(APP_TOOL)) {
      openAppTab(id.slice(APP_TOOL.length));
      return;
    }
    if (isLegacyTab(id)) {
      setActive(legacy.open(id));
      return;
    }
    if (id === 'terminal') {
      props.terminal?.open();
      return;
    }
    if (id === 'designly') {
      const have = tabs.find((x) => x.kind === 'designly');
      if (have) setActive(have.id);
      else add({ id: nextId(), kind: 'designly', design: null });
      return;
    }
    if (id === 'side' && !props.sideDocked) {
      props.onFloatSide();
      return;
    }
    if (id === 'subagents') {
      const have = tabs.find((x) => x.kind === 'subagent');
      // The tile asks for the list: a card an earlier «Открыть» put in focus does not stay open under it.
      if (have) {
        setTabs((list) =>
          list.map((x) => (x.id === have.id && x.kind === 'subagent' ? { ...x, focus: null } : x)),
        );
        setActive(have.id);
      } else add({ id: nextId(), kind: 'subagent', focus: null });
      return;
    }
    if (id === 'side' || id === 'plan' || id === 'files' || id === 'machine' || id === 'agent-browser') {
      const have = tabs.find((x) => x.kind === id);
      if (have) setActive(have.id);
      else
        add(
          id === 'files'
            ? { id: nextId(), kind: 'files', path: '', file: false }
            : { id: nextId(), kind: id },
        );
      return;
    }
    if (id === 'browser') {
      // A browser tab that has no page yet is the new tab: it is looked at, not stacked on.
      const blank = tabs.find((x) => x.kind === 'browser' && x.hi < 0);
      if (blank) setActive(blank.id);
      else add({ id: nextId(), kind: 'browser', hist: [], hi: -1 });
      return;
    }
    if (id === 'shell') props.newShell();
  };

  const removeTab = (id: string) => {
    const at = tabs.findIndex((x) => x.id === id);
    const rest = tabs.filter((x) => x.id !== id);
    setTabs(() => rest);
    // The neighbour comes forward; with none left, the tools do.
    if (id === tab?.id) setActive(rest[Math.max(0, at - 1)]?.id ?? legacy.tabs[0]?.id ?? TOOLS_TAB);
  };

  const closeTab = (id: string) => {
    if (isLegacyTab(id)) {
      const at = legacy.tabs.findIndex((x) => x.id === id);
      legacy.close(id);
      if (id === active)
        setActive(legacy.tabs[at + 1]?.id ?? legacy.tabs[at - 1]?.id ?? tabs.at(-1)?.id ?? TOOLS_TAB);
      return;
    }
    const closing = tabs.find((x) => x.id === id);
    if (closing?.kind === 'agent-browser' && desktopBrowser) {
      void nativeShell()
        .then(async (native) => {
          if (native?.has('browser.pane.close')) await native.call('browser.pane.close', { tab: conv.id });
          const mod = await import('@/next/features/pane/desktop-browser-view').catch(() => null);
          mod?.forgetDesktopBrowserPage(conv.id);
          removeTab(id);
        })
        .catch((failure) => {
          toast(t('next.agentBrowser.desktopCloseError'), { tone: 'error', description: String(failure) });
        });
      return;
    }
    if (closing?.kind !== 'shell') {
      guard([id], () => removeTab(id));
      return;
    }
    // The shell ends on the machine first: a tab that went while its shell stayed would leave it running unseen.
    void closeTerminal(conv.machineId, conv.id, closing.terminal).then((res) => {
      if ('ok' in res || res.r === 'refused') {
        removeTab(id);
        return;
      }
      toast(t('next.pane.shellCloseFailed'), { tone: 'error', description: pageText(res) });
    });
  };

  const { side } = props;
  // The tabs of dev apps whose inspector is open (a section under the view, not a tab of its own).
  const [inspecting, setInspecting] = useState<ReadonlySet<string>>(new Set());
  const debugMode = useAppsDebug();
  const saveButton = tab?.kind === 'files' && edits.live?.tab === tab.id;
  const paneActions = () => {
    if (tab?.kind === 'side')
      return (
        <>
          {side.messages.length > 0 && (
            <button
              type="button"
              className="hx-head-btn hx-tipped"
              aria-label={t('next.side.clear')}
              onClick={side.clear}
            >
              <Icon name="eraser" size="sm" />
              <span className="hx-tip" data-pos="below" data-align="end">
                {t('next.side.clear')}
              </span>
            </button>
          )}
          <button
            type="button"
            className="hx-head-btn hx-tipped"
            aria-label={t('next.side.float')}
            onClick={props.onFloatSide}
          >
            <Icon name="picture-in-picture-2" size="sm" />
            <span className="hx-tip" data-pos="below" data-align="end">
              {t('next.side.floatHint')}
            </span>
          </button>
        </>
      );
    if (tab?.kind === 'app' && (debugMode || installed.list?.apps.find((a) => a.id === tab.app)?.dev)) {
      const on = inspecting.has(tab.id);
      return (
        <button
          type="button"
          className="hx-head-btn hx-tipped"
          aria-label={t('next.appmain.debug')}
          aria-pressed={on}
          onClick={() =>
            setInspecting((now) => {
              const next = new Set(now);
              if (!next.delete(tab.id)) next.add(tab.id);
              return next;
            })
          }
        >
          <Icon name="bug" size="sm" />
          <span className="hx-tip" data-pos="below" data-align="end">
            {t('next.appmain.debug')}
          </span>
        </button>
      );
    }
    // A file has its controls in its head row, beside the crumbs (fileTools).
    return null;
  };
  /** «…» of the open file; `compare`: «Сравнить с git» (a text file). */
  const fileMenu = (compare: boolean) =>
    tab?.kind === 'files' &&
    tab.file && (
      <FileMenu
        key={`menu:${tab.path}`}
        trigger={
          <button type="button" className="hx-head-btn" aria-label={t('next.fileMenu.label')}>
            <Icon name="ellipsis" size="sm" />
          </button>
        }
        machine={conv.machineId}
        conv={conv.id}
        path={tab.path}
        abs={absIn(conv.cwd, tab.path)}
        kind="file"
        onCompare={
          compare
            ? () =>
                setTabs((list) => list.map((x) => (x.id === tab.id ? { ...tab, against: 'git:HEAD' } : x)))
            : undefined
        }
      />
    );
  /** «Поделиться» of a file that can be a document. */
  const fileShare = () =>
    tab?.kind === 'files' &&
    tab.file &&
    isShareable(tab.path) && (
      <FileShareButton key={tab.path} machine={conv.machineId} conv={conv.id} path={tab.path} />
    );
  /** The open file's controls: download, share, «…», and «Сохранить» while a text file has something to save. A file
   *  shown its own way (a picture, a PDF) saves itself: its «…» has no «Сравнить с git». */
  const fileTools = () => {
    if (!tab || tab.kind !== 'files' || !tab.file) return null;
    const text = deliveredViewOf(tab.path) === null;
    const unsaved = edits.unsaved.has(tab.id) || (saveButton && edits.live?.saving === true);
    return (
      <>
        <a
          className="hx-head-btn hx-tipped"
          href={downloadHref(conv.machineId, conv.id, [tab.path])}
          download
          aria-label={t('next.files.downloadFile')}
        >
          <Icon name="download" size="sm" />
          <span className="hx-tip" data-pos="below" data-align="end">
            {t('next.files.downloadFile')}
          </span>
        </a>
        {fileShare()}
        {fileMenu(text)}
        {text && saveButton && unsaved && (
          <Button variant="primary" size="sm" busy={edits.live?.saving} onClick={() => void edits.save()}>
            {t('next.editor.save')}
          </Button>
        )}
      </>
    );
  };
  const actions = paneActions();

  // The launcher: the pane's own home, and «Инструменты» of a design's side panel beside the design.
  const launcherNode = (
    <ToolsLauncher
      tools={marked}
      groups={groups}
      ready={made.holds !== null}
      head={
        <>
          <ConsentAsks machine={conv.machineId} conversation={conv.id} variant="pane" />
          <MadeBlock
            cards={made.cards}
            onOpen={(card) => {
              const item = made.open(card);
              if (item) props.onOpenMade(item);
            }}
          />
        </>
      }
      onOpen={openTool}
      onAddress={(address) => {
        if (props.onAppAddress?.(address.text)) return;
        // An address already open in a tab is that tab, not a second one.
        const have = tabs.find((x) => browserAt(x, address.text));
        if (have) setActive(have.id);
        else add({ id: nextId(), kind: 'browser', hist: [address], hi: 0 });
      }}
    />
  );
  return (
    <ToolPane
      tabs={[
        ...(pinned
          ? [
              {
                id: PINNED_APP_TAB,
                icon: 'app-window',
                name: pinned.view.title ?? pinned.app.name,
                pinned: true,
              },
            ]
          : []),
        ...(layout
          ? [{ id: LAYOUT_TAB, icon: 'presentation', name: t('next.ds.layout'), pinned: true }]
          : []),
        ...tabs.map((x) => ({
          ...tabInfo(
            x,
            machineName,
            conv.title,
            (id) => installed.list?.apps.find((a) => a.id === id)?.name ?? null,
          ),
          dirty: edits.unsaved.has(x.id),
          unread: props.unread.includes(x.id),
          from: liftedFrom(conv.id, x) ?? undefined,
        })),
        ...legacy.tabs.map((x) => ({ ...x, from: liftedFromLegacy(conv.id, x.kind, x.target) ?? undefined })),
      ]}
      tab={legacyTab?.id ?? tab?.id ?? (onLayout ? LAYOUT_TAB : onPinned ? PINNED_APP_TAB : TOOLS_TAB)}
      ownBar={tab?.kind === 'browser' || tab?.kind === 'agent-browser' || tab?.kind === 'designly'}
      maxed={props.maxed}
      onPick={(id) => {
        if (isLegacyTab(id)) legacy.pick(id);
        setActive(id);
      }}
      onCloseTab={closeTab}
      onToggleMax={() => {
        // A design opened beside the chat goes full screen as Sinopia Studio, with this chat as its chat.
        if (tab?.kind === 'designly' && tab.design !== null && !props.maxed)
          void openDesignFull(conv.machineId, tab.design, conv.id);
        // An app goes full screen as the app's own page, with this chat beside it.
        else if (tab?.kind === 'app' && !props.maxed) goTo({ kind: ROUTE.app, id: tab.app, chat: conv.id });
        else props.onToggleMax();
      }}
      onClose={() =>
        guard(
          tabs.map((x) => x.id),
          props.onClose,
        )
      }
      actions={actions}
      strip={props.strip}
    >
      {legacyTab && legacy.render(legacyTab.id)}
      {tab?.kind === 'automation' && <AutomationPane key={tab.id} machine={conv.machineId} chat={conv.id} />}
      {tab?.kind === 'task' && <ChatTaskTab key={tab.id} target={tab.target} onOpen={props.onOpenTask} />}
      {onPinned && <PinnedAppTab machine={conv.machineId} conversation={conv.id} pinned={pinned} />}
      {launcher && launcherNode}
      {onLayout && (
        <div
          className="hx-ds-pane"
          ref={(el) => {
            setLayoutSlot(conv.id, el);
            return () => setLayoutSlot(conv.id, null);
          }}
        />
      )}
      {tab?.kind === 'side' && (
        <SideChat
          messages={side.messages}
          busy={side.busy}
          field={side.field}
          onAsk={(q) => side.ask(q)}
          onStop={side.stop}
          onRetry={side.retry}
          quote={side.quote}
          onQuoted={side.takeQuote}
        />
      )}
      {tab?.kind === 'plan' && <PlanTab key={tab.id} conv={conv} />}
      {tab?.kind === 'subagent' && <SubagentTab key={tab.id} conv={conv} focus={tab.focus} />}
      {tab?.kind === 'machine' && (
        <MachineTab key={tab.id} machineId={conv.machineId} machineName={machineName} />
      )}
      {tab?.kind === 'designly' && (
        <DesignlyPane
          key={tab.id}
          machine={conv.machineId}
          conv={conv.id}
          design={tab.design}
          page={tab.page ?? null}
          pageAt={tab.pageAt ?? 0}
          onOpen={(design) =>
            setTabs((list) => list.map((x) => (x.id === tab.id ? { ...tab, design, page: null } : x)))
          }
        />
      )}
      {tab?.kind === 'app' && (
        <AppTab
          key={tab.id}
          tab={tab.id}
          machine={conv.machineId}
          conversation={conv.id}
          app={tab.app}
          view={tab.view}
          object={tab.object ?? null}
          inspect={inspecting.has(tab.id)}
        />
      )}
      {tab?.kind === 'files' && (
        <FilesTab
          key={tab.id}
          conv={conv}
          tab={tab}
          edits={edits}
          guard={guard}
          onChange={(next) => setTabs((list) => list.map((x) => (x.id === next.id ? next : x)))}
          onOpenBeside={(path, kind) => add({ id: nextId(), kind: 'files', path, file: kind === 'file' })}
          tools={fileTools()}
        />
      )}
      {tab?.kind === 'shell' && !props.shellsOnline && (
        <div role="status">{t(shells ? 'next.failure.network' : 'next.pane.shellFailed')}</div>
      )}
      {tab?.kind === 'shell' && props.shellsOnline && (
        <ShellView
          key={tab.id}
          url={machineApi(conv.machineId).ws(
            `/terminal?conversation=${encodeURIComponent(conv.id)}&terminal=${encodeURIComponent(tab.terminal)}&clientId=${CLIENT_ID}`,
          )}
        />
      )}
      {tab?.kind === 'agent-browser' && (
        <DesktopBrowserView
          key={`${conv.machineId}:${conv.id}:${tab.id}`}
          machine={conv.machineId}
          machineBrowser={machineBrowser}
          conv={conv.id}
          url={runtimeSocket(`/api/agent-browser?conv=${encodeURIComponent(conv.id)}`, conv.machineId)}
        />
      )}
      {tab?.kind === 'device-site' && (
        <DeviceSiteView
          key={tab.id}
          address={tab.address}
          externalOnly={tab.externalOnly}
          accounts={tab.accounts}
          onOpenTask={props.onOpenTask}
        />
      )}
      {tab?.kind === 'browser' && (
        <PaneBrowser
          key={tab.id}
          place={conv}
          tab={tab}
          onChange={(next) => setTabs((list) => list.map((x) => (x.id === next.id ? next : x)))}
          onNewTab={() => {
            const added: TTab = { id: nextId(), kind: 'browser', hist: [], hi: -1 };
            setTabs((list) => [...list, added]);
            setActive(added.id);
          }}
        />
      )}
    </ToolPane>
  );
};

/**
 * A browser tab of the pane. A chat's one stands in the page's layer of kept frames over this place (kept-frames), so
 * another tab, another chat or another screen in front does not load its page again; the start page's is drawn here.
 */
const PaneBrowser = ({
  place,
  tab,
  onChange,
  onNewTab,
}: {
  place: IPlace;
  tab: Extract<TTab, { kind: 'browser' }>;
  onChange: (tab: Extract<TTab, { kind: 'browser' }>) => void;
  onNewTab: () => void;
}) =>
  isChatPlace(place) ? (
    <KeptBrowserSlot place={place} tab={tab} onChange={onChange} onNewTab={onNewTab} />
  ) : (
    <BrowserTab conv={place} tab={tab} onChange={onChange} onNewTab={onNewTab} />
  );

/** How long the kept panes wait after the lists moved before the chats that went are forgotten. */
const PRUNE_MS = 2000;

/**
 * The pane of the open chat. Its tabs belong to the chat and are kept with it (stores/pane-state.ts): another chat
 * opens with its own, coming back finds the pane as it was left, and the shells the machine still keeps for a chat
 * come back as tabs when its pane opens.
 */
export const useRightPane = (
  conv: Conversation | null,
  machineName: string,
  terminal: ChatTerminal | null,
  strip: ReactNode = null,
  /** The pane stands beside an open design, not a chat. */
  besideDesign = false,
  /** The design it stands beside: its app's pinned tab. */
  design: string | null = null,
  /** The view on screen beside the pane when it is not the chat's page (`app:<id>`, `site:<id>`): its own pane. */
  view: string | null = null,
) => {
  useMachines();
  const side = useSideChat(conv?.machineId ?? null, conv?.id ?? null);
  const convId = conv?.id ?? null;
  const machineId = conv?.machineId ?? null;
  // The machine's apps: a board link opens in the boards app when it is there.
  const apps = useInstalledApps(machineId ?? ('' as MachineId), 0, machineId !== null);
  // Where a document or a board opens: its app's tab of the pane, by one rule for every way it is opened.
  const placeOf = (target: string) => objectPlaceOf(target, apps.list?.apps, window.location.origin);
  // The chat's pane is read as the chat is: the first frame of another chat already draws its own pane.
  const paneKey = paneKeyOf(convId, view);
  const state = useShownChatPane(paneKey, machineId);
  // The key already isolates each design from its chat. Read visibility and size alongside its tabs,
  // so switching views neither resets an open design pane nor carries a maximised pane into another chat.
  const { open, maxed } = state;
  const setState = (change: (pane: IChatPane) => IChatPane) => {
    if (paneKey) chatPanes.update(paneKey, machineId, change);
  };
  const setOpen = (next: boolean) => setState((s) => (s.open === next ? s : { ...s, open: next }));
  // The chat on screen now, for what answers after the person went to another one.
  const shownConv = useRef(convId);
  useEffect(() => {
    shownConv.current = convId;
  }, [convId]);
  // A Mac tool can open the shared browser before the web tab is mounted. A
  // pane the person is already using keeps its front tab.
  useEffect(() => {
    if (!convId || !paneKey) return;
    let gone = false;
    let stop: (() => void) | undefined;
    void nativeShell().then((native) => {
      if (gone || !supportsNativePane(native)) return;
      stop = native.on('browser.pane', (event) => {
        if (event.tab !== convId || typeof event.url !== 'string' || !/^https?:/.test(event.url)) return;
        chatPanes.update(paneKey, machineId, (pane) => {
          const existing = pane.tabs.find((tab) => tab.kind === 'agent-browser');
          if (existing) {
            // The agent of this chat works in its local browser only where the person sees it: the pane opens on it.
            if (pane.open && pane.active === existing.id && pane.view[BROWSER_LOCATION_VIEW] !== 'machine')
              return pane;
            return {
              ...pane,
              open: true,
              active: existing.id,
              unread: pane.unread.filter((tab) => tab !== existing.id),
              view:
                pane.view[BROWSER_LOCATION_VIEW] === 'machine'
                  ? { ...pane.view, [BROWSER_LOCATION_VIEW]: 'mac' }
                  : pane.view,
            };
          }
          const id = 'agent-browser';
          return {
            ...pane,
            open: true,
            active: id,
            tabs: [...pane.tabs, { id, kind: 'agent-browser' }],
            unread: pane.unread.filter((tab) => tab !== id),
            view: { ...pane.view, [BROWSER_LOCATION_VIEW]: 'mac' },
          };
        });
      });
    });
    return () => {
      gone = true;
      stop?.();
    };
  }, [convId, paneKey, machineId]);
  // The side chat over the window: open, leaving (its exit plays), or not there; docked, it is a tab of the pane.
  const [float, setFloat] = useState<'open' | 'closing' | null>(null);
  const [floatConv, setFloatConv] = useState(convId);
  const [docked, setDocked] = useState(false);
  const floatTimer = useRef(0);
  const restored = useRef<string | null>(null);
  const edits = useFileEdits();
  // Giving up unsaved text asks first: what is asked, and what happens once the person agrees.
  const [leaving, setLeaving] = useState<{ tabs: string[]; run: () => void } | null>(null);
  const [leaveBusy, setLeaveBusy] = useState(false);
  // What has to give way to the pane reads it from the store (pane-open.ts).
  useEffect(() => {
    setPaneOpen(open);
    return () => setPaneOpen(false);
  }, [open]);
  // Ensure the out-of-DOM native browser view hides immediately whenever the pane closes or switches chat,
  // even if DesktopBrowserView was still lazy-loading or held under an Activity boundary.
  useEffect(() => {
    if (!convId || open) return;
    let gone = false;
    void nativeShell()
      .then((native) => {
        if (gone || !native?.has('browser.pane.bounds')) return;
        return native.call('browser.pane.bounds', {
          tab: convId,
          visible: false,
          bounds: { x: 0, y: 0, width: 0, height: 0 },
        });
      })
      .catch(() => undefined);
    return () => {
      gone = true;
    };
  }, [convId, open]);
  useEffect(() => {
    if (!convId) return;
    return () => {
      void nativeShell()
        .then((native) => {
          if (!native?.has('browser.pane.bounds')) return;
          return native.call('browser.pane.bounds', {
            tab: convId,
            visible: false,
            bounds: { x: 0, y: 0, width: 0, height: 0 },
          });
        })
        .catch(() => undefined);
    };
  }, [convId]);
  // Another chat: the side chat's window was the other chat's.
  if (floatConv !== convId) {
    setFloatConv(convId);
    setFloat(null);
  }
  useEffect(() => () => window.clearTimeout(floatTimer.current), []);
  // The chats their machine no longer lists take their kept panes with them.
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | null = null;
    const prune = () => {
      timer = null;
      chatPanes.prune({
        listed: (machine) => convsLoadedStore.get(machine) === true,
        exists: (id) => id === shownConv.current || conversationsStore.get(id as ConvId) !== undefined,
      });
    };
    const later = () => {
      if (timer === null) timer = setTimeout(prune, PRUNE_MS);
    };
    later();
    const offLoaded = convsLoadedStore.subscribeAll(later);
    const offConvs = conversationsStore.subscribeAll(later);
    return () => {
      if (timer !== null) clearTimeout(timer);
      offLoaded();
      offConvs();
    };
  }, []);

  const leaveFloat = () => {
    setFloat('closing');
    window.clearTimeout(floatTimer.current);
    floatTimer.current = window.setTimeout(() => setFloat(null), FLOAT_OUT_MS);
  };
  const openFloat = () => {
    window.clearTimeout(floatTimer.current);
    setFloat('open');
  };

  const setTabs = (change: (list: TTab[]) => TTab[]) => setState((s) => ({ ...s, tabs: change(s.tabs) }));
  const setMaxed = (next: boolean) => setState((s) => (s.maxed === next ? s : { ...s, maxed: next }));
  const setActive = (id: string) =>
    setState((s) => ({ ...s, active: id, unread: s.unread.filter((x) => x !== id) }));

  /** Runs `run` — which gives up the text of these tabs — at once, or after the person agrees. */
  const guard = (ids: readonly string[], run: () => void) => {
    const unsaved = ids.filter((id) => edits.unsaved.has(id) && state.tabs.some((x) => x.id === id));
    if (unsaved.length === 0) run();
    else setLeaving({ tabs: unsaved, run });
  };
  const closePane = () =>
    guard(
      state.tabs.map((x) => x.id),
      () => setOpen(false),
    );
  const onEscape = useEffectEvent(closePane);
  const unsavedTabs = state.tabs.filter((x) => edits.unsaved.has(x.id)).length;
  useEffect(() => {
    if (unsavedTabs === 0) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [unsavedTabs]);

  const show = () => setOpen(true);

  // The shells that did not come are asked again with a button on the toast, and by themselves when the link returns.
  const [terminalsAttempt, setTerminalsAttempt] = useState(0);
  const linkBack = useLinkRestored(machineId);
  const connection = useConnection(machineId);
  const offline = useOffline();
  const shellsOnline =
    !!machineId && hasFeature(machineId, 'terminal') && !offline && connection?.k === 'live';
  useEffect(() => {
    if (!open || !conv || !shellsOnline) return;
    const asked = `${paneKey ?? conv.id}|${terminalsAttempt}|${linkBack}`;
    if (restored.current === asked) return;
    restored.current = asked;
    void restorePaneShells(conv.machineId, conv.id, paneKey ?? conv.id, () => {
      setTerminalsAttempt((n) => n + 1);
    });
  }, [open, conv, paneKey, terminalsAttempt, linkBack, shellsOnline]);

  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      // The editor's own Esc (search, completions) stays in it.
      if ((event.target as Element | null)?.closest?.('.xterm, .hx-fed')) return;
      onEscape();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [open]);

  /** Docked: the window goes and the pane opens on the side chat's tab. */
  const dockSide = () => {
    setDocked(true);
    leaveFloat();
    setOpen(true);
    setState((s) => {
      const have = s.tabs.find((x) => x.kind === 'side');
      if (have) return { ...s, active: have.id };
      const added: TTab = { id: nextId(), kind: 'side' };
      return { ...s, tabs: [...s.tabs, added], active: added.id };
    });
  };
  /** Undocked: the tab goes (and the pane with it when it was the last) and the window opens. */
  const floatSide = () => {
    setDocked(false);
    const at = state.tabs.findIndex((x) => x.kind === 'side');
    if (at >= 0) {
      const rest = state.tabs.filter((_, i) => i !== at);
      const active =
        state.tabs[at].id === state.active ? (rest[Math.max(0, at - 1)]?.id ?? '') : state.active;
      setState((s) => ({ ...s, tabs: rest, active }));
      if (rest.length === 0) setOpen(false);
    }
    window.clearTimeout(floatTimer.current);
    floatTimer.current = window.setTimeout(openFloat, FLOAT_SWAP_MS);
  };

  // ⌥⌘S: the side chat where it lives, docked or over the window; again, the window goes.
  const onSideKey = () => {
    if (docked) dockSide();
    else if (float === 'open') {
      side.stop();
      leaveFloat();
    } else openFloat();
  };
  // Words of the chat asked about aside (the pill over picked words): the side chat comes forward. Its open window takes
  // them where it is; otherwise it opens as the pane's tab, whose field takes them (the quote waits in the store).
  const asideConv = conv?.provider === 'claude' ? conv.id : null;
  const sideAsked = useEffectEvent((askedConv: string) => {
    if (askedConv === asideConv && float !== 'open') dockSide();
  });
  useEffect(() => onSideAsk((ask) => sideAsked(ask.conv)), []);
  // The pane's shortcuts (features/keys): the pane itself, and the side chat of a Claude chat.
  useKeys(
    KEY_SCOPE.global,
    {
      'global.pane': () => (open ? closePane() : show()),
      'global.sideChat': conv?.provider === 'claude' ? onSideKey : undefined,
    },
    conv !== null,
  );

  // What Legacy's pane got for the tools this pane has of its own comes here: an address to a browser tab, the plan
  // and the side chat to theirs.
  const appList = apps.list?.apps;
  const claims = useMemo(
    () =>
      appList ? (target: string) => objectPlaceOf(target, appList, window.location.origin) !== null : null,
    [appList],
  );
  const handoff = (asked: TLegacyHandoff[]) => {
    setOpen(true);
    setState((s) => {
      // An address already open in a tab, the plan and the side chat that are there come forward instead of a second one.
      let tabs: IPaneTabs = s;
      for (const x of asked) {
        // A document or a board the old pane was asked for goes to its app's one tab.
        const object = x.kind === 'object' ? placeOf(x.target) : null;
        if (x.kind === 'object') {
          if (object)
            tabs = placeAppObject(tabs, object.app, object.view, object.slug, {
              busy: false,
              cwd: conv?.cwd ?? '',
              nextId,
            }).next;
          continue;
        }
        const have = x.kind === 'side' ? tabs.tabs.find((y) => y.kind === 'side') : undefined;
        if (have) tabs = { ...tabs, active: have.id, unread: tabs.unread.filter((y) => y !== have.id) };
        else if (x.kind === 'side') {
          const added: TTab = { id: nextId(), kind: 'side' };
          tabs = { ...tabs, tabs: [...tabs.tabs, added], active: added.id };
        } else {
          const request: IPaneRequest =
            x.kind === 'browser'
              ? { k: 'browser', target: x.target, reload: false }
              : { k: 'plan', reload: false };
          tabs = placeRequest(tabs, request, { busy: false, cwd: conv?.cwd ?? '', nextId }).next;
        }
      }
      return { ...s, ...tabs };
    });
  };
  const legacy = useLegacyPane(conv, {
    open,
    // The old documents tab never shows what an app's tab shows: such a tab is handed over, also one opened
    // before the list of apps came.
    claims,
    // Coming to a chat, its kept front stays; Legacy's front comes only where nothing was kept.
    onForward: (id, switched) => {
      if (!switched || state.active === '') setActive(id);
    },
    onHandoff: handoff,
  });

  // What the agent asked its pane to show, and what the runtime asked on seeing it work (a design it edits, a document
  // it publishes): each goes to its tab, in front or, while the person is busy in another tab, behind it with a dot;
  // the pane comes out for it with its motion. Beside a design or an app's space it stays shut: the person is busy with
  // that screen. On the phone the pane is a sheet over the chat: it is not thrown over what the person reads, the tabs
  // wait under its button.
  const phone = usePhone();
  /** `asked`: the person asked for it themselves (a view's button), so it comes in front whatever tab they are in.
   *  `quiet`: what the runtime asked by itself, or the agent while the person is on another screen: its tab
   *  goes behind with a dot, the pane does not come out. */
  const applyRequests = (
    requests: readonly IPaneRequest[],
    asked = false,
    quiet: ReadonlySet<IPaneRequest> = NO_REQUESTS,
    fromAgent = false,
  ) => {
    if (!conv) return;
    const busy = !asked && open && state.active !== '' && state.active !== TOOLS_TAB;
    let tabs: IPaneTabs = state;
    let front: string | null = null;
    let show = false;
    let nativeUrl: string | undefined;
    for (const request of requests) {
      const still = quiet.has(request);
      const focusBoard = request.k === 'design' && !still && request.target !== null;
      if (focusBoard) front = null;
      if (still && request.k === 'design' && tabs.tabs.some((tab) => tab.kind === 'designly')) continue;
      if (request.k === 'agent-browser' && request.nativeUrl) nativeUrl = request.nativeUrl;
      // Published app objects and built-in object URLs use the same mapping as an explicit click.
      const object =
        (request.k === 'legacy' && request.kind === 'artifacts') ||
        request.k === 'browser' ||
        request.k === 'app-object'
          ? request.target && placeOf(request.target)
          : null;
      const placed = object
        ? placeAppObject(tabs, object.app, object.view, object.slug, {
            busy: busy || still,
            cwd: conv.cwd,
            nextId,
          })
        : placeRequest(tabs, request, {
            busy: (busy && !focusBoard) || still,
            cwd: conv.cwd,
            nextId,
            fromAgent,
          });
      tabs = placed.next;
      show = show || (placed.show && !still);
      const effect = placed.effect;
      if (effect?.k === 'legacy') {
        if (effect.reload) legacy.reload(effect.kind, effect.target);
        else {
          const id = legacy.show(effect.kind, effect.target, effect.background);
          if (id && !effect.background) front = id;
        }
      } else if (effect?.k === 'terminal') {
        // A replayed intent may reveal the agent, but must never start a shell.
        if (terminal?.kind === 'agent') terminal.open();
      } else if (effect?.k === 'side' && !still) {
        if (docked) dockSide();
        else openFloat();
      }
    }
    const active = front ?? tabs.active;
    const opened = requests.flatMap((request) => toolOfRequest(request) ?? []);
    setState((s) => ({
      ...s,
      tabs: tabs.tabs,
      used: opened.length > 0 ? markUsed(s.used, opened, Date.now()) : s.used,
      active,
      unread: tabs.unread.filter((x) => x !== active),
      view: nativeUrl
        ? { ...s.view, [BROWSER_LOCATION_VIEW]: 'mac', [OPEN_URL_VIEW]: { url: nativeUrl, at: Date.now() } }
        : s.view,
    }));
    if (show && !phone) setOpen(true);
  };
  // A plain function: the hook below calls the newest one from its own effect event. What the agent asked with `open`
  // comes in front; what the runtime asked by itself, and anything asked while the person is on another screen with the
  // pane shut, goes behind and leaves the pane as it is (requestsOf).
  // What a subchat's pane was asked comes here too: its tab says whose it is, by the intent's `from`, oldest
  // first so the newest ask of a thing decides.
  const [, bumpMarks] = useState(0);
  const markIntents = (intents: readonly IPaneIntent[]) => {
    if (!conv) return;
    for (const { command } of [...intents].sort((a, b) => a.createdAt - b.createdAt)) {
      const request = requestOf(command);
      if (request && command.kind === 'open' && !command.reload)
        markLifted(conv.id, request, liftedTitle(command));
    }
    bumpMarks((n) => n + 1);
  };
  const applyIntents = (all: IPaneIntent[]) => {
    // A board or a document the space on screen opens itself never comes here.
    const intents = conv
      ? all.filter(({ command }) => !(command.kind === 'open' && claimedBySpace(conv.id, command.target)))
      : all;
    for (const { command } of intents)
      if (command.kind === 'open' && command.target && command.place) {
        // A board of a design opens the design on that board; any other place is a file's (a range, a time, a page).
        if (command.tab === 'design') {
          if (!command.auto && !command.from)
            askBoard({ design: command.target, board: command.place, chat: convId });
        } else requestFilePlace(command.target, command.place);
      }
    markIntents(intents);
    const { asked, quiet } = requestsOf(intents, besideDesign && !open);
    applyRequests([...quiet, ...asked], false, new Set(quiet), true);
    if (endsHidden(intents)) setOpen(false);
  };
  // The designs the chat's agent works on: with the person's words asking to edit one, it opens full screen.
  const [works, setWorks] = useState<{ conv: string | null; works: readonly IDesignWork[] }>(NO_WORKS);
  const listIntents = (intents: IPaneIntent[]) => {
    if (conv && !besideDesign) syncAutomationIntents(conv.machineId, conv.id, intents);
    markIntents(intents);
    const next = designWorksOf(intents);
    setWorks((was) =>
      was.conv === convId && sameWorks(was.works, next) ? was : { conv: convId, works: next },
    );
  };
  usePaneIntents(
    conv?.machineId ?? null,
    legacy.tabId,
    applyIntents,
    listIntents,
    apps.list === null,
    conv?.id ?? null,
  );
  // What was asked for this chat while the person was in another one is placed now that they are back; a tab of
  // Legacy's pane waits for it to come.
  const applyPending = useEffectEvent(applyRequests);
  const legacyOn = legacy.on;
  useEffect(() => {
    if (!convId || !paneKey) return;
    // After the chat's first frame, which draws the pane as it was kept; what waited then moves in like a request.
    // What waited is kept with the chat (an agent asks for its chat, not for a view): the view on screen takes it.
    const timer = setTimeout(() => {
      const keys = paneKey === convId ? [convId] : [convId, paneKey];
      const now = keys.flatMap((key) => chatPaneOf(key).pending.filter((x) => x.k !== 'legacy' || legacyOn));
      if (now.length === 0) return;
      for (const key of keys)
        chatPanes.update(key, null, (s) => ({ ...s, pending: s.pending.filter((x) => !now.includes(x)) }));
      applyPending(now);
    }, 0);
    return () => clearTimeout(timer);
  }, [convId, paneKey, legacyOn]);

  // A subagent the feed or the column names opens in the pane's own tab of subagents, on its card.
  const showSubagent = useEffectEvent((taskId: string) => {
    setOpen(true);
    setState((s) => {
      const have = s.tabs.find((x) => x.kind === 'subagent');
      if (have) {
        const tabs = s.tabs.map((x) => (x.id === have.id ? { ...have, focus: taskId } : x));
        return { ...s, tabs, active: have.id };
      }
      const added: TTab = { id: nextId(), kind: 'subagent', focus: taskId };
      return { ...s, tabs: [...s.tabs, added], active: added.id };
    });
  });
  useEffect(() => onOpenSubagent(showSubagent), []);

  // A view's hl.pane.open and a card's «Открыть в панели» ask for an app's tab like the agent's `open app` does.
  const showApp = useEffectEvent((target: string) => applyRequests([{ k: 'app', target, reload: false }]));
  useEffect(() => onOpenAppTab(showApp), []);
  // A view's hl.preview.open: its dev server in the pane's browser, as `open <port>` of the agent, in front: the
  // person pressed the view's button for it.
  const showAddress = useEffectEvent((address: string) =>
    applyRequests([{ k: 'browser', target: address, reload: false }], true),
  );
  useEffect(() => onOpenAddressTab(showAddress), []);

  // A plain click on a document, a task or a merge request inside an old tool's content (lib/hl-pane-link.ts): taken
  // here, else the link opens a tab of the browser.
  const showLinked = useEffectEvent((event: Event) => {
    const { kind, target = null } = (event as CustomEvent<IPaneTabRequest>).detail;
    if (!conv) return;
    if (kind === 'browser') applyRequests([{ k: 'browser', target, reload: false }], true);
    else if (legacy.on && (kind === 'artifacts' || kind === 'gitlab' || kind === 'task'))
      applyRequests([{ k: 'legacy', kind, target, reload: false }], true);
    else return;
    event.preventDefault();
  });
  useEffect(() => {
    window.addEventListener(OPEN_PANE_TAB_EVENT, showLinked);
    return () => window.removeEventListener(OPEN_PANE_TAB_EVENT, showLinked);
  }, []);

  // A sent note's chip opens its design in the pane's Designly tab; the viewer turns to the note's page itself.
  const showNotePage = useEffectEvent((design: string) => {
    setOpen(true);
    setState((s) => {
      const have = s.tabs.find((x) => x.kind === 'designly');
      if (have) {
        const tabs = s.tabs.map((x) => (x.id === have.id ? { ...have, design } : x));
        return { ...s, tabs, active: have.id };
      }
      const added: TTab = { id: nextId(), kind: 'designly', design };
      return { ...s, tabs: [...s.tabs, added], active: added.id };
    });
  });
  useEffect(() => onOpenNotePage((place) => showNotePage(place.design)), []);

  // What the feed names opens here (the design's paneOpenFile, openLink): a file of the turn in the chat's folder, a
  // link in a browser tab.
  const openFile = (path: string) => {
    if (!conv) return;
    // A page (an .html, a design's board among them) asks the runtime first: a board of the library opens on its
    // design, never as its source; anything else opens as the file it is.
    if (path.startsWith('/') && /\.html?$/i.test(path)) {
      const forConv = conv.id;
      void loadOpenTarget(conv.machineId, conv.id, path).then((res) => {
        if (shownConv.current !== forConv) return;
        if ('ok' in res && res.value.tab === 'design') {
          if (res.value.board) askBoard({ design: res.value.target, board: res.value.board, chat: forConv });
          openDesign(res.value.target);
          return;
        }
        openFileTab(path);
      });
      return;
    }
    openFileTab(path);
  };
  const openFileTab = (path: string) => {
    if (!conv) return;
    const root = conv.cwd.replace(/\/+$/, '');
    const rel = path.startsWith(`${root}/`) ? path.slice(root.length + 1) : path;
    const tab: TTab = { id: nextId(), kind: 'files', path: rel, file: true };
    const replaced = state.tabs.filter((x) => x.kind === 'files').map((x) => x.id);
    guard(replaced, () => {
      edits.discard(replaced);
      setOpen(true);
      setState((s) => ({ ...s, tabs: [...s.tabs.filter((x) => x.kind !== 'files'), tab], active: tab.id }));
    });
  };
  // A place the runtime named opens in its own tab: a task, a merge request or a document, any other site in the
  // browser.
  const openTarget = (place: OpenTarget) =>
    openPlace(place, {
      browser: (target) => handoff([{ kind: 'browser', target }]),
      show: (tab, target) => {
        // The runtime names a document by the reader's path and a board by its framed address: both are an app's.
        const object = tab === 'artifacts' ? placeOf(target) : null;
        if (tab === 'task') {
          const existing = state.tabs.find((item) => item.kind === 'task' && item.target === target);
          if (existing) return existing.id;
          // Account-scoped tracker reads also work for a saved conversation with no agent session.
          if (!legacy.on) {
            const id = 'task:' + target;
            setState((s) =>
              s.tabs.some((item) => item.id === id)
                ? s
                : {
                    ...s,
                    tabs: [...s.tabs, { id, kind: 'task', target }],
                  },
            );
            return id;
          }
        }
        if (!object) return legacy.show(tab, target);
        const placed = placeAppObject(state, object.app, object.view, object.slug, {
          busy: false,
          cwd: conv?.cwd ?? '',
          nextId,
        });
        setState((s) => ({ ...s, ...placed.next }));
        return placed.next.active;
      },
      design: (design, board) => {
        if (board !== null) askBoard({ design, board, chat: convId });
        openDesign(design);
      },
      reveal: (id) => {
        setOpen(true);
        setActive(id);
      },
      notYet: () => toast(t('next.pane.notYet'), { tone: 'error' }),
      // Nothing to show natively and nothing to start silently: the person chooses the next step.
      connect: () =>
        toast(t('next.pane.linkConnect'), {
          tone: 'error',
          action: {
            label: t('next.pane.linkConnectAction'),
            onClick: () => goTo({ kind: ROUTE.settings, section: 'connections' }),
          },
        }),
      original: (address) =>
        toast(t('next.pane.linkEmbed'), {
          tone: 'error',
          action: {
            label: t('next.pane.linkOriginal'),
            onClick: () => {
              if (opensOutside(address)) openOutside(address);
            },
          },
        }),
    });
  // A chip or a link of the feed opens where the agent's open command would put it (the runtime's rules). A ref that
  // fits several places opens the best; a merge request chip asks the person first (its own list, before this).
  const openRef = (ref: string, kind?: 'task') => {
    if (!conv) return;
    // A task chip already carries the tracker key. The Task pane loads it with the recipient's connection.
    if (kind === 'task') {
      openTarget({ tab: 'task', target: ref });
      return;
    }
    // A board opens in the boards app's view of the pane, on the board; a document of the hub in the
    // documents app's.
    const board = placeOf(ref);
    if (board) {
      setOpen(true);
      setState((s) => {
        const placed = placeAppObject(s, board.app, board.view, board.slug, {
          busy: false,
          cwd: conv.cwd,
          nextId,
        });
        return { ...s, ...placed.next };
      });
      return;
    }
    const forConv = conv.id;
    const forMachine = conv.machineId;
    void loadOpenTarget(conv.machineId, conv.id, ref).then((res) => {
      if ('ok' in res && res.value.tab === 'link' && res.value.reason === 'account') {
        if (shownConv.current === forConv && deviceSiteOf(ref)) {
          setOpen(true);
          setState((s) => ({ ...s, ...placeDeviceSite(s, ref, true, nextId, res.value.choices) }));
        }
        return;
      }
      if ('ok' in res && shownConv.current !== forConv) {
        // The person went to another chat meanwhile: the place waits for them in the chat it was asked from.
        const request = requestOf({ kind: 'open', tab: res.value.tab, target: res.value.target });
        if (request) chatPanes.queue(forConv, forMachine, request);
        return;
      }
      if (!('ok' in res)) {
        toast(t('next.load.openRef'), {
          tone: 'error',
          description: pageText(res),
          action: { label: t('next.load.retry'), onClick: () => openRef(ref) },
        });
        return;
      }
      openTarget(res.value);
    });
  };

  // A design the turn changed opens in the pane's Designly tab, on the design itself.
  // A page named (a board the turn wrote) opens the design on that board, not on its first page.
  const openDesign = (design: string, page: string | null = null) => {
    if (!conv) return;
    setOpen(true);
    const at = Date.now();
    setState((s) => {
      const have = s.tabs.find((x) => x.kind === 'designly');
      if (have) {
        const tabs = s.tabs.map((x) => (x.id === have.id ? { ...have, design, page, pageAt: at } : x));
        return { ...s, tabs, active: have.id };
      }
      const added: TTab = { id: nextId(), kind: 'designly', design, page, pageAt: at };
      return { ...s, tabs: [...s.tabs, added], active: added.id };
    });
  };
  // Asked in words to edit a design: Sinopia Studio on the whole screen with this chat, in «Редактирование»;
  // on the phone the design's sheet, which covers the whole screen.
  useDesignFull(conv, works.conv === convId ? works.works : NO_WORKS.works, (design) => {
    if (!conv) return;
    if (phone) openDesign(design);
    else void openDesignFull(conv.machineId, design, conv.id, true);
  });
  // A card of what a turn made opens where its kind lives: a design in Designly, a document of the repository in the
  // Files, a page, a merge request or a stand where the runtime says (the catalogue's tab, GitLab, the browser).
  const openOutput = (output: TurnOutput, page?: string) => {
    if (output.kind === 'design') openDesign(output.ref, page ?? output.pages?.at(-1) ?? null);
    else if (output.kind === 'doc' || output.kind === 'delivery') openFile(output.ref);
    else openRef(output.ref);
  };

  // A thing the chat made opens where its kind lives: a design in Designly, a document or a board where the runtime says.
  const openMade = (item: Pick<MadeItem, 'kind' | 'ref'>) => {
    if (item.kind === 'design') openDesign(item.ref);
    else if (item.kind === 'file') openFile(item.ref);
    else openRef(item.ref);
  };

  // A place attached to a message (its chip in the field or the feed, a design as it is attached) opens where its kind
  // lives: a design in Designly, a file or a document of the project in the Files, the rest where the runtime says.
  const showAttached = useEffectEvent((ref: Pick<MessageRef, 'kind' | 'id'>) => {
    if (ref.kind === 'design') openDesign(ref.id);
    else if (ref.kind === 'file' || (ref.kind === 'doc' && !/^https?:\/\//.test(ref.id))) openFile(ref.id);
    else openRef(ref.id);
  });
  useEffect(() => onOpenAttached(showAttached), []);

  // On the phone the pane is a sheet over the chat: the agent's terminal opens under the chat, so the sheet goes.
  const terminalOver =
    terminal?.kind === 'agent' && (phone || maxed)
      ? {
          ...terminal,
          open: () => {
            setOpen(false);
            terminal.open();
          },
        }
      : terminal;
  const header = conv ? { open, onToggle: () => (open ? setOpen(false) : show()) } : null;
  const drawer = conv && (
    <PaneDrawer
      key={paneKey}
      open={open}
      onClose={closePane}
      wide={maxed}
      width={state.width}
      onWidth={(width) => setState((s) => (s.width === width ? s : { ...s, width }))}
      full={state.tabs.find((x) => x.id === state.active)?.kind === 'designly'}
    >
      <PaneBody
        conv={conv}
        onAppAddress={(text) => {
          const doc = placeOf(text);
          if (!doc) return false;
          setState((s) => ({
            ...s,
            ...placeAppObject(s, doc.app, doc.view, doc.slug, { busy: false, cwd: conv.cwd, nextId }).next,
          }));
          return true;
        }}
        machineName={machineName}
        tabs={state.tabs}
        unread={state.unread}
        setTabs={setTabs}
        active={state.active}
        setActive={setActive}
        maxed={maxed}
        onToggleMax={() => setMaxed(!maxed)}
        onClose={() => setOpen(false)}
        terminal={terminalOver}
        newShell={() => void openPaneShell(conv.machineId, conv.id, 'new', paneKey ?? conv.id)}
        shellsOnline={shellsOnline}
        side={side}
        sideDocked={docked}
        onFloatSide={floatSide}
        legacy={legacy}
        edits={edits}
        guard={guard}
        strip={strip}
        used={state.used}
        onUsed={(ids) => setState((s) => ({ ...s, used: markUsed(s.used, ids, Date.now()) }))}
        onOpenTask={(target) => openTarget({ tab: 'task', target })}
        onOpenMade={openMade}
        besideDesign={besideDesign}
        design={besideDesign ? design : null}
      />
      {legacy.extras}
    </PaneDrawer>
  );
  const dialogLeave = usePresence(leaving, LEAVE_EXIT_MS).value;
  const leaveSaveable =
    dialogLeave !== null && dialogLeave.tabs.length === 1 && edits.live?.tab === dialogLeave.tabs[0];
  const leaveDialog = (
    <Modal
      open={leaving !== null}
      onClose={() => setLeaving(null)}
      title={t('next.editor.leaveTitle')}
      lead={t('next.editor.leaveLead')}
      boxClass="hx-leave"
    >
      <div className="hx-modal__foot">
        <Button variant="ghost" onClick={() => setLeaving(null)}>
          {t('next.editor.leaveStay')}
        </Button>
        <Button
          variant="danger"
          onClick={() => {
            if (!leaving) return;
            edits.discard(leaving.tabs);
            leaving.run();
            setLeaving(null);
          }}
        >
          {t('next.editor.leaveDiscard')}
        </Button>
        {leaveSaveable && (
          <Button
            variant="primary"
            busy={leaveBusy}
            onClick={() => {
              if (!leaving) return;
              setLeaveBusy(true);
              void edits.save().then((saved) => {
                setLeaveBusy(false);
                setLeaving(null);
                if (saved) leaving.run();
              });
            }}
          >
            {t('next.editor.save')}
          </Button>
        )}
      </div>
    </Modal>
  );
  const sideFloat = conv && float && (
    <SideFloat
      about={conv.title}
      closing={float === 'closing'}
      messages={side.messages}
      busy={side.busy}
      field={side.field}
      onAsk={(q) => side.ask(q)}
      onStop={side.stop}
      onRetry={side.retry}
      quote={side.quote}
      onQuoted={side.takeQuote}
      onClear={side.clear}
      onDock={dockSide}
      onClose={() => {
        side.stop();
        leaveFloat();
      }}
    />
  );
  return {
    legacyTabId: legacy.tabId,
    header,
    drawer: drawer && (
      <>
        {drawer}
        {leaveDialog}
      </>
    ),
    open,
    layoutOpen: open,
    maxed,
    sideFloat,
    openFile,
    openRef,
    openOutput,
    openTarget,
    /** Opens a subagent (its id, a background task's id) in the pane: for the rows of the column of background work. */
    openSubagent,
  };
};
