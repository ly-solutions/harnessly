// An open design over the machine: the project from the library, its boards as the pages, tabs with their own
// history, and the page on screen shown in a preview slot. The slot is opened once per load; switching pages inside it
// only moves the frame to the page's plain address, which skips the ticket round trip and its redirect. Anyone taking
// the slot meanwhile (another preview, another window) or its cookie nearing its end opens it anew on the next switch.
import { useMe, personKey } from '@/next/stores/me';
import { useEditLease } from '@/next/features/designly/use-edit-lease';
import { useDataSaver } from '@/next/core/net/data-saver';
import { preloadDesign } from '@/next/features/designly/offline-download';
import OfflineDesign from '@/next/features/designly/offline-design';
import { useOffline } from '@/next/offline/net';
import { ReplyMachine } from '@/next/features/composer/reply-field';
import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import { useDesignRepair } from './use-design-repair';
import SiteView, {
  type ISiteAccess,
  type ISiteMode,
  type ISitePage,
  type ISiteTab,
} from '@/next/features/designly/site-view';
import { usePackExport } from '@/next/features/designly/pack-dialogs';
import { ACCESS, useProjectAccess } from '@/next/features/designly/access/use-access';
import { ROLE, claimOwnership, fetchAccess, isUnowned, mayDo } from '@/next/features/designly/access/api';
import ShareDialog from '@/next/features/designly/access/share-dialog';
import { guestViewOf } from '@/next/features/designly/access/guest-view';
import { LINK_KIND, type ILinkContext } from '@/next/features/designly/access/link-form';
import ResourceShare from '@/next/features/designly/access/resource-share';
import { takeCopy } from '@/next/features/designly/access/project-place';
import { isResourceView, useResourceView, VIEW_STATE } from '@/next/features/designly/access/use-resource';
import PublishSection from '@/next/features/designly/publish/publish-section';
import { usePublish } from '@/next/features/designly/publish/use-publish';
import NoAccess from '@/next/features/designly/access/no-access';
import { designAddress } from '@/next/features/designly/design-address';
import ProjectAway from '@/next/features/designly/access/project-away';
import {
  boardHref,
  fetchLibrary,
  fetchStoreLibrary,
  isPublicAddress,
  keptLibrary,
  slotBoardHref,
  storeBoardAtHref,
  storeBoardHref,
  type IDesign,
  type IDesignLibrary,
} from '@/next/features/designly/api';
import { STORE_AT, useStoreHead } from '@/next/features/designly/use-store-head';
import { HUB_MACHINE } from '@/next/core/net/machine';
import { openPreview, slotNonce } from '@/next/core/net/preview';
import { SNAPSHOT_WAIT_MS, snapshotTime } from '@/next/features/designly/snapshot-read';
import {
  awayIsFinal,
  awayIsSilent,
  MACHINE_PATIENCE_MS,
  MACHINE_SAID,
  PROJECT_FROM,
  createProjectReads,
  PROJECT_READ,
  readProject,
  useStorePush,
  type TAway,
  type TMachineSaid,
} from '@/next/features/designly/project-read';
import { LIBRARY_PAGE_SLOT, LIBRARY_PANE_SLOT, slotLeases } from '@/next/features/pane/slot-lease';
import type { IStageOptions } from '@/next/bindings/site-stage';
import type { TChatOpeners } from '@/next/bindings/chat-view';
import { usePaneChatStage, useSiteOnlyStage, type IStageWithChat } from '@/next/bindings/pane-stage';
import { useStageRead } from '@/next/bindings/read-while-visible';
import { useTabScope, useTabState, useTabTitle } from '@/next/stores/tabs';
import { useChatPaneView } from '@/next/stores/pane-state';
import { modeKindOf, modeStateKey, useDesignMode } from '@/next/features/designly/design-mode';
import { useChatBoards } from '@/next/features/designly/chat-boards';
import { keepChatPlace } from '@/next/features/designly/chat-place';
import { goTo, ROUTE, routePath, useRoute, type TAccessFocus } from '@/next/routes/routes';
import KitChip from '@/next/features/designly/kit/kit-chip';
import { kitToView, useKitLink } from '@/next/features/designly/kit/use-kit-link';
import { useLinkRestored } from '@/next/stores/connection';
import { useConversationList } from '@/next/stores/conversations';
import { changeDeck, useDeck } from '@/next/stores/deck';
import { putDeckPdfAuto } from '@/next/features/designly/deck/api';
import { useVideo } from '@/next/stores/video';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { toast } from '@/next/ui/toast';
import { t } from '@/next/i18n';
import { onBoardAsked, takeNoteBoard } from '@/next/features/designly/open-note';
import DesignlyDeck from '@/next/bindings/designly-deck';
import KitBand, { hasKitBand, useProjectKit } from '@/next/features/designly/versions/kit-band';
import { KIT_DRAFT_VERSION, versionsVia } from '@/next/features/designly/versions/versions-api';
import { useProjectUndo } from '@/next/features/designly/versions/use-undo';
import { PhoneChatContext, PhoneChatSheet } from '@/next/features/designly/phone-chat';
import { deckChatContext } from '@/next/features/designly/deck/deck-panel';
import { usePhone } from '@/next/ui/use-media';
import { useDesignSide } from '@/next/features/designly/panel/use-design-side';
import DesignlyVideo from '@/next/bindings/designly-video';
import DesignlyScene3d from '@/next/bindings/designly-scene3d';
import SinopiaStage from '@/next/features/app-views/sinopia/sinopia-stage';
import { useSinopia, type IPickedBlock } from '@/next/features/app-views/sinopia/use-sinopia';
import type { ISelectedNode } from '@/next/features/app-views/sinopia/types';
import {
  useSinopiaPage,
  type ISinopiaActions,
  type ISinopiaBoard,
} from '@/next/features/app-views/sinopia/page-tools';
import { writeClipboard } from '@/next/core/clipboard';

/** The slot the open design's page lives in; «open outside» takes the next one so the two do not fight. */

const NO_BOARDS: readonly ISinopiaBoard[] = [];
const NO_NODES: readonly ISelectedNode[] = [];
const PAGE_SLOT = LIBRARY_PAGE_SLOT;
const OUTSIDE_SLOT = 2;
/** In the pane the chat's own browser tabs take the first slots of ports (3 is theirs): the pane's design takes these. */
const PANE_PAGE_SLOT = LIBRARY_PANE_SLOT;
const PANE_OUTSIDE_SLOT = 5;
/**
 * The slot's cookie lives 12 hours (previewSlotTTL), and an expired one answers with a bare 401 page the host cannot
 * read across origins. An hour short of the end the slot counts as stale at the next page switch.
 */
const SLOT_FRESH_MS = 11 * 60 * 60 * 1000;
/** What the entering frame loads: the slot's cookie is set on the ticket's redirect, whatever the page behind it is. */
const ENTER_PATH = '/favicon.ico';
/** How long the entering frame is waited for before the page's frames load anyway (it stays until its load). */
const ENTER_WAIT_MS = 6000;
/** The waits before each new read of the library for a project the gateway says is the person's (about 15 s in all). */
const RETRY_STEPS_MS = [500, 1000, 2000, 4000, 4000, 4000];
/** How often a project not in the store yet is looked for while its card is shown. */
const AWAY_POLL_MS = 15_000;
/** How often an editor's machine is read again while the hub's copy stands in for the project (GitHub #193): sooner
 *  once the editing mode is asked for. */
const ARRIVING_MS = 5_000;
const ARRIVING_ASKED_MS = 1_500;

interface IProject {
  design: IDesign;
  /** The library server's port on the machine; null for a project read from the hub's snapshot. */
  port: number | null;
  /** Where the project's conversations work (the runtime lists the ones in it as the design's). */
  dir: string;
}

const pagesOf = (design: IDesign): ISitePage[] =>
  design.boards.map((b) => ({ path: b.path, name: b.title || b.path, defaultDevice: b.defaultDevice }));

/** No chats of the design (an older runtime does not say which other chats worked on it). */
const NO_TOUCHED: readonly string[] = [];

let tabSeq = 0;
/** Unique across reloads too: the window's tab keeps the design's tabs (useTabState). */
const newTab = (path: string): ISiteTab => ({
  id: `t${Date.now().toString(36)}${(++tabSeq).toString(36)}`,
  hist: [path],
  hi: 0,
});

/** The project of the design in a library read; null when the design is not in it. */
const projectIn = (library: IDesignLibrary, id: string): IProject | null => {
  const design = library.designs.find((d) => d.id === id);
  if (!design) return null;
  return { design, port: library.port, dir: `${library.root.replace(/\/+$/, '')}/${design.id}` };
};

export interface IDesignlySiteProps {
  machine: MachineId;
  id: string;
  /** The chat the person came from: the design's chat column shows it. */
  chat?: string | null;
  maxed: boolean;
  /** Null where there is nothing to widen: the full Sinopia view opens its sidebar from the rail itself. */
  onToggleMax: (() => void) | null;
  onOpenDrawer: () => void;
  /** The person explicitly chose to return to the library. */
  onLeaveProject: () => void;
  /** `?access=` of the address: the share dialog opens on that block. */
  access?: TAccessFocus | null;
  /** The editing mode (`?edit=1`): the chat, the tools and the pictures' edits. Without it the design is looked at. */
  edit?: boolean;
  /** Turns the editing mode on or off (the address keeps it). */
  onMode?: (edit: boolean) => void;
  /** The right pane of the design's chat, as a chat has it: its button in the design's strip; null without a chat. */
  toolPane?: { open: boolean; onToggle: () => void } | null;
  /** Where a link, a file or a card of the design's chat opens: the pane beside the design, as a chat's open there. */
  open?: TChatOpeners;
  /** A board to show at once (one the chat's turn wrote): its tab, or a new one; pageAt asks again. */
  page?: string | null;
  pageAt?: number;
}

/** The design in the right pane: the chat it sits beside edits it; the way back is to the library. */
interface IPane {
  conv: ConvId;
  onBack: () => void;
}

interface IBodyProps extends IDesignlySiteProps {
  pane?: IPane;
}

/** How often the pages are read again while an agent works on the design, ms. */
const PAGES_POLL_MS = 4000;
/** The design opens on its first page; the board switcher of the bar goes to the others. */
const seedTabs = (boards: readonly { path: string }[]): ISiteTab[] =>
  boards.slice(0, 1).map((b) => newTab(b.path));

const DesignlySiteInner = ({
  gate,
  machine,
  id,
  chat = null,
  maxed,
  onToggleMax,
  onOpenDrawer,
  onLeaveProject,
  access: accessFocus = null,
  edit = false,
  onMode,
  toolPane = null,
  open,
  pane,
  page: askedPage = null,
  pageAt = 0,
}: IBodyProps & { gate: ReturnType<typeof useProjectAccess> }) => {
  // The library the home has just read starts the design: its page is asked for at once, the library is read anew behind.
  const [start] = useState(() => {
    const kept = keptLibrary(machine);
    const known = kept ? projectIn(kept, id) : null;
    const seeded = known ? seedTabs(known.design.boards) : [];
    return { project: known, tabs: seeded, tab: seeded[0] ?? null };
  });
  const [project, setProject] = useState<IProject | null>(start.project);
  /** The project is shown from the hub's last snapshot, not from its machine: when it was made, ms. */
  // What the person's machine has said meanwhile (GitHub #193): an editor's project on its way, or the machine down.
  const [snapshot, setSnapshot] = useState<{ at: number; machine: TMachineSaid } | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  // The kit the project is made from: its chip on the bar, «Из кита» on a picked element, «Показать макет».
  const kitLink = useKitLink(machine, id);
  // «Перенести на другой инстанс» in the downloads' menu.
  const packOut = usePackExport(machine);
  // The design's own tabs and their history belong to the window's tab, in a pane to the chat beside it: switching
  // back finds the same page.
  const paneConv = pane?.conv ?? null;
  const windowTabs = useTabState<ISiteTab[]>(`site:${id}:tabs`, start.tabs);
  const windowTab = useTabState(`site:${id}:tab`, start.tab?.id ?? '');
  const chatTabs = useChatPaneView<ISiteTab[]>(paneConv, `site:${id}:tabs`, start.tabs);
  const chatTab = useChatPaneView(paneConv, `site:${id}:tab`, start.tab?.id ?? '');
  const [tabs, setTabs] = paneConv === null ? windowTabs : chatTabs;
  const [tab, setTab] = paneConv === null ? windowTab : chatTab;
  // Opened from a chat, the mode is that chat's; otherwise the address's (the pane has no switch: it edits).
  const [asked, setMode] = useDesignMode({ conv: pane ? null : chat, id, edit, onMode });
  /** The slot's answer for the page it was asked for; a stale one (another page, a reload) does not count. */
  const [slot, setSlot] = useState<{
    key: string;
    /** The opening's stamp (core/net/preview): another opening of the slot number changes the stored one. */
    nonce: string | null;
    openedAt: number;
    /** The ticket address: spent once by the frame that only enters the slot (never by a frame of the page). */
    enterUrl: string | null;
    /** The slot's origin: the key of the runtime's DevTools record of the page. */
    origin: string | null;
    error: string | null;
  } | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  /** Bumped when a stale slot is to be opened anew on a page switch. */
  const [reopen, setReopen] = useState(0);
  /** The opening (its key) whose ticket the entering frame has spent: from then on the slot's plain addresses work. */
  const [enteredKey, setEnteredKey] = useState<string | null>(null);
  /** The opening whose entering frame was waited for too long: its page is shown before the frame's load. */
  const [waitedKey, setWaitedKey] = useState<string | null>(null);
  /** The opening whose page frames were loaded once more after an entering frame that came late. */
  const [refreshedKey, setRefreshedKey] = useState<string | null>(null);
  /** The opening whose page frame met the slot's refusal (the gateway's 401 page tells the page above). */
  const [refusedKey, setRefusedKey] = useState<string | null>(null);
  /** The openings of a page (port and reload) already opened anew after a refusal: one more try each, never a loop. */
  const refusalReopens = useRef(new Set<string>());
  const [attempt, setAttempt] = useState(0);
  // Neither library has returned the project yet.
  const [missing, setMissing] = useState(false);
  // Why it is on neither side (the machine's word and the store's), for the card; null while it is being looked for.
  const [away, setAway] = useState<TAway | null>(null);
  // Who may do what with the project, from the gateway; where there is none (standalone) the design is as it was.
  const [shareOpen, setShareOpen] = useState(false);
  // Opened from the viewing mode's «Запросить доступ»: the one dialog opens with the request form (stage «ж»).
  const [askOpen, setAskOpen] = useState(false);
  const openShare = (ask: boolean) => {
    setAskOpen(ask);
    setShareOpen(true);
  };
  // the one «Поделиться» of every kind reads the gateway's common access API; an older gateway answers nothing
  // there and the older dialog stays.
  // Read beside the project's access, not after it: both are the hub's, one round trip instead of two in a
  // row; only a gateway known to be absent (standalone) is not asked.
  const shared = useResourceView('design', id, gate.state.k !== ACCESS.absent);
  // A deck's slides and a video's built formats, as their views read them: what the screen of a link offers.
  const deckRead = useDeck(id);
  const videoRead = useVideo(id);
  const focusPending = useRef(accessFocus);
  const seeded = useRef(tabs.length > 0);
  // The link coming back reads the library again, quietly: the open design stays as it is.
  const restored = useLinkRestored(machine);
  // The pages' names and order change while an agent works on the design (a page renamed, added, removed): the library
  // is read again every few seconds while a chat of this design is in a turn, once more as the turn ends, and when the
  // person comes back to the window, so the bar follows without a reload.
  const [fresh, setFresh] = useState(0);
  const convs = useConversationList(machine);
  const drawing =
    project !== null &&
    (convs ?? []).some(
      (c) =>
        (c.id === chat || project.design.convs.includes(c.id)) &&
        (c.state.k === 'starting' || c.state.k === 'working'),
    );
  useEffect(() => {
    if (!drawing) return;
    const timer = setInterval(() => setFresh((n) => n + 1), PAGES_POLL_MS);
    return () => {
      clearInterval(timer);
      setFresh((n) => n + 1);
    };
  }, [drawing]);
  useEffect(() => {
    const onShow = () => {
      if (document.visibilityState === 'visible') setFresh((n) => n + 1);
    };
    document.addEventListener('visibilitychange', onShow);
    return () => document.removeEventListener('visibilitychange', onShow);
  }, []);
  const loaded = useRef(false);
  const onSnapshot = useRef(false);
  // The window's tab is named by the page a design is open on; in a pane the chat names it.
  const route = useRoute();
  /** The design's own address on screen (not in a pane): the page on screen is its `?page=`. */
  // A design kept hidden behind another tab (features/shell/kept-screens) has no address of its own: it moves nothing.
  const onScreen = useTabScope()?.active !== false;
  const card = useCardOf(id);
  const own = pane === undefined && onScreen && route.kind === ROUTE.site && route.id === id ? route : null;
  // Edited with its chat, the tab is the chat's and the chat names it (bindings/tabs.tsx), not the design.
  useTabTitle(
    own ? routePath(own) : routePath({ kind: ROUTE.site, id }),
    pane || (own?.chat && own.edit) ? null : (project?.design.title ?? null),
  );
  const pageSlot = pane ? PANE_PAGE_SLOT : PAGE_SLOT;
  const outsideSlot = pane ? PANE_OUTSIDE_SLOT : OUTSIDE_SLOT;
  // The board's slots are this page's: an app view or a browser tab leasing one would take the board's cookie over.
  useEffect(() => {
    const unpinPage = slotLeases.pin(pageSlot, `design:${pageSlot}`);
    const unpinOutside = slotLeases.pin(outsideSlot, `design:${outsideSlot}`);
    return () => {
      unpinPage();
      unpinOutside();
    };
  }, [pageSlot, outsideSlot]);
  // What a share and the phone's code give: the design's own page, not the chat the pane is in.

  // What a read of the project that found it on neither side leaves behind: the card's reason, or the old error where
  // no hub stands behind the runtime.
  const onAway = useEffectEvent((why: TAway, machineError: string | null) => {
    const silent = awayIsSilent(why);
    // A quiet re-read the machine is slow to answer does not close an open design.
    if (silent && loaded.current) return;
    if (gate.state.k === ACCESS.absent && machineError !== null) {
      setLoadError(machineError);
      return;
    }
    setAway(why);
    setMissing(true);
  });
  const [projectReads] = useState(createProjectReads);
  useEffect(() => () => projectReads.stop(), [projectReads]);
  useEffect(() => {
    // A poll while the slow machine still answers the last read waits for it.
    const signal = projectReads.start(`${machine}|${id}|${card ?? ''}|${attempt}|${String(restored)}`);
    if (signal === null) return;
    const abort = { signal };
    // The machine is asked first; when it is slow, has failed or has not got the project, the hub's snapshot opens the
    // design for viewing, and the machine's answer still replaces it when it comes. A store with
    // no copy never ends the wait for the machine: the project opens from it without the card.
    void readProject(
      id,
      {
        machine: () =>
          machine === HUB_MACHINE
            ? Promise.reject(new Error('no machine'))
            : projectReads.machine(() => fetchLibrary(machine, abort.signal)),
        store: () => fetchStoreLibrary(machine, abort.signal),
      },
      (state) => {
        if (abort.signal.aborted) return;
        if (state.k === PROJECT_READ.away) {
          onAway(state.why, state.machineError);
          return;
        }
        const fromHub = state.from === PROJECT_FROM.store;
        // A quiet re-read that the machine is slow to answer does not turn an open design into the snapshot.
        if (fromHub && loaded.current && !onSnapshot.current) return;
        const read: IProject | null =
          state.from === PROJECT_FROM.store
            ? { design: state.design, port: null, dir: '' }
            : projectIn(state.library, id);
        if (!read) return;
        setMissing(false);
        setAway(null);
        loaded.current = true;
        onSnapshot.current = fromHub;
        // A machine found down stays so while the next look waits for it again: the words do not flicker meanwhile.
        setSnapshot((was) =>
          state.from === PROJECT_FROM.store
            ? {
                at: read.design.updatedAt,
                machine:
                  state.machine === MACHINE_SAID.waiting && was?.machine === MACHINE_SAID.down
                    ? MACHINE_SAID.down
                    : state.machine,
              }
            : null,
        );
        setProject(read);
        const first = seedTabs(read.design.boards);
        if (!seeded.current && first.length > 0) {
          seeded.current = true;
          setTabs(first);
          setTab(first[0].id);
        }
      },
      { store: SNAPSHOT_WAIT_MS, machine: MACHINE_PATIENCE_MS },
      card,
      // Only a design on its own address can take the key into it; a pane has none.
      own ? (found) => !abort.signal.aborted && goTo({ ...own, card: found }, { replace: true }) : undefined,
    );
    // The reads end with another project, machine or attempt (start) or with the page (stop), not with a poll.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [machine, id, card, attempt, restored, fresh]);

  // A role the gateway has just given reaches the runtime a moment later (its snapshot): the library is read again
  // for a while before the project counts as gone.
  const granted = gate.state.k === ACCESS.ready && gate.state.access.role !== null;
  // An unavailable access service and an incomplete library can coincide during startup.
  // Keep the address and the read alive. Only an explicit refusal belongs on the access screen.
  const canRetry = granted || gate.state.k === ACCESS.absent;
  const retries = useRef(0);
  const [exhausted, setExhausted] = useState(false);
  useEffect(() => {
    if (!missing || !canRetry || away === null) return;
    const step = RETRY_STEPS_MS[retries.current];
    // A machine that did not answer has been waited for already (MACHINE_PATIENCE_MS): the card says so at once, and
    // the next look leaves it the same time to answer, so a slow machine is never cut short by the look after it.
    const silent = awayIsSilent(away);
    // After the waits the project is still on its way to the store: the card says so and the library is read again
    // now and then, so the project opens by itself when it arrives.
    if (step === undefined || silent) setExhausted(true);
    // A hub with no store and a machine that has not got the project, or a machine closed to the person: nothing will
    // bring the project here, so after the short steps (a role just given) the card stays without reading again.
    if (step === undefined && awayIsFinal(away)) return;
    const wait = silent ? AWAY_POLL_MS + MACHINE_PATIENCE_MS : (step ?? AWAY_POLL_MS);
    const timer = setTimeout(() => {
      retries.current += 1;
      setAttempt((n) => n + 1);
    }, wait);
    return () => clearTimeout(timer);
  }, [missing, canRetry, attempt, away]);
  /** Looks for the project again from the start: the waits run anew. */
  const lookAgain = () => {
    gate.reload();
    retries.current = 0;
    setMissing(false);
    setExhausted(false);
    setAway(null);
    setLoadError(null);
    setAttempt((n) => n + 1);
  };
  // Opening the dialog asks the gateway again, quietly: a request that came in meanwhile shows up.
  useEffect(() => {
    if (shareOpen) {
      gate.reload();
      shared.reload();
    }
    // reload is stable; only the opening matters.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shareOpen]);
  // A push to `?access=requests` opens the dialog on that block once, for a person who manages.
  useEffect(() => {
    if (focusPending.current && gate.state.k === ACCESS.ready && gate.state.access.canManage) {
      focusPending.current = null;
      setShareOpen(true);
    }
  }, [gate.state]);

  const shownTab = tabs.find((x) => x.id === tab) ?? tabs[0];
  const shownPath = shownTab?.hist[shownTab.hi] ?? '';
  // A design is on its own page or in a pane for as long as it is open: which stage it has never changes.
  const useStage: (options: IStageOptions) => IStageWithChat = pane ? usePaneChatStage : useSiteOnlyStage;
  // The design's chats this machine has: started from it, then the ones that edited its files.
  const startedHere = project?.design.convs;
  const touchedBy = project?.design.touchedBy;
  const tied = useMemo(
    () => [...(startedHere ?? NO_TOUCHED), ...(touchedBy ?? NO_TOUCHED)],
    [startedHere, touchedBy],
  );
  const { stage, chat: paneChat } = useStage({
    machine,
    design: id,
    fromChat: chat,
    dir: project?.dir ?? null,
    tied,
    title: project?.design.title ?? '',
    pageUrl: boardHref(id, shownPath),
    port: project?.port ?? null,
    open,
  });
  // Its chat read on the design's own page (in a chat's pane the chat beside is the one read).
  useStageRead(stage, !pane);

  const current = tabs.find((x) => x.id === tab) ?? tabs[0];
  const path = current?.hist[current.hi] ?? null;
  const shareUrl = designAddress(id, path ?? own?.page ?? null, card);
  const port = project?.port ?? null;

  const slotKey = `${port}|${reloadKey}|${reopen}`;
  const opened = slot?.key === slotKey ? slot : null;
  // The ticket is single-use and lives a minute: a frame of the page that carried it would meet «Откройте превью» the
  // moment it was created again (the stage remounting, a layout restored) or later than that minute. A frame of its own
  // enters the slot once, and every frame of the page loads the plain addresses after it.
  const entering = opened !== null && opened.enterUrl !== null && enteredKey !== opened.key;
  // A frame whose answer never fires load (a 204 of an older runtime, a blocked frame) must not keep the design a
  // skeleton for ever: after a wait the page goes on. The entering frame stays until its own load, though: the slot's
  // cookie comes on the ticket's redirect, and a browser may take seconds over it (the gateway's Clear-Site-Data on a
  // first entry), so a frame taken away at the wait drops the navigation and the cookie with it.
  const enteringKey = entering ? opened.key : null;
  useEffect(() => {
    if (enteringKey === null) return;
    const timer = window.setTimeout(() => setWaitedKey(enteringKey), ENTER_WAIT_MS);
    return () => window.clearTimeout(timer);
  }, [enteringKey]);
  const waited = opened !== null && waitedKey === opened.key;
  // Shown before the cookie came, the page's frames met the slot's refusal: once the entering frame loads, they load
  // their addresses once more (one render without them remounts the frames).
  const lateKey = opened !== null && !entering && waited && refreshedKey !== opened.key ? opened.key : null;
  useEffect(() => {
    if (lateKey === null) return;
    const timer = window.setTimeout(() => {
      setRefreshedKey(lateKey);
      setRefusedKey(null);
    }, 0);
    return () => window.clearTimeout(timer);
  }, [lateKey]);
  // A page frame that went on before the entry met the slot's «Откройте превью»: on a loaded machine the entry's
  // redirect to the design server takes longer than the wait. The refusal is not shown: the frames wait for the entry
  // behind the loader and load again after it (lateKey). A refusal after the entry means the cookie never came: the slot
  // is opened anew with a fresh ticket, once per page opening.
  const slotOriginNow = opened?.origin ?? null;
  const openedKey = opened?.key ?? null;
  useEffect(() => {
    if (slotOriginNow === null || openedKey === null) return;
    const onMessage = (event: MessageEvent) => {
      if (event.origin !== slotOriginNow) return;
      const said = (event.data as { hlViewError?: { kind?: unknown; status?: unknown } } | null)?.hlViewError;
      if (said?.kind === 'refused' && said.status === 401) setRefusedKey(openedKey);
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [slotOriginNow, openedKey]);
  const refused = opened !== null && refusedKey === opened.key;
  const reopenBase = `${port}|${reloadKey}`;
  const refusedAfterEntry = refused && !entering && lateKey === null;
  useEffect(() => {
    if (!refusedAfterEntry || refusalReopens.current.has(reopenBase)) return;
    refusalReopens.current.add(reopenBase);
    const timer = window.setTimeout(() => setReopen((n) => n + 1), 0);
    return () => window.clearTimeout(timer);
  }, [refusedAfterEntry, reopenBase]);
  const mayShow = opened !== null && (!entering || (waited && !refused)) && lateKey === null;
  // The apps on in this document (their panels, selection menu, marks on the boards, the gate before a share). The
  // chat they send tasks to is the one the pane sits beside, or the one the person came from.
  // The design's own chat, when it has no pane or chat it was opened from, is the column's.
  const appsChat =
    paneConv ?? (chat !== null && chat.startsWith('tab-') ? (chat as ConvId) : null) ?? stage?.conv ?? null;
  const plainSrc =
    mayShow && opened.origin !== null && path !== null
      ? slotBoardHref(opened.origin, id, path, appsChat)
      : null;
  const hubSrc = (page: string | null) => (page === null ? null : storeBoardHref(id, page, '', card));
  const src = snapshot !== null ? hubSrc(path) : mayShow ? plainSrc : null;
  const slotOrigin = opened?.origin ?? null;
  const slotError = opened?.error ?? null;
  const gated = gate.state.k === ACCESS.ready ? gate.state.access : null;
  const roleEdits = gate.state.k === ACCESS.absent || (gated !== null && mayDo(gated, 'edit'));
  // The hub's snapshot is only looked at: a save goes to the machine, and the machine is not answering.
  const mayEdit = snapshot === null && roleEdits;
  // An editor whose machine has not got the project yet (a role just given, its sync on the way: GitHub #193) sees the
  // hub's copy. That is no reason to ask for access: «Редактировать» stays, the machine is read again until the project
  // comes, and the editing mode asked for meanwhile opens by itself then.
  const arriving = snapshot !== null && gated !== null && roleEdits;
  // Editing happens on the person's own machine, never on the owner's: when theirs is off (or there is none), the page
  // says so plainly instead of promising the project is on its way, and still opens the editing mode once it answers.
  const machineDown = arriving && snapshot?.machine === MACHINE_SAID.down;
  // A machine still to answer is let finish its read (its wait ends in «down» at worst) before the next one starts.
  const machineWaiting = snapshot?.machine === MACHINE_SAID.waiting;
  // With copies on demand, asking to edit a hub copy brings the project to this machine right away.
  const copyAsked = useRef<string | null>(null);
  // A phone has the design to look at and its chat in a sheet over it. The mode kept with the chat stays what
  // the computer left; decks and videos have a phone editor of their own.
  const phone = usePhone() && pane === undefined && onMode !== undefined;
  const kind = project?.design.kind;
  const phoneLooks = phone && kind !== 'slides' && kind !== 'video';
  const [chatOpen, setChatOpen] = useState(false);
  const phoneChat =
    phone && (mayEdit || arriving) ? { open: chatOpen, onOpen: () => setChatOpen(true) } : null;
  /** The project is wanted on this machine: to be edited, or to be talked about on a phone. */
  const wanted = asked || (phoneChat !== null && chatOpen);
  useEffect(() => {
    if (!arriving || !wanted || machineDown || card !== undefined) return;
    const key = `${machine}|${id}`;
    if (copyAsked.current === key) return;
    copyAsked.current = key;
    void takeCopy(id).catch(() => undefined);
  }, [arriving, wanted, machineDown, card, machine, id]);
  useEffect(() => {
    if (!arriving || machineWaiting) return;
    const wait = machineDown ? AWAY_POLL_MS : wanted ? ARRIVING_ASKED_MS : ARRIVING_MS;
    const timer = setTimeout(() => setAttempt((n) => n + 1), wait);
    return () => clearTimeout(timer);
  }, [arriving, machineWaiting, machineDown, wanted, attempt]);
  // A design is looked at unless the editing mode is asked for (and may be): the pane of a chat always edits, one
  // opened from a chat edits as that chat last had it (design-mode).
  const editing =
    !phoneLooks && snapshot === null && (pane !== undefined || (asked && mayEdit) || onMode === undefined);
  const viewing = !editing;
  // Edited with its chat, the design and the chat are one place, one tab (chat-place.ts): the address names the chat the
  // column shows, and the pair is kept with the page on screen, so the chat opened from anywhere comes back here.
  const columnConv = stage?.conv ?? null;
  const ownChat = own?.chat ?? null;
  const ownEdit = own?.edit === true;
  useEffect(() => {
    if (!own || !editing || columnConv === null) return;
    keepChatPlace(columnConv, { design: id, machine: own.machine ?? machine, page: path });
    if (ownChat !== columnConv || !ownEdit) goTo({ ...own, chat: columnConv, edit: true }, { replace: true });
    // `own` is a new object each render; the chat, the mode and the page are what move this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [own !== null, editing, columnConv, ownChat, ownEdit, path, id, machine]);
  // The slide on screen goes with the words written in a deck's sheet, as with the ones of its own panel.
  const slideNo =
    phoneChat !== null && chatOpen && kind === 'slides'
      ? (project?.design.boards.findIndex((b) => b.path === path) ?? -1) + 1
      : 0;
  const putContext = useEffectEvent((ctx: ReturnType<typeof deckChatContext> | null) =>
    stage?.context?.(ctx),
  );
  useEffect(() => {
    if (slideNo === 0) return;
    putContext(deckChatContext({ slide: slideNo, label: null }));
    return () => putContext(null);
  }, [slideNo]);
  // Looking at a design reads it from the hub's store: no slot, nothing asked of the machine for the boards.
  // A project the store has not got (or a hub that does not answer in time) opens from the machine as before, and the
  // machine's sync puts it into the store meanwhile: the store's revision, once it comes, takes over the frames.
  // Editing asks the store too: its last revision is the board on screen while the machine opens the slot for editing.
  const storeAt = useStoreHead(machine, id, true);
  const storeRev = viewing && storeAt.k === STORE_AT.at ? storeAt.rev : null;
  // Who edits the project now: this page holds the lease while it edits. The banner naming another holder
  // is hidden for now: it could not be closed and named machines nobody knows.
  useEditLease(id, editing, gated !== null && card === undefined && storeAt.k === STORE_AT.at);
  // «Назад» and ⌘Z / ⌘⇧Z: the project's history step by step, while it is edited on its machine.
  const [boardLoading, setBoardLoading] = useState(false);
  const undo = useProjectUndo(machine, id, editing && mayEdit && !boardLoading, slotOriginNow, () => {
    setAttempt((n) => n + 1);
    setReloadKey((n) => n + 1);
  });
  const saving = useDataSaver();
  const offlineTitle = project?.design.kind === 'scene3d' ? undefined : project?.design.title;
  useEffect(() => {
    if (saving || !granted || storeRev === null || offlineTitle === undefined || snapshot !== null) return;
    const timer = setTimeout(() => preloadDesign(machine, id, offlineTitle, storeRev), 5000);
    return () => clearTimeout(timer);
  }, [saving, granted, storeRev, offlineTitle, snapshot, machine, id]);
  const needSlot = !viewing || storeAt.k === STORE_AT.none;
  // The store has nothing of a project that is open from its machine: the machine is asked to put it there at once,
  // so the next look reads the hub.
  const storeLacks = viewing && storeAt.k === STORE_AT.none && project !== null && snapshot === null;
  useStorePush(machine, id, storeLacks);
  /** A board's address in the store at the revision on screen: a newer revision loads the frames again. A video's
   *  scene asks for the scene's runtime (design/public.go GuestSceneParam), as the machine gives it. */
  const scene = project?.design.kind === 'video';
  const storeSrc = (page: string | null) =>
    storeRev === null || page === null ? null : storeBoardAtHref(id, page, storeRev, scene);
  const boardSrc = storeRev === null ? src : storeSrc(path);
  const boardPlainSrc = storeRev === null ? plainSrc : boardSrc;
  /** The board as the store last has it, held on screen while the editing frame opens: no empty wait (chat-place.ts). */
  const heldSrc =
    editing && snapshot === null && storeAt.k === STORE_AT.at && path !== null
      ? storeBoardAtHref(id, path, storeAt.rev, scene)
      : null;
  // Looking at the design keeps the chat the person edited it with: it slides away and comes back.
  const [hadChat, setHadChat] = useState(editing);
  if (editing && !hadChat) setHadChat(true);
  // The boards the agent wrote in the chat beside the design: the switcher marks them.
  const guideUser = useMe();
  const recovery = useDesignRepair(
    machine,
    onScreen && editing && mayEdit ? (paneConv ?? stage?.conv ?? null) : null,
    id,
    path,
  );
  const chatBoards = useChatBoards(appsChat, id);
  const sinopia = useSinopia({
    machine,
    id,
    // A document of an app's type made of a site: only that app's additions hold in it.
    kind: project?.design.appKind?.id ?? project?.design.kind ?? null,
    conversation: appsChat,
    slotOrigin,
    viewing,
    // A site's board is the page itself: an app's write shows once the page loads again. A deck and a video follow
    // their own files.
    onBoardsChanged: project?.design.kind === 'site' ? () => setReloadKey((n) => n + 1) : undefined,
  });

  // The block picked on a slide is what the agent reads as selected, with an app of the document on or not.
  const [picked, setPicked] = useState<IPickedBlock | null>(null);
  const { pickBlock } = sinopia;
  const onPick = useCallback(
    (block: IPickedBlock | null) => {
      setPicked(block);
      pickBlock(block);
    },
    [pickBlock],
  );
  const pickedNodes = useMemo(
    () =>
      picked === null
        ? NO_NODES
        : [{ page: picked.path, tpl: picked.tpl, tag: picked.tag || 'div', text: picked.text }],
    [picked],
  );
  const designBoards = project?.design.boards;
  const sinopiaBoards = useMemo(
    () => designBoards?.map((b) => ({ path: b.path, title: b.title || b.path })),
    [designBoards],
  );
  const sinopiaActions = useRef<ISinopiaActions>({
    onGo: () => undefined,
    onReload: () => undefined,
  });
  // The editor's tools of the page and its screen, for the agent of the chat beside it (page_tools, page_call).
  useSinopiaPage(
    {
      machine,
      conversation: appsChat,
      id,
      kind: project?.design.kind ?? null,
      title: project?.design.title ?? '',
      boards: sinopiaBoards ?? NO_BOARDS,
      path,
      selection: sinopia.selection.length > 0 ? sinopia.selection : pickedNodes,
      viewing,
    },
    sinopiaActions,
  );

  // The slot opens for the page on screen at the time; the pages after it reuse it (see the effect on the path).
  const pathRef = useRef(path);
  const slotRef = useRef(slot);
  useEffect(() => {
    slotRef.current = slot;
  }, [slot]);
  const hasPath = path !== null;
  useEffect(() => {
    pathRef.current = path;
  }, [path]);
  useEffect(() => {
    const first = pathRef.current;
    if (port === null || first === null || !needSlot) return;
    const key = `${port}|${reloadKey}|${reopen}`;
    // Back from the store's view to editing: the slot opened for this key before is still the page's.
    if (slotRef.current?.key === key && slotRef.current.error === null) return;
    let live = true;
    openPreview(machine, { kind: 'port', port }, pageSlot, ENTER_PATH).then(
      (slotOpened) => {
        if (!live) return;
        setSlot({
          key,
          nonce: slotOpened.nonce,
          openedAt: Date.now(),
          // A slot by path has nothing to enter: its pages load at once instead of after a frame of its own.
          enterUrl: slotOpened.byPath === true ? null : slotOpened.enterUrl,
          origin: slotOpened.origin,
          error: null,
        });
      },
      (failure: Error) =>
        live &&
        setSlot({
          key,
          nonce: null,
          openedAt: Date.now(),
          enterUrl: null,
          origin: null,
          error: failure.message,
        }),
    );
    return () => {
      live = false;
    };
    // The path is read once through the ref: a page switch inside an open slot must not open another. A project that
    // had no page yet (a deck whose agent is still making it) opens the slot when its first page comes.
  }, [machine, port, id, reloadKey, reopen, pageSlot, hasPath, needSlot]);

  /**
   * Called where the page on screen may change, with the page it will be (nothing changes when it is the same one).
   * The slot's cookie is one per slot number, so a page switch inside an open slot is only safe while nobody opened
   * that number since ours (another preview, another window: the stamp in core/net/preview-stamp.ts differs) and the
   * cookie is not nearly out; otherwise the slot is opened anew for the page.
   */
  const refreshSlot = (next: string | undefined) => {
    if (opened === null || opened.error !== null || next === path) return;
    if (slotNonce(pageSlot) !== opened.nonce || Date.now() - opened.openedAt > SLOT_FRESH_MS) {
      setReopen((n) => n + 1);
    }
  };

  const copyLink = () => {
    if (gated && isUnowned(gated)) {
      toast(t('next.access.claimBeforeCopy'), { tone: 'error' });
      return;
    }
    writeClipboard(shareUrl)
      .then(() => toast(t('next.site.linkCopied')))
      .catch((failure: Error) =>
        toast(t('next.site.copyFailed'), { tone: 'error', description: failure.message }),
      );
  };

  const updateTab = useCallback(
    (change: (x: ISiteTab) => ISiteTab) =>
      setTabs((list) => list.map((x) => (x.id === (current?.id ?? '') ? change(x) : x))),
    [current?.id, setTabs],
  );

  const navigate = (page: string) => {
    refreshSlot(page);
    updateTab((x) =>
      x.hist[x.hi] === page ? x : { ...x, hist: [...x.hist.slice(0, x.hi + 1), page], hi: x.hi + 1 },
    );
  };

  // What the editor's tools of the page do (useSinopiaPage reads it when a tool runs).
  useEffect(() => {
    sinopiaActions.current = {
      onGo: (page) => navigate(page),
      onReload: () => setReloadKey((n) => n + 1),
    };
  });

  // A sent note's chip asked for one of this design's pages (open-note.ts): the open tab turns to it, or the first tab
  // is that page.
  const turnTo = useEffectEvent((board: string) => {
    seeded.current = true;
    if (!current) {
      const first = newTab(board);
      setTabs([first]);
      setTab(first.id);
      return;
    }
    updateTab((x) =>
      x.hist[x.hi] === board ? x : { ...x, hist: [...x.hist.slice(0, x.hi + 1), board], hi: x.hi + 1 },
    );
  });
  const showRequestedBoard = useEffectEvent((board: string) => {
    if (path === board && current) return;
    refreshSlot(board);
    turnTo(board);
  });
  // A board asked for (the card of a turn that wrote it): the view turns to it. Asked again (another card,
  // the same board clicked again) it turns again; the person's own switches stand meanwhile.
  const askedSeen = useRef(0);
  useEffect(() => {
    if (!askedPage || pageAt === 0 || askedSeen.current === pageAt || !project) return;
    askedSeen.current = pageAt;
    showRequestedBoard(askedPage);
  }, [askedPage, pageAt, project]);
  // The address and the page on screen follow each other: a page switched in the site (a link of a board,
  // the list, a tab) is pushed as `?page=`, so Back and Forward of the browser and a copied address find it; an address
  // that moved (Back, Forward, a deep link) turns the tab, a step of its own history when the page is there.
  const synced = useRef<{ route: string | null; path: string | null } | null>(null);
  const showPage = useEffectEvent((board: string) => {
    if (current?.hist[current.hi - 1] === board) updateTab((x) => ({ ...x, hi: x.hi - 1 }));
    else if (current?.hist[current.hi + 1] === board) updateTab((x) => ({ ...x, hi: x.hi + 1 }));
    else turnTo(board);
  });
  const routePage = own?.page ?? null;
  useEffect(() => {
    if (!own || !project) return;
    const was = synced.current;
    if (was === null || routePage !== was.route) {
      synced.current = { route: routePage, path: routePage ?? path };
      if (routePage !== null && routePage !== path) showPage(routePage);
      else if (routePage === null && path !== null) {
        synced.current = { route: path, path };
        goTo({ ...own, page: path }, { replace: true });
      }
      return;
    }
    if (path !== null && path !== was.path) {
      synced.current = { route: path, path };
      goTo({ ...own, page: path }, { replace: was.path === null });
    }
    // `own` is a new object each render; its page and the page on screen are what move this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [routePage, path, own !== null, project !== null]);

  useEffect(() => {
    const take = () => {
      const board = takeNoteBoard(id, appsChat);
      if (board !== null) showRequestedBoard(board);
    };
    take();
    return onBoardAsked((place) => {
      if (place.design === id && (!place.chat || place.chat === appsChat)) take();
    });
  }, [id, appsChat]);

  // The state of «Опубликовать как сайт» stays with the design while the share dialog opens and closes.
  const boards = project?.design.boards.map((b) => ({ path: b.path, title: b.title || b.path }));
  const sitePublish = usePublish({
    machine,
    project: id,
    title: project?.design.title ?? '',
    pages: boards ?? [],
    enabled:
      gate.state.k === ACCESS.ready &&
      gate.state.access.canManage &&
      !!project &&
      project.design.kind !== 'slides' &&
      project.design.kind !== 'video',
  });
  // The one dialog of every kind (a design, a deck, a video), once the gateway answers its API and the project has an
  // owner; a project without one is still claimed in the older dialog, and a deck or a video keeps its older popover.
  // The machine's library (project) is not waited for: the access is the hub's, and a machine that is away or updating
  // must not keep the dialog from opening.
  const oneDialog =
    isResourceView(shared.state) && shared.state.stored && shared.state.owner !== null ? shared.state : null;
  // Until the view is read (or when it failed) the one dialog still opens at once, with the owner already known from
  // the project's access, a skeleton for the rest, «Повторить» after a failure. Only a view that says «absent» or «not
  // stored» hands over to the older dialog.
  const onePending = gated !== null && (shared.state === null || shared.state === VIEW_STATE.failed);
  // A deck's PDF for guests is built by the runtime while a live link offers it, and stops when none does: the one
  // dialog changes the links, this keeps the runtime in step (the older popover did it itself).
  // The latest end among the live links that offer the PDF (Infinity: one never ends); null: none offers it, or the
  // dialog is not the one here. Whether that end has passed is read in the effect: the clock is not read in render.
  const pdfUntil =
    oneDialog !== null && oneDialog.canManage && project?.design.kind === 'slides' && deckRead !== undefined
      ? (oneDialog.links ?? [])
          .filter((link) => link.disabledAt === null && link.options.pdf === true)
          .reduce(
            (end, link) => Math.max(end, link.expiresAt === null ? Infinity : Date.parse(link.expiresAt)),
            -Infinity,
          )
      : null;
  const pdfAuto = deckRead?.published.pdfAuto;
  const pdfAsked = useRef<boolean | null>(null);
  useEffect(() => {
    if (pdfUntil === null) return;
    const pdfWanted = pdfUntil > Date.now();
    if (pdfWanted === pdfAuto || pdfAsked.current === pdfWanted) return;
    if (pdfWanted && deckRead?.chrome !== true) return;
    pdfAsked.current = pdfWanted;
    putDeckPdfAuto(machine, id, pdfWanted).then(
      (published) => changeDeck(id, (d) => ({ ...d, published })),
      () => {
        pdfAsked.current = null;
      },
    );
  }, [pdfUntil, pdfAuto, deckRead?.chrome, machine, id]);
  // What the screen of a link offers by kind: a design's pages and look, a deck's slides, a video's built formats.
  const linkContext = ((): ILinkContext => {
    if (project?.design.kind === 'slides') return { kind: LINK_KIND.deck, slides: deckRead?.slides.length };
    if (project?.design.kind === 'video')
      return { kind: LINK_KIND.video, formats: videoRead?.settings.formats };
    return { kind: LINK_KIND.design, pages: boards, look: guestViewOf(id) };
  })();
  // Wherever the gateway keeps the project's access, «Поделиться» opens its dialog, in the pane as on the page: who
  // manages shares there, anyone else sees their role, asks for more or copies the link from it.
  const shareButton = ((): ISiteAccess | undefined => {
    if (gated === null) return undefined;
    if (gated.canManage)
      return {
        label: t('next.pane.designShare'),
        onOpen: () =>
          sinopia.gate(
            () => openShare(false),
            () => setShareOpen(false),
          ),
        // A deck and a video open their older share popover only where the one dialog is not there.
        manage: oneDialog === null && !onePending,
      };
    if (gated.role === 'view' || gated.role === 'comment')
      return { label: t('next.access.askEdit'), onOpen: () => openShare(false) };
    return {
      label: t('next.pane.designShare'),
      onOpen: () =>
        sinopia.gate(
          () => openShare(false),
          () => setShareOpen(false),
        ),
    };
  })();

  // The design's side panel: «Инструменты» and «Макет» — the overview, the board's settings kept for
  // everybody, the people's threads, the pages and the versions; the toolbar opens it on a tab.
  const kitInfo = useProjectKit(machine, id);
  const designSide = useDesignSide({
    machine,
    id,
    title: project?.design.title ?? '',
    board: path,
    pages: project ? pagesOf(project.design) : [],
    chat: appsChat,
    chats: project
      ? [...new Set([...(project.design.convs ?? NO_TOUCHED), ...(project.design.touchedBy ?? NO_TOUCHED)])]
      : NO_TOUCHED,
    changed: chatBoards,
    access: gated,
    address: shareUrl,
    kit: kitToView(kitLink, kitInfo.kit?.pin),
    origin: slotOrigin,
    versions: versionsVia({ storeRev, snapshot: snapshot !== null }, card),
    mayEdit,
    onPage: navigate,
    onShare: gated !== null ? () => setShareOpen(true) : undefined,
    onRestored: () => {
      setAttempt((n) => n + 1);
      setReloadKey((n) => n + 1);
    },
    toolPane,
    owner: project?.design.owner?.name ?? null,
    onPagesChanged: () => setAttempt((n) => n + 1),
    hrefOf: (page) => designAddress(id, page, card) ?? '',
    card,
  });
  // The versions of the project and of its kit: «Версии» opens the side panel's tab, the kit's band over the view.

  // Who may change pictures: where there is no gateway the design is as it was (its person edits); otherwise the owner and editors.
  if (gated !== null && gated.role === null) {
    return (
      <NoAccess
        project={id}
        access={gated}
        onAsked={gate.apply}
        view={isResourceView(shared.state) ? shared.state : null}
        onView={shared.apply}
        onBack={onLeaveProject}
      />
    );
  }
  if (missing && project === null && canRetry && exhausted && away !== null) {
    return (
      <ProjectAway
        key={`${id}:${away}`}
        why={away}
        ownerName={gated?.ownerName ?? ''}
        onBack={onLeaveProject}
        onRetry={lookAgain}
      />
    );
  }

  // «Опубликовать как сайт» lives in «Поделиться», where a manager edits a site design.
  const mayPublish =
    !viewing &&
    gated?.canManage === true &&
    !!project &&
    project.design.kind !== 'slides' &&
    project.design.kind !== 'video';
  // A board's error card sends its error to the design's chat. Looking at the design, that is a request to edit it:
  // the mode switches, the chat opens and the message goes there, so the person sees it and the answer.
  const sendBoardError = stage?.report;
  const onBoardError =
    mayEdit && sendBoardError
      ? (words: string) => {
          if (phoneChat) setChatOpen(true);
          else if (viewing) setMode(true);
          sendBoardError(words);
        }
      : undefined;
  // A document of an app's type made of a site carries the app's label on its bar.
  const appKind = project?.design.appKind ?? null;
  const appChip =
    appKind && !pane ? (
      <span className="hx-kit-chip hx-kit-chip--app" title={appKind.appName}>
        {appKind.title}
      </span>
    ) : null;
  const linkChip =
    kitLink && !pane ? (
      <KitChip
        link={kitLink}
        onOpen={() =>
          goTo({
            kind: ROUTE.kit,
            id: kitLink.kit,
            theme: kitLink.theme,
            ...(kitLink.version ? { version: kitLink.version } : {}),
          })
        }
      />
    ) : null;
  const kitChip =
    appChip && linkChip ? (
      <>
        {appChip}
        {linkChip}
      </>
    ) : (
      (appChip ?? linkChip)
    );

  const versions = project
    ? { open: designSide.panel.tab === 'versions', onToggle: () => designSide.panel.open('versions') }
    : undefined;
  const modeButton: ISiteMode | undefined = (() => {
    if (pane || !onMode) return undefined;
    const state = t(modeStateKey(modeKindOf(project?.design.kind), editing));
    if (editing)
      return {
        state,
        editing,
        versions,
        undo: mayEdit ? { back: undo.back, busy: undo.busy } : undefined,
        action: { onClick: () => setMode(false), ask: false },
      };
    if (mayEdit || arriving)
      return { state, editing, versions, action: { onClick: () => setMode(true), ask: false } };
    return {
      state,
      editing,
      versions,
      action: shareButton ? { onClick: () => openShare(true), ask: true } : null,
    };
  })();
  const kitBand =
    project !== null && hasKitBand(kitInfo) ? (
      <KitBand
        machine={machine}
        id={id}
        info={kitInfo}
        mayEdit={mayEdit}
        onOpenProject={(other) => goTo({ kind: ROUTE.site, id: other })}
        onOpenKit={(kit) => goTo({ kind: ROUTE.kit, id: kit, version: KIT_DRAFT_VERSION })}
        onKitChanged={() => setReloadKey((n) => n + 1)}
      />
    ) : undefined;

  // Before the project is known (the library, the gateway's answer, the waits for a role just given) the design's
  // frame stands with its loader, and a failed read says why with a retry: the screen is never empty.
  if (project === null && (missing || loadError !== null)) {
    return (
      <SiteView
        title=""
        pages={[]}
        tabs={[]}
        tab=""
        src={null}
        error={missing ? null : loadError}
        reloadKey={0}
        onNavigate={() => undefined}
        onHistory={() => undefined}
        onReload={() => undefined}
        onOpenOutside={() => undefined}
        onCopyLink={() => undefined}
        onRetry={lookAgain}
        onOpenDrawer={onOpenDrawer}
      />
    );
  }

  const site = (
    <SiteView
      key={id}
      title={project?.design.title ?? ''}
      pages={project ? pagesOf(project.design) : []}
      tabs={tabs}
      tab={current?.id ?? ''}
      src={boardSrc}
      frameScope={JSON.stringify([machine, id, storeRev, slotKey, reloadKey, viewing, snapshot?.at])}
      nextFrame={
        storeRev !== null && project && path !== null
          ? storeSrc(
              project.design.boards[project.design.boards.findIndex((b) => b.path === path) + 1]?.path ??
                null,
            )
          : null
      }
      heldSrc={heldSrc}
      {...recovery}
      guideStorageKey={guideUser.k === 'ready' ? 'hx-sinopia-guide-v1:' + personKey(guideUser.me) : undefined}
      plainSrc={boardPlainSrc}
      phoneUrl={isPublicAddress(shareUrl) ? shareUrl : null}
      error={slotError}
      reloadKey={reloadKey}
      onNavigate={navigate}
      onHistory={(step) => {
        refreshSlot(
          current && current.hist[Math.max(0, Math.min(current.hist.length - 1, current.hi + step))],
        );
        updateTab((x) => ({ ...x, hi: Math.max(0, Math.min(x.hist.length - 1, x.hi + step)) }));
      }}
      onReload={() => setReloadKey((n) => n + 1)}
      onOpenOutside={() => {
        if (port === null || path === null) return;
        openPreview(machine, { kind: 'port', port }, outsideSlot, boardHref(id, path)).then(
          (slot) => window.open(slot.enterUrl, '_blank', 'noopener'),
          (failure: Error) =>
            toast(t('next.site.openFailed'), { tone: 'error', description: failure.message }),
        );
      }}
      onCopyLink={copyLink}
      onRetry={() => setReloadKey((n) => n + 1)}
      onOpenDrawer={onOpenDrawer}
      stage={hadChat && !phoneLooks ? stage : undefined}
      away={viewing}
      chatBoards={chatBoards}
      onNewBoard={
        mayEdit && stage?.fill
          ? () => {
              if (phoneChat) setChatOpen(true);
              else if (viewing) setMode(true);
              stage.fill?.(t('next.site.boardNewAsk'));
            }
          : undefined
      }
      onBoardError={onBoardError}
      pane={pane && { onShare: copyLink, chat: paneChat }}
      toolPane={viewing ? null : toolPane}
      onLoading={setBoardLoading}
      mode={modeButton}
      access={shareButton}
      // The kit's link is the design system of «Макет» → «Обзор»; the bar keeps only what the project is.
      kit={appChip}
      devtools={viewing ? undefined : { machine, slot: slotOrigin, artifact: id }}
      images={!viewing && mayEdit && project ? { machine, artifact: id } : undefined}
      drawDesign={project ? { machine, artifact: id } : undefined}
      downloads={
        project
          ? {
              machine,
              artifact: id,
              title: project.design.title,
              archives: mayEdit,
              transfer: () => packOut.start([id]),
            }
          : undefined
      }
      memoryKey={id}
      designPanel={designSide.panel}
      comments={designSide.commentMode}
      tweaksPort={designSide.tweaksPort}
      commentsLayer={viewing ? designSide.commentsLayer : undefined}
    />
  );

  // A deck and a video take the same host props: the boards, the board on screen, the slot's frames and the site view
  // as their fallback. Anything else, and a project not read yet, is the site view.
  const kindView = () => {
    if (!project) return site;
    const host = {
      machine,
      id,
      title: project.design.title,
      boards: project.design.boards.map((b) => ({ path: b.path, title: b.title || b.path })),
      path,
      onGo: navigate,
      src: boardSrc ?? heldSrc,
      frameSrc: (page: string) => {
        if (storeRev !== null) return storeSrc(page);
        if (snapshot !== null) return hubSrc(page);
        if (mayShow && opened.origin !== null) return slotBoardHref(opened.origin, id, page, appsChat);
        return editing && storeAt.k === STORE_AT.at ? storeBoardAtHref(id, page, storeAt.rev, scene) : null;
      },
      slotError,
      onReload: () => setReloadKey((n) => n + 1),
      stage: viewing ? undefined : stage,
      onBoardError,
      pane: pane && { onBack: pane.onBack },
      access: shareButton,
      kit: kitChip,
      kitLink,
      viewing,
      mode: modeButton,
      mayEdit,
      maxed,
      onToggleMax,
      onOpenDrawer,
      fallback: site,
    };
    if (project.design.kind === 'scene3d')
      return (
        <DesignlyScene3d
          machine={machine}
          id={id}
          title={project.design.title}
          viewing={viewing}
          stage={hadChat && !phoneLooks ? stage : undefined}
          away={viewing}
          fromStore={snapshot !== null || storeRev !== null}
          mode={phoneLooks ? undefined : modeButton}
          access={shareButton}
          pane={host.pane}
          maxed={maxed}
          onToggleMax={onToggleMax}
          onOpenDrawer={onOpenDrawer}
        />
      );
    if (project.design.kind === 'video') return <DesignlyVideo {...host} />;
    if (project.design.kind === 'slides')
      return <DesignlyDeck {...host} onPick={onPick} onStale={() => setAttempt((n) => n + 1)} />;
    return site;
  };

  return (
    <PhoneChatContext value={phoneChat}>
      <PhoneChatSheet
        open={phoneChat !== null && chatOpen && onScreen}
        onClose={() => setChatOpen(false)}
        meta={stage?.chatMeta}
      >
        {mayEdit ? (
          stage?.deckChat
        ) : (
          <p className="hx-phone-chat__wait">
            {t(machineDown ? 'next.site.editorOffline' : 'next.site.arriving', {
              time: snapshot ? snapshotTime(snapshot.at) : '',
            })}
          </p>
        )}
      </PhoneChatSheet>
      {entering && opened !== null && (
        <iframe
          className="hx-kit-enter"
          src={opened.enterUrl ?? undefined}
          title=""
          aria-hidden="true"
          tabIndex={-1}
          onLoad={() => {
            setEnteredKey(opened.key);
            // A refusal met before the entry is answered by the frames' reload after it, not by another opening.
            setRefusedKey((was) => (was === opened.key && waitedKey !== opened.key ? null : was));
          }}
        />
      )}
      {designSide.portal}
      {designSide.wrap(
        <SinopiaStage
          machine={machine}
          kind={project?.design.kind ?? null}
          id={id}
          conversation={appsChat}
          sinopia={sinopia}
          viewing={viewing}
          band={kitBand}
        >
          {kindView()}
        </SinopiaStage>,
      )}
      {packOut.dialog}
      {snapshot !== null && (
        <div className="hx-snapshot" role="status">
          {t(
            machineDown
              ? 'next.site.editorOffline'
              : arriving
                ? 'next.site.arriving'
                : snapshot.machine === MACHINE_SAID.absent
                  ? 'next.site.snapshotView'
                  : 'next.site.snapshot',
            {
              time: snapshotTime(snapshot.at),
            },
          )}
        </div>
      )}
      {gated !== null && (oneDialog !== null || onePending) && (
        <ResourceShare
          open={shareOpen}
          onClose={() => setShareOpen(false)}
          target={{ kind: 'design', id }}
          title={project?.design.title ?? oneDialog?.resource.title ?? id}
          view={oneDialog}
          failed={shared.state === VIEW_STATE.failed}
          onRetry={shared.reload}
          knownOwner={
            gated.owner !== null || gated.ownerName
              ? {
                  name: gated.ownerName || (gated.owner ?? ''),
                  email: gated.owner,
                  you: gated.role === 'owner',
                }
              : null
          }
          onNext={(next) => {
            shared.apply(next);
            // The page's own gate (who may edit pictures, the share button) follows what changed.
            gate.reload();
          }}
          address={shareUrl}
          onCopyLink={copyLink}
          focus={accessFocus}
          ask={askOpen}
          links={{
            project: id,
            access: gated,
            onNext: gate.apply,
            pages: boards,
          }}
          publish={mayPublish ? sitePublish : undefined}
          linkContext={linkContext}
        />
      )}
      {gated !== null && oneDialog === null && !onePending && (
        <ShareDialog
          open={shareOpen}
          onClose={() => setShareOpen(false)}
          project={id}
          title={project?.design.title ?? ''}
          access={gated}
          focus={accessFocus}
          onNext={gate.apply}
          pages={boards}
          onCopyLink={copyLink}
          extra={mayPublish ? <PublishSection state={sitePublish} /> : undefined}
          onClaim={async () => {
            await claimOwnership(machine, id);
            const next = await fetchAccess(id);
            if (next) gate.apply(next);
          }}
        />
      )}
    </PhoneChatContext>
  );
};

/** The design with its machine's voice in the fields its cards and its picture editor answer with. */
/** The copy of a shared project the address names (its card key), for the project on screen. */
const useCardOf = (id: string): string | undefined => {
  const route = useRoute();
  return route.kind === ROUTE.site && route.id === id ? route.card : undefined;
};

/**
 * Opened without a network, a design shows its offline copy. A live design stays live when the network
 * goes (what is drawn stays drawn); a copy gives way to the live design as soon as the network is back.
 */
const DesignlySiteBody = (props: IBodyProps) => {
  const offline = useOffline();
  const [fromCopy, setFromCopy] = useState(offline);
  if (fromCopy && !offline) setFromCopy(false);
  if (fromCopy) return <OfflineDesign machine={props.machine} id={props.id} onBack={props.pane?.onBack} />;
  return <DesignlySiteLive {...props} />;
};

const DesignlySiteLive = (props: IBodyProps) => {
  const card = useCardOf(props.id);
  const gate = useProjectAccess(props.id, card);
  const ownerSource =
    !props.chat && !props.pane && gate.state.k === ACCESS.ready && gate.state.access.role === ROLE.owner
      ? gate.state.access.ownerWorkMachine
      : undefined;
  const machine = ownerSource || props.machine;
  return (
    <ReplyMachine.Provider value={machine}>
      <DesignlySiteInner key={machine} {...props} machine={machine} gate={gate} />
    </ReplyMachine.Provider>
  );
};

const DesignlySite = (props: IDesignlySiteProps) => <DesignlySiteBody key={props.id} {...props} />;

export interface IDesignlyPaneSiteProps {
  machine: MachineId;
  id: string;
  page?: string | null;
  pageAt?: number;
  /** The chat the pane is beside: it edits the design, its field gets the notes. */
  conv: ConvId;
  onBack: () => void;
}

/** A design opened in the right pane: the full viewer, with the chat on its left as the one that edits it. */
export const DesignlyPaneSite = ({
  machine,
  id,
  conv,
  onBack,
  page = null,
  pageAt = 0,
}: IDesignlyPaneSiteProps) => (
  <DesignlySiteBody
    key={id}
    machine={machine}
    id={id}
    page={page}
    pageAt={pageAt}
    chat={conv}
    maxed={false}
    onToggleMax={() => undefined}
    onOpenDrawer={() => undefined}
    onLeaveProject={onBack}
    pane={{ conv, onBack }}
  />
);

export default DesignlySite;
