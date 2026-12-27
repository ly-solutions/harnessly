// The deck's shell: bar, strip, stage, panel and the scenes of a deck (create, edit, show, record, done, montage,
// link), with the state attributes the board defines (data-screen, data-panel, data-pick, data-full, data-drag,
// data-lmode, data-es, data-embed, data-paused). The shell holds what the parts share — the screen, the slide on
// screen, the panel's mode and tab, the selected and hovered block, the open popover or sheet — and talks to the board
// on screen through the deck bridge: it turns the board's deck mode on, writes hand edits (text, style, move) into the
// board's source through the patch route, and shows the frame, grip and guides of the blocks.
import { useDataSaver } from '@/next/core/net/data-saver';
import { offlineDownload } from '../offline-download';
import { useLiveHint, useLiveMark } from '@/next/features/voice-live/live-mark';
import { tourSignal } from '@/next/stores/tour';
import { placeOf } from '@/next/features/keys/chord';
import { pressKey } from '@/next/features/designly/sdk/keys';
import { useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { kitFileUrl, type IKitLink } from '@/next/features/designly/kit/kit-api';
import KitOrigin from '@/next/features/designly/kit/kit-origin';
import { boardNode } from '@/next/features/designly/kit/use-kit-link';
import type { ISiteAccess, ISiteMode, ISiteStage } from '@/next/features/designly/site-view';
import { ChatTerminalSlotContext } from '@/next/features/terminal/chat-terminal';
import type { MachineId } from '@/next/protocol/v2';
import { t } from '@/next/i18n';
import { toast } from '@/next/features/designly/sdk/toast';
import { useMedia } from '@/next/ui/use-media';
import { usePresence, PRESENCE } from '@/next/ui/presence';
import { goTo, ROUTE } from '@/next/routes/routes';
import { putDeckSettingsLocal, putDeckSlide, useDeck } from '@/next/stores/deck';
import { thumbPath } from '@/next/features/designly/api';
import {
  addDeckSlide,
  fetchKitLayouts,
  patchDeck,
  putDeckNotes,
  putDeckSettings,
  type IKitLayout,
} from '@/next/features/designly/deck/api';
import {
  DECK_PRESS,
  postDeck,
  type TDeckBoardMessage,
  type TDeckHostMessage,
  type TDeckRect,
  type TDeckMode,
} from '@/next/features/designly/deck/bridge';
import {
  DECK_OPENS,
  DECK_PANEL,
  DECK_SCREEN,
  DECK_TAB,
  type IDeckContext,
  type IDeckRecording,
  type IDeckSettings,
  type TDeckExport,
  type TDeckLayout,
  type TDeckOpens,
  type TDeckPatch,
  type TDeckScreen,
  type TDeckTab,
} from '@/next/features/designly/deck/types';
import { useDeckChatPlacement } from '@/next/features/designly/deck/panel-drag';
import { DECK_BOARD_H, DECK_BOARD_W, deckIndexOf, deckStep } from '@/next/features/designly/deck/layout';
import { DECK_KEY, useDeckKeys, type TDeckKey } from '@/next/features/designly/deck/use-deck-keys';
import { useBoardErrors } from '@/next/features/designly/use-board-errors';
import { useDeckBridge } from '@/next/features/designly/deck/use-deck-bridge';
import { pageOfLink, type IPageGo } from '@/next/features/designly/page-link';
import ImageActions, { type IImageOpen } from '@/next/features/designly/image-gen/image-actions';
import { frameScale, screenBoxOf, type IImageAct } from '@/next/features/designly/image-gen/image-act';
import DeckBar from '@/next/features/designly/deck/deck-bar';
import DeckStrip, { DECK_PENDING_THUMBS } from '@/next/features/designly/deck/deck-strip';
import DeckStage from '@/next/features/designly/deck/deck-stage';
import { deckHold, deckPlayBlock, slideOfBoard } from '@/next/features/designly/deck/deck-making';
import DeckOverlay, { type IDeckDrag, type IDeckHover } from '@/next/features/designly/deck/deck-overlay';
import DeckToolbar, {
  isVisualSelection,
  type IDeckImageHost,
  type IDeckSelection,
  type IDeckTextLook,
} from '@/next/features/designly/deck/deck-toolbar';
import {
  genKey,
  latestGenWas,
  noteGenWas,
  reloadIfOnScreen,
  showBoardOnScreen,
  useGenRuns,
  type IGenApplied,
  type TGenApply,
} from '@/next/features/designly/image-gen/gen-store';
import { DeckNotesLine, DeckPager, type IDeckSubsDictation } from '@/next/features/designly/deck/deck-subs';
import DeckStyle, { DECK_THEMES, deckTheme, useThemeVars } from '@/next/features/designly/deck/deck-style';
import DeckMenu, { deckDownloads, exportDeck, lastRecording } from '@/next/features/designly/deck/deck-menu';
import DeckMdock from '@/next/features/designly/deck/deck-mdock';
import DeckShow from '@/next/features/designly/deck/deck-show';
import DeckFullscreen from '@/next/features/designly/deck/deck-full';
import DeckRec from '@/next/features/designly/deck/deck-rec';
import DeckDone from '@/next/features/designly/deck/deck-done';
import DeckShare from '@/next/features/designly/deck/deck-share';
import DeckCut from '@/next/features/designly/deck/deck-cut';
import type { IDeckPlayHost, IDeckPointer } from '@/next/features/designly/deck/deck-play';
import DeckToast, { deckToast } from '@/next/features/designly/deck/deck-toast';
import { DECK_SHEET_EXIT_MS, EditSheet, NotesSheet } from '@/next/features/designly/deck/deck-sheets';
import { PhoneChatContext } from '@/next/features/designly/phone-chat';
import { DeckPanel, deckChatContext, focusDeckChat } from '@/next/features/designly/deck/deck-panel';
import { DeckCommentLayer } from '@/next/features/designly/deck/deck-comments';
import {
  closeDeckDraft,
  escapeDeckComment,
  feedDeckRing,
  openDeckDraft,
  startDeckPick,
  stopDeckPick,
  useDeckPick,
} from '@/next/features/designly/deck/comment-ui';
import { useDeckComments } from '@/next/features/designly/deck/use-deck-comments';
import CommentsLayer from '@/next/features/designly/panel/comments-layer';
import { useSiteCommentsContext } from '@/next/features/designly/panel/use-site-comments';
import { frameOrigin } from '@/next/features/designly/bridge-origin';
import { useDeckDictation } from '@/next/features/designly/deck/dictation';
import { DICT } from '@/next/features/designly/deck/dictation-state';
import { changeSitePages } from '@/next/features/designly/panel/api';
import { downloadPdf } from '@/next/features/designly/deck/download-pdf';
import { runDeckExport } from '@/next/features/designly/deck/exports';
import { DECK_EXPORT } from '@/next/features/designly/deck/types';
import { DECK_KEEP_MAX, DECK_KEEP_PHONE, warmOrder } from '@/next/features/designly/deck/warm';

/** A pane at least this wide (px) shows the deck as its own page does: the panel, the strip on the left. */
const DECK_PANE_WIDE_PX = 1100;

export interface IDeckBoard {
  path: string;
  title: string;
}

/** A block selected on a slide, as an app's selection item takes it: the board's file, its number, its fingerprint. */
export interface IDeckPicked {
  path: string;
  tpl: number;
  was: string;
  text: string;
  tag: string;
  rect: TDeckRect;
}

export interface IDeckViewProps {
  machine: MachineId;
  /** The project's id: the deck routes' `artifact`. */
  id: string;
  title: string;
  /** The deck's boards in the order of its pages; the deck's own state (notes, comments) comes from the store. */
  boards: readonly IDeckBoard[];
  /** The board on screen; null before the project is read. */
  path: string | null;
  onGo: (path: string) => void;
  /** The frame address of the board on screen: on the first frame it is the slot's ticket address. Null while the slot opens. */
  src: string | null;
  /**
   * The plain address of any board in the open slot (a second frame for the crossfade, the next slide's mini), valid
   * once the first frame has loaded `src`; null before the slot is open.
   */
  frameSrc: (path: string) => string | null;
  slotError: string | null;
  onReload: () => void;
  /** Called when slide list changes (delete/reorder) so the parent reloads the project. */
  onStale?: () => void;
  /** The site's stage: its `chat` is the panel's Чат tab, `context` and `ask` talk to it. */
  stage?: ISiteStage;
  /** Set in the right pane beside a chat: the compact column (`data-embed`), its chat is the host's. */
  pane?: { onBack: () => void };
  access?: ISiteAccess;
  /** The kit the deck is made from: its chip on the bar. */
  kit?: ReactNode;
  /** The kit's nodes on the deck's slides: «Из кита», «Открыть в ките», «Показать макет» over the slide on screen. */
  kitLink?: IKitLink | null;
  /** The deck is looked at, as a guest of its link sees it (the `link` screen), until the editing is asked for. */
  viewing?: boolean;
  /** A board's error card sends its error to the design's chat (switching to editing); absent: it only copies. */
  onBoardError?: (words: string) => void;
  /** «Редактировать» / «Запросить доступ» while looking, «Просмотр» while editing; absent in the pane of a chat. */
  mode?: ISiteMode;
  /** The person may change the deck: its pictures get «Изменить» / «Сгенерировать» on them. */
  mayEdit?: boolean;
  maxed: boolean;
  /** Null where there is nothing to widen: the full Sinopia view opens its sidebar from the rail itself. */
  onToggleMax: (() => void) | null;
  onOpenDrawer: () => void;
  /** What shows until the shell is built: the site view of the same project. */
  fallback: ReactNode;
  /** The deck's state could not be read: why (the shell still shows the boards). */
  deckError?: string | null;
  /** The block selected on the slide (null once none is): the apps' selection bar works on it. */
  onPick?: (picked: IDeckPicked | null) => void;
}

/** The board's breakpoints (not the app's): ≤560 is a phone. */
export const DECK_PHONE_QUERY = '(max-width: 560px)';

const POP = { style: 'style', menu: 'menu', share: 'share' } as const;
type TPop = (typeof POP)[keyof typeof POP];
const POP_EXIT_MS = 160;

/** The phone's sheets under the slide: a text's edit sheet, the notes sheet, the comment being written. */
export const DECK_SHEET = { edit: 'edit', notes: 'notes', comment: 'comment' } as const;
export type TDeckSheet = (typeof DECK_SHEET)[keyof typeof DECK_SHEET];

/**
 * Where a press keeps the selected block: its toolbar, its frame's grip and reset, the phone's edit sheet, and the
 * chat's field («Попросить…» asks about the block there).
 */
const DECK_SEL_TOOLS = '.hx-deck-tb, .hx-deck-overlay, .hx-deck-esheet, .hx-composer';

/** A press on the toolbar takes the focus out of the board: the deselect it causes within this time is ignored. */
const HOLD_MS = 400;
/** The host chat's field in the sidebar takes this long to be there, ms. */
const FOCUS_DELAY_MS = 60;
/** The board answers which block is at a point within this time; later the comment goes without a label. */
const HIT_MS = 800;

const MODE_OF: Partial<Record<TDeckScreen, TDeckMode>> = {
  edit: 'edit',
  show: 'show',
  rec: 'rec',
  link: 'guest',
};

const LAYOUT_KEYS = {
  cover: 'next.deck.style.layoutCover',
  statement: 'next.deck.style.layoutStatement',
  list: 'next.deck.style.layoutList',
  cards: 'next.deck.style.layoutCards',
} as const satisfies Record<TDeckLayout, string>;

/** Focuses the host chat's field (the deck in a chat's sidebar has no panel of its own). */
const focusComposer = (scope: ParentNode | null) =>
  setTimeout(
    () => scope?.querySelector<HTMLTextAreaElement>('.hx-composer__input')?.focus({ preventScroll: true }),
    FOCUS_DELAY_MS,
  );

/** Appends a slide's file version to its frame URL so edited slides always reload cleanly (even pre-warmed or hub-served ones). */
export const withSlideVersion = (address: string | null, version?: string): string | null => {
  if (address === null || !version) return address;
  const sep = address.includes('?') ? '&' : '?';
  return `${address}${sep}dkv=${encodeURIComponent(version)}`;
};

const DeckView = (props: IDeckViewProps) => {
  const {
    machine,
    id,
    title,
    boards,
    path,
    onGo,
    src,
    stage,
    pane,
    access,
    mayEdit = false,
    deckError = null,
    viewing = false,
    onBoardError,
  } = props;
  const deck = useDeck(id) ?? null;
  const phone = useMedia(DECK_PHONE_QUERY);
  const phoneChat = useContext(PhoneChatContext);
  const termSlot = useContext(ChatTerminalSlotContext);
  // In the right pane the deck is the compact column (strip below, chat on the left) while the pane is narrow; a pane
  // as wide as the deck's own page (expanded to the whole window) shows the page's layout, with its panel and chat.
  const [wide, setWide] = useState(false);
  const embed = pane !== undefined && !wide;
  const frameRef = useRef<HTMLIFrameElement>(null);

  const [screen, setScreen] = useState<TDeckScreen>(viewing ? DECK_SCREEN.link : DECK_SCREEN.edit);

  const [tab, setTab] = useState<TDeckTab>(DECK_TAB.chat);
  const [pop, setPop] = useState<TPop | null>(null);
  const shownPop = usePresence(pop, POP_EXIT_MS);
  const [sheet, setSheet] = useState<TDeckSheet | null>(null);
  const shownSheet = usePresence(sheet, DECK_SHEET_EXIT_MS);
  /** Sends to the board on screen (to its frame's origin only). */
  const post = (message: TDeckHostMessage) => postDeck(frameRef.current, src, message);
  const pick = useDeckPick(id);
  // The design's threads: a slide is commented as a board of a site is, with the same pins, cards and list.
  // Without them (a deck shown alone, a gallery) the deck's own comments stay.
  const threads = useSiteCommentsContext();
  const picking = pick.picking || (threads?.placing ?? false);
  const [bridgedSrc, setBridgedSrc] = useState<string | null>(null);
  const bridged = src !== null && bridgedSrc === src;
  const [kitLayouts, setKitLayouts] = useState<readonly IKitLayout[]>([]);
  useEffect(() => {
    const abort = new AbortController();
    fetchKitLayouts(machine, abort.signal).then(setKitLayouts, () => undefined);
    return () => abort.abort();
  }, [machine]);
  const comments = useDeckComments(machine, id);
  const dict = useDeckDictation(machine, id);
  const [sel, setSel] = useState<IDeckSelection | null>(null);
  /** A button on a picture of the board was pressed: the editor or the generator is open for it. */
  const [imageOpen, setImageOpen] = useState<IImageOpen | null>(null);
  const [hover, setHover] = useState<IDeckHover | null>(null);
  const [drag, setDrag] = useState<IDeckDrag | null>(null);
  const [grip, setGrip] = useState(false);
  const [subsOn, setSubsOn] = useState(false);
  const [lmode, setLmode] = useState<TDeckOpens>(DECK_OPENS.slides);
  const [lfull, setLfull] = useState(false);
  useEffect(() => {
    if (lfull) tourSignal('deck:full');
  }, [lfull]);
  // The mode asked for from outside (the address) puts the deck on the screen that is its own.
  const [wasViewing, setWasViewing] = useState(viewing);
  if (wasViewing !== viewing) {
    setWasViewing(viewing);
    setScreen(viewing ? DECK_SCREEN.link : DECK_SCREEN.edit);
    setLmode(DECK_OPENS.slides);
    setLfull(false);
  }
  const [board, setBoard] = useState<{ w: number; h: number } | null>(null);
  /** What the person set on blocks this session, by `<page>:<tpl>`. */
  const [looks, setLooks] = useState<Record<string, IDeckTextLook>>({});
  /** The layout asked of the agent per slide. */
  const [layouts, setLayouts] = useState<Record<string, TDeckLayout>>({});
  /** Bumped by every own write to a board: the strip's pictures are drawn anew. */
  const [edits, setEdits] = useState(0);
  /** The steps of the slide on screen (the board's ready) and the one the show or the recording stands at. */
  const [steps, setSteps] = useState(0);
  const [boardTransition, setBoardTransition] = useState('');
  /** Moves with each `ready` of the board on screen: the stage fades a new slide in once it is drawn. */
  const [painted, setPainted] = useState(0);
  const [playStep, setPlayStep] = useState(0);
  /** In-editor step preview (`null` = full editable slide; `0..steps` = previewing a step without mutating). */
  const [editStep, setEditStep] = useState<number | null>(null);
  const [navDir, setNavDir] = useState<'next' | 'prev'>('next');
  const [wantLastStep, setWantLastStep] = useState(false);
  const [pendingEditStep, setPendingEditStep] = useState<number | null | undefined>(undefined);
  /** The recording just made: «Готово» and the montage show it. */
  const [rec, setRec] = useState<IDeckRecording | null>(null);
  const [paused, setPaused] = useState(false);
  const pointerListeners = useRef(new Set<(pointer: IDeckPointer) => void>());
  const heldAt = useRef(0);
  /** The board's answers to «which block is here», by request. */
  const hits = useRef(new Map<number, (label: string) => void>());
  const hitReq = useRef(0);
  /** The pointer is on the block frame's buttons; the board said «over nothing» meanwhile. */
  const hot = useRef(false);
  const lostHover = useRef(false);

  const index = deckIndexOf(boards, path);
  const total = boards.length;
  // The hands-on tour waits for these (stores/tour.ts): a slide turned to, the show started.
  useEffect(() => tourSignal(`deck:slide:${index}`), [index]);
  useEffect(() => tourSignal(`deck:screen:${screen}`), [screen]);
  const current = boards[index] ?? null;
  const slide = deck?.slides.find((s) => s.path === current?.path) ?? deck?.slides[index] ?? null;
  const kitNode = boardNode(props.kitLink ?? null, slide?.path ?? current?.path ?? null);
  const n = index + 1;
  // The agent of the deck's chat at work: blank slides are being made, not left empty.
  const busy = stage?.busy === true;
  const slides = deck?.slides ?? null;
  const hold = deckHold({ total, slide, busy });
  const playBlock = deckPlayBlock({ total, slides, busy });
  /** A slide to talk about: the chip «Слайд N» goes with it, not with a placeholder. */
  const drawn = hold === null && current !== null;
  const w = board?.w ?? slide?.w ?? DECK_BOARD_W;
  const h = board?.h ?? slide?.h ?? DECK_BOARD_H;
  const edit = screen === DECK_SCREEN.edit;
  // The apps' selection bar works on the block selected on the slide on screen.
  const onPick = props.onPick;
  const pickedPath = current?.path ?? null;
  useEffect(() => {
    if (!onPick) return;
    onPick(
      sel !== null && pickedPath !== null && edit
        ? {
            path: pickedPath,
            tpl: sel.tpl,
            was: sel.was,
            text: sel.text ?? '',
            tag: sel.tag ?? '',
            rect: sel.rect,
          }
        : null,
    );
  }, [onPick, sel, pickedPath, edit]);
  const ctx: IDeckContext | null = drawn
    ? {
        slide: n,
        label: sel?.label ?? null,
        tpl: sel?.tpl ?? null,
        path: current?.path ?? null,
        title: current?.title ?? null,
      }
    : null;
  const embedChip = embed && edit && ctx ? deckChatContext(ctx) : null;
  const embedLabel = embedChip?.label ?? null;
  const embedText = embedChip?.text ?? null;
  const embedSelected = embedChip?.selected ?? false;
  const embedTpl = embedChip?.tpl ?? null;
  const embedContext = useRef(stage?.context);
  useLayoutEffect(() => {
    embedContext.current = stage?.context;
  });
  useEffect(() => {
    if (!embed) return;
    embedContext.current?.(
      embedLabel === null || embedText === null
        ? null
        : { label: embedLabel, text: embedText, selected: embedSelected, tpl: embedTpl },
    );
    return () => embedContext.current?.(null);
  }, [embed, embedLabel, embedText, embedSelected, embedTpl]);
  const themeRef = useThemeVars<HTMLDivElement>(
    deck ? deckTheme(deck.settings).vars : DECK_THEMES[0].vars,
    deck?.settings.font,
  );
  const chatPlace = useDeckChatPlacement({ hostRef: themeRef, stage, phone, embed, active: edit });
  const inPane = pane !== undefined;
  useLayoutEffect(() => {
    const root = themeRef.current;
    if (!inPane || !root) return;
    const fit = () => setWide(root.clientWidth >= DECK_PANE_WIDE_PX);
    fit();
    const watch = new ResizeObserver(fit);
    watch.observe(root);
    return () => watch.disconnect();
  }, [inPane, themeRef]);

  // A new slide starts with nothing selected or hovered; the board says its size again when it is ready.
  const [shownPath, setShownPath] = useState(path);
  if (shownPath !== path) {
    setShownPath(path);
    setSel(null);
    setImageOpen(null);
    setHover(null);
    setDrag(null);
    const targetSlide = deck?.slides.find((s) => s.path === path);
    const targetSteps = targetSlide?.steps?.length ?? 0;
    setSteps(targetSteps);
    setBoardTransition(targetSlide?.transition ?? '');
    setPlayStep(wantLastStep ? targetSteps : 0);
    if (pendingEditStep !== undefined) {
      setEditStep(pendingEditStep);
      setPendingEditStep(undefined);
    } else {
      setEditStep(null);
    }
    if (sheet === DECK_SHEET.edit) setSheet(null);
  }
  // Leaving the editor drops what belongs to it.
  const [shownScreen, setShownScreen] = useState(screen);
  if (shownScreen !== screen) {
    setShownScreen(screen);
    setSel(null);
    setImageOpen(null);
    setHover(null);
    setPop(null);
    setSheet(null);
    setPlayStep(0);
    setEditStep(null);
    setWantLastStep(false);
  }
  // A comment is left in the editor and on the guest's link; the other screens drop the one being started.
  const commentable = edit || screen === DECK_SCREEN.link;
  useEffect(() => {
    if (commentable) return;
    stopDeckPick(id);
    closeDeckDraft(id);
  }, [commentable, id]);

  // A press anywhere in the app outside the selection's own tools ends the edit in place (the board saves the text): the
  // board hears only presses inside its frame, and its focus leaving the frame keeps the edit for those tools.
  const hasSel = sel !== null;
  const postRef = useRef(post);
  useLayoutEffect(() => {
    postRef.current = post;
  });
  useEffect(() => {
    if (!hasSel) return;
    const down = (event: PointerEvent) => {
      const target = event.target instanceof Element ? event.target : null;
      if (target?.closest(DECK_SEL_TOOLS)) return;
      postRef.current({ type: 'tk:deck-done' });
      setSel(null);
    };
    document.addEventListener('pointerdown', down, true);
    return () => document.removeEventListener('pointerdown', down, true);
  }, [hasSel]);

  const slideSteps = Math.max(steps, slide?.steps?.length ?? 0);
  const slideTransition = slide?.transition || boardTransition || '';
  const stepping = screen === DECK_SCREEN.show || screen === DECK_SCREEN.rec || screen === DECK_SCREEN.link;
  const activeStep = stepping ? playStep : editStep;

  const setStepTo = (nextStep: number | null) => {
    if (stepping) {
      const clamped = nextStep === null ? slideSteps : Math.max(0, Math.min(slideSteps, nextStep));
      setPlayStep(clamped);
      post({ type: 'tk:deck-step', n: clamped });
      return;
    }
    if (edit) {
      const clamped = nextStep === null ? null : Math.max(0, Math.min(slideSteps, nextStep));
      setEditStep(clamped);
      post({ type: 'tk:deck-step', n: clamped });
    }
  };

  const go = (to: number, opts?: { lastStep?: boolean; editStep?: number | null }) => {
    const target = boards[to];
    if (!target) return;
    setNavDir(to < index ? 'prev' : 'next');
    if (target.path === path) {
      if (opts?.editStep !== undefined) setStepTo(opts.editStep);
      return;
    }
    setWantLastStep(opts?.lastStep === true);
    setPendingEditStep(opts?.editStep);
    onGo(target.path);
  };
  const step = (by: number) => {
    if (stepping) {
      if (by > 0) {
        if (playStep < slideSteps) {
          setStepTo(playStep + 1);
          return;
        }
        if (index < total - 1) go(index + 1);
        return;
      }
      if (by < 0) {
        if (playStep > 0) {
          setStepTo(playStep - 1);
          return;
        }
        if (index > 0) go(index - 1, { lastStep: true });
        return;
      }
    }
    if (edit && editStep !== null) {
      if (by > 0) {
        if (editStep < slideSteps) {
          setStepTo(editStep + 1);
          return;
        }
        if (index < total - 1) go(index + 1, { editStep: 0 });
        return;
      }
      if (by < 0) {
        if (editStep > 0) {
          setStepTo(editStep - 1);
          return;
        }
        if (index > 0) go(index - 1, { editStep: null });
        return;
      }
    }
    const to = deckStep(index, by, total);
    if (to !== null) go(to);
  };
  const togglePop = (which: TPop) => setPop((now) => (now === which ? null : which));
  // «Скачать» on the bar; «Ещё» opens it too.
  const [downloadOn, setDownloadOn] = useState(false);
  const openPanel = (on: TDeckTab) => {
    setTab(on);
    chatPlace.openPanel();
  };
  const back = () => {
    if (!edit && !viewing) {
      setScreen(DECK_SCREEN.edit);
      setLfull(false);
      return;
    }
    if (pane) pane.onBack();
    else goTo({ kind: ROUTE.designly });
  };
  const startPick = () => {
    setPop(null);
    setSel(null);
    if (threads) threads.setPlacing(!threads.placing);
    else startDeckPick(id);
  };
  const ask = (words: string) => stage?.ask?.(words);
  /** «Попросить…»: the chat about the block, its field in focus. */
  const askAgent = () => {
    if (embed) {
      if (ctx) stage?.context?.(deckChatContext(ctx));
      focusComposer(document);
      return;
    }
    openPanel(DECK_TAB.chat);
    focusDeckChat();
  };
  /** A point of the board (its px) in percent of the slide, and on the screen. */
  const percentOf = (x: number, y: number) => ({ px: (x / w) * 100, py: (y / h) * 100 });
  const screenOf = (x: number, y: number) => {
    const box = frameRef.current?.getBoundingClientRect();
    if (!box) return { left: 0, top: 0 };
    return { left: box.left + (x / w) * box.width, top: box.top + (y / h) * box.height };
  };
  /** Which block the board has at a point (percent of the slide); '' when it does not answer in time. */
  const hit = (x: number, y: number) =>
    new Promise<string>((resolve) => {
      const req = (hitReq.current += 1);
      hits.current.set(req, (label) => {
        hits.current.delete(req);
        resolve(label);
      });
      post({ type: 'tk:deck-hit', req, x: (x / 100) * w, y: (y / 100) * h });
      window.setTimeout(() => hits.current.get(req)?.(''), HIT_MS);
    });
  const shorter = () => {
    if (!sel) return;
    deckToast(t('next.deck.toolbar.shorterToast'));
    ask(t('next.deck.toolbar.shorterAsk', { n, label: sel.label }));
  };

  /** Forces DeckStage to crossfade a fresh frame from the host origin on tk:reload or rollback, per slide path so prewarmed neighbours stay cached. */
  const [stageReloads, setStageReloads] = useState<Record<string, number>>({});

  /** The board shows its source again: a hand edit's live preview the source did not take is gone. */
  const reloadBoard = () => {
    const key = current?.path ?? path ?? '';
    setStageReloads((prev) => ({ ...prev, [key]: (prev[key] ?? 0) + 1 }));
  };
  // The slide on screen the agent has just drawn (blank a moment ago): its frame is read again, the drawing is not left
  // to the board's own live update.
  const drawnAt = useRef<{ id: string; blank: boolean } | null>(null);
  useEffect(() => {
    const was = drawnAt.current;
    drawnAt.current = slide ? { id: slide.id, blank: slide.blank } : null;
    if (slide && was?.id === slide.id && was.blank && !slide.blank) reloadBoard();
    // reloadBoard reads the frame through a ref; only the slide turning from blank to drawn matters.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [slide?.id, slide?.blank]);

  /**
   * Writes a hand edit into the board on screen; the board redraws itself on success. A refusal or a failure is said
   * and the board is read anew, so the live preview of the text, style or move does not stay as if it were written.
   */
  // A picture is written long after the render that started it: what it needs of the screen is read when it lands.
  useEffect(() => {
    showBoardOnScreen(slide?.id ?? null, reloadBoard);
  });
  const write = (change: TDeckPatch, slideId: string): Promise<IGenApplied | null> => {
    const reload = () => {
      reloadIfOnScreen(slideId);
    };
    return patchDeck(machine, id, slideId, change).then(
      (result) => {
        if (result.ok) {
          setEdits((v) => v + 1);
          return { was: result.was };
        }
        reload();
        toast(t(result.code === 'dynamic' ? 'next.deck.edit.dynamic' : 'next.deck.edit.changed'), {
          tone: 'warning',
        });
        return null;
      },
      (failure: Error) => {
        reload();
        toast(t('next.deck.edit.failed'), { tone: 'error', description: failure.message });
        return null;
      },
    );
  };
  const patch = (change: TDeckPatch) => {
    if (!slide) return;
    void write(change, slide.id);
  };

  /** Writes a drawn picture into the element a run was started on; true once the machine confirmed it. */
  const imageApply =
    (slideId: string, tpl: number, started: string): TGenApply =>
    (pic, drawn) =>
      write(
        {
          op: 'image',
          tpl,
          // The latest fingerprint the board gave the element: the first picture changes its style, and with it this.
          was: latestGenWas(genKey(id, slideId, tpl)) ?? started,
          src: pic.src,
          job: drawn.job,
          prompt: drawn.prompt,
        },
        slideId,
      );
  const imageHost: IDeckImageHost | undefined =
    slide && sel && isVisualSelection(sel)
      ? {
          machine,
          artifact: id,
          board: slide.id,
          apply: imageApply(slide.id, sel.tpl, sel.was),
        }
      : undefined;

  // The veil over each element a picture is being drawn into: told to the board on screen, and again when it reloads.
  const runs = useGenRuns();
  const veiled = useRef(new Set<number>());
  const veilFor = useRef<string | null>(null);
  useEffect(() => {
    if (!slide) return;
    // Another slide, or a board that loaded anew, has no veils yet: they are all told again.
    const board = `${slide.id}:${painted}`;
    if (veilFor.current !== board) {
      veilFor.current = board;
      veiled.current.clear();
    }
    const want = new Set(
      runs.filter((run) => run.key === genKey(id, slide.id, run.tpl)).map((run) => run.tpl),
    );
    for (const tpl of want) {
      if (!veiled.current.has(tpl)) post({ type: 'tk:gen', tpl, on: true });
    }
    for (const tpl of veiled.current) {
      if (!want.has(tpl)) post({ type: 'tk:gen', tpl, on: false });
    }
    veiled.current = want;
    // post reads the frame on screen through a ref; the runs and the slide say when to tell the board.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [runs, slide?.id, id, painted]);

  // The ring of the voice's quick edit on its block of the slide (live-mark.ts).
  const live = useLiveMark();
  const liveTpl = useRef<number | null>(null);
  useEffect(() => {
    const tpl = live?.tpl ?? liveTpl.current;
    liveTpl.current = live?.tpl ?? null;
    if (tpl !== null) post({ type: 'tk:live', tpl, phase: live?.phase ?? null });
    // post reads the frame on screen through a ref; the mark and the slide say when to tell the board.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [live, slide?.id, painted]);

  const liveHint = useLiveHint();
  useEffect(() => {
    if (liveHint) post({ type: 'tk:live-find', hint: liveHint.hint });
    // post reads the frame on screen through a ref; a new hint says when to tell the board.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [liveHint]);

  /** A block's move as written: board px, in px where the block sits in a container of its own. */
  const movePatch = (d: IDeckDrag): TDeckPatch =>
    d.px
      ? { op: 'move', tpl: d.tpl, was: d.was, x: d.x, y: d.y, unit: 'px' }
      : { op: 'move', tpl: d.tpl, was: d.was, x: d.x, y: d.y };

  const styleBlock = (prop: string, value: string | null) => {
    if (!sel || !slide) return;
    const key = `${slide.id}:${sel.tpl}`;
    post({ type: 'tk:deck-style', tpl: sel.tpl, prop, value });
    const look = looks[key] ?? {};
    const next: IDeckTextLook = { ...look };
    if (prop === 'font-weight') next.bold = value !== null;
    if (prop === 'font-style') next.italic = value !== null;
    if (prop === 'color') next.color = value;
    if (prop === 'background') next.background = value;
    if (prop === 'font-size' && value) next.size = Number.parseFloat(value);
    if (prop === 'font-family') {
      const font = Object.entries({ inter: 'Inter', golos: 'Golos', serif: 'Georgia' }).find(([, head]) =>
        value?.includes(head),
      );
      if (font) next.font = font[0] as IDeckTextLook['font'];
    }
    setLooks({ ...looks, [key]: next });
    patch({ op: 'style', tpl: sel.tpl, was: sel.was, style: { [prop]: value } });
  };

  const onBoard = (message: TDeckBoardMessage) => {
    switch (message.k) {
      case 'ready': {
        setBoard({ w: message.w, h: message.h });
        setSteps(message.steps);
        setBoardTransition(message.transition ?? '');
        if (wantLastStep && stepping) {
          setWantLastStep(false);
          setPlayStep(message.steps);
          post({ type: 'tk:deck-step', n: message.steps });
        } else if (stepping) {
          post({ type: 'tk:deck-step', n: Math.min(playStep, message.steps) });
        } else if (edit && editStep !== null) {
          const clamped = Math.min(editStep, message.steps);
          setEditStep(clamped);
          post({ type: 'tk:deck-step', n: clamped });
        }
        setPainted((v) => v + 1);
        setBridgedSrc(src);
        return;
      }
      case 'hover':
        if (drag !== null || !edit || picking) return;
        if (message.tpl === null || message.rect === null) {
          lostHover.current = true;
          if (!hot.current) setHover(null);
          return;
        }
        lostHover.current = false;
        if (slide) noteGenWas(genKey(id, slide.id, message.tpl), message.was);
        setHover({
          tpl: message.tpl,
          name: message.name,
          rect: message.rect,
          moved: message.moved,
          movable: message.movable,
          tx: message.tx,
          ty: message.ty,
          was: message.was,
          px: message.px,
        });
        return;
      case 'select':
        if (!edit || picking) return;
        if (slide) noteGenWas(genKey(id, slide.id, message.tpl), message.was);
        setSel({
          tpl: message.tpl,
          label: message.label,
          kind: message.kind,
          size: message.size,
          rect: message.rect,
          was: message.was,
          ratio: message.ratio,
          gen: message.gen,
          text: message.text,
          tag: message.tag,
        });
        if (phone) setSheet(DECK_SHEET.edit);
        return;
      case 'tap':
        if (edit && phone && !picking) setSheet(DECK_SHEET.edit);
        return;
      case 'deselect':
        if (Date.now() - heldAt.current < HOLD_MS || sheet === DECK_SHEET.edit) return;
        setSel(null);
        return;
      case 'text':
        if (message.html !== message.was)
          patch({
            op: 'text',
            tpl: message.tpl,
            ...(message.textKey ? { textKey: message.textKey } : {}),
            was: message.was,
            html: message.html,
          });
        return;
      case 'dynamic':
        toast(t('next.deck.edit.dynamic'));
        return;
      case 'drag': {
        const moved: IDeckDrag = {
          tpl: message.tpl,
          x: message.x,
          y: message.y,
          guides: message.guides,
          was: message.was,
          px: message.px,
        };
        if (!message.end) {
          setDrag(moved);
          return;
        }
        setDrag(null);
        patch(movePatch(moved));
        return;
      }
      case 'hit':
        hits.current.get(message.req)?.(message.label);
        return;
      case 'pointer':
        pointerListeners.current.forEach((fn) => fn({ x: message.x, y: message.y, down: message.down }));
        return;
      case 'press':
        feedDeckRing(id, message.phase === DECK_PRESS.ring ? percentOf(message.x, message.y) : null);
        return;
      case 'pick-off':
        stopDeckPick(id);
        return;
      case 'held': {
        feedDeckRing(id, null);
        if (!commentable) return;
        if (threads) {
          // A held finger starts a comment; the block it is about is then tapped, as on a site's board.
          threads.setPlacing(true);
          return;
        }
        const at = percentOf(message.x, message.y);
        const near = screenOf(message.x, message.y);
        if (message.label) {
          openDeckDraft(id, { x: at.px, y: at.py, label: message.label, at: near });
        } else {
          void hit(at.px, at.py).then((label) => openDeckDraft(id, { x: at.px, y: at.py, label, at: near }));
        }
        return;
      }
      default:
        return;
    }
  };

  const fullReturnRef = useRef<boolean>(false);

  const enterFull = (fromStart = false) => {
    fullReturnRef.current = screen === DECK_SCREEN.edit;
    if (screen !== DECK_SCREEN.link) setScreen(DECK_SCREEN.link);
    setLmode(DECK_OPENS.slides);
    setLfull(true);
    if (fromStart) go(0);
    const el = themeRef.current;
    if (el && typeof el.requestFullscreen === 'function' && document.fullscreenElement !== el) {
      void el.requestFullscreen().catch(() => undefined);
    }
  };

  const exitFull = () => {
    setLfull(false);
    if (fullReturnRef.current) {
      fullReturnRef.current = false;
      setScreen(DECK_SCREEN.edit);
    }
    if (
      typeof document !== 'undefined' &&
      document.fullscreenElement &&
      typeof document.exitFullscreen === 'function'
    ) {
      void document.exitFullscreen().catch(() => undefined);
    }
  };

  // Sync native browser fullscreen exit (e.g. pressing native Esc) back into deck state.
  useEffect(() => {
    const onFsChange = () => {
      if (lfull && !document.fullscreenElement) {
        setLfull(false);
        if (fullReturnRef.current) {
          fullReturnRef.current = false;
          setScreen(DECK_SCREEN.edit);
        }
      }
    };
    document.addEventListener('fullscreenchange', onFsChange);
    return () => document.removeEventListener('fullscreenchange', onFsChange);
  }, [lfull]);

  // PowerPoint F5 (start from slide 1) / Shift+F5 (start from current slide) in edit or viewing mode.
  useEffect(() => {
    if (lfull || screen === DECK_SCREEN.show || screen === DECK_SCREEN.rec) return;
    const onF5 = (event: KeyboardEvent) => {
      if (event.key !== 'F5' || event.metaKey || event.ctrlKey || event.altKey) return;
      event.preventDefault();
      enterFull(!event.shiftKey);
    };
    window.addEventListener('keydown', onF5);
    return () => window.removeEventListener('keydown', onF5);
    // enterFull reads latest state via closure on each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lfull, screen]);

  const onKey = (key: TDeckKey) => {
    switch (key) {
      case DECK_KEY.next:
        step(1);
        return;
      case DECK_KEY.prev:
        step(-1);
        return;
      case DECK_KEY.first:
        go(0);
        return;
      case DECK_KEY.last:
        go(total - 1);
        return;
      case DECK_KEY.comment:
        startPick();
        return;
      case DECK_KEY.full:
        if (lfull) exitFull();
        else enterFull(false);
        return;
      case DECK_KEY.show:
        if (viewing || playBlock !== null) return;
        setScreen(DECK_SCREEN.show);
        return;
      case DECK_KEY.rec:
        if (viewing || playBlock !== null) return;
        setScreen(DECK_SCREEN.rec);
        go(0);
        return;
      case DECK_KEY.escape:
        if (threads?.placing) {
          threads.setPlacing(false);
          return;
        }
        if (escapeDeckComment(id)) return;
        if (lfull) {
          exitFull();
          return;
        }
        if (screen === DECK_SCREEN.show || screen === DECK_SCREEN.rec || screen === DECK_SCREEN.cut) {
          setScreen(DECK_SCREEN.edit);
          return;
        }
        if (sheet !== null) {
          setSheet(null);
          return;
        }
        if (sel) post({ type: 'tk:deck-done' });
        setPop(null);
        setSel(null);
    }
  };

  // The show and the recording take their keys themselves (on the window): a key pressed over the board goes there too.
  const playing = screen === DECK_SCREEN.show || screen === DECK_SCREEN.rec;
  // A key pressed over the board is the deck's (or the show's) as if pressed on the page.
  /** The board's pictures wear their buttons only in the editor, for a person who may change the deck. */
  const imagesOn = mayEdit && edit;
  const onImage = (said: 'hello' | IImageAct) => {
    if (said === 'hello') {
      post({ type: 'tk:images', on: imagesOn, scale: frameScale(frameRef.current) });
      return;
    }
    const at = frameRef.current?.getBoundingClientRect();
    if (!imagesOn || !at || !slide) return;
    setImageOpen({ act: said, box: screenBoxOf(at, said) });
  };
  // A link of a slide to another page of the deck turns to that slide; a link to a page that is not a slide
  // of it says so.
  const onLink = (link: IPageGo) => {
    const to = pageOfLink(
      link,
      boards.map((b) => ({ path: b.path, name: b.title })),
      path,
    );
    const at = to === null ? -1 : boards.findIndex((b) => b.path === to);
    if (at < 0) {
      deckToast(t('next.site.linkMissing', { page: link.ref.slice(link.ref.lastIndexOf('/') + 1) }));
      return;
    }
    go(at);
  };
  // The board on screen is in the deck's mode of the screen; a board loaded later is told when it loads.
  const mode = MODE_OF[screen] ?? null;
  // The show and the recording uncover a slide's steps one by one; the editor shows them all.
  const tellLive = () => post({ type: 'tk:deck-live', on: mode !== null, paused: mode === 'rec' && paused });
  const tellMode = () => {
    post({ type: 'tk:tweaks-host', on: true, open: false });
    post({ type: 'tk:images', on: imagesOn, scale: frameScale(frameRef.current) });
    if (mode !== null) post({ type: 'tk:deck', on: true, mode });
    post({ type: 'tk:pick', on: picking });
    if (stepping) post({ type: 'tk:deck-step', n: playStep });
    else if (edit) post({ type: 'tk:deck-step', n: editStep });
    // Restore the click before unfreezing the media of a slide that was loaded ahead.
    tellLive();
  };
  useDeckBridge(
    frameRef,
    src,
    onBoard,
    (key) => pressKey(placeOf(key, '')),
    onImage,
    onLink,
    reloadBoard,
    tellMode,
  );
  useBoardErrors({
    report: onBoardError,
    // The slide is two frames while it changes (the one leaving, the one coming): either may hold the board on screen.
    frames: () =>
      [...(frameRef.current?.parentElement?.querySelectorAll('iframe') ?? [])].map((frame) => ({
        frame,
        src: frame.src,
      })),
    board: () => path ?? '',
  });
  useDeckKeys(!playing && !lfull, screen, onKey);
  useEffect(() => {
    if (bridged) post({ type: 'tk:pick', on: picking });
    // post reads the current frame ref; only bridge readiness, pick mode and slide changes matter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bridged, picking, src]);
  const versionOf = (boardPath: string | null | undefined, base?: string) => {
    const r = boardPath ? (stageReloads[boardPath] ?? 0) : 0;
    if (base && r > 0) return `${base}-r${r}`;
    return base ?? (r > 0 ? `r${r}` : undefined);
  };
  const stageSrc = withSlideVersion(src, versionOf(current?.path ?? path, slide?.version));
  // The boards of the other slides are loaded ahead once the slide on screen is drawn, its neighbours first,
  // and stay loaded (warm.ts); a recording takes the processor for itself, and a slide being made holds the stage, so
  // nothing new loads meanwhile. A board loaded ahead is told the mode, so that it says when it is drawn.
  const aheadSrcs = warmOrder(boards.length, index)
    .flatMap((i) => {
      const board = boards[i];
      const info = board ? deck?.slides.find((s) => s.path === board.path) : undefined;
      // A page the agent has not drawn yet (as the stage's own placeholder reads it) is not loaded ahead.
      if (!board || info?.blank === true) return [];
      const address = withSlideVersion(props.frameSrc(board.path), versionOf(board.path, info?.version));
      return address === null ? [] : [address];
    })
    .slice(0, phone ? DECK_KEEP_PHONE : DECK_KEEP_MAX);
  const saving = useDataSaver();
  const warmAhead = hold === null && screen !== DECK_SCREEN.rec;
  const tellAhead = (frame: HTMLIFrameElement, address: string) => {
    if (mode !== null) postDeck(frame, address, { type: 'tk:deck', on: true, mode });
    postDeck(frame, address, { type: 'tk:deck-live', on: false });
  };
  const tellAway = (frame: HTMLIFrameElement, address: string) =>
    postDeck(frame, address, { type: 'tk:deck-live', on: false });
  // The board is the stage's width shrunk to the stage: its buttons are told the scale again whenever the stage is resized.
  useEffect(() => {
    const frame = frameRef.current;
    const tell = () => post({ type: 'tk:images', on: imagesOn, scale: frameScale(frameRef.current) });
    tell();
    const stage = frame?.parentElement;
    if (!stage) return;
    let raf = 0;
    const watch = new ResizeObserver(() => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(tell);
    });
    watch.observe(stage);
    return () => {
      cancelAnimationFrame(raf);
      watch.disconnect();
    };
    // post reads the frame on screen through a ref; the right to change pictures and the slide on show say when to tell it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [imagesOn, src]);
  useEffect(() => {
    if (mode !== null) post({ type: 'tk:deck', on: true, mode });
    if (stepping) post({ type: 'tk:deck-step', n: 0 });
    else if (edit) post({ type: 'tk:deck-step', n: null });
    // post reads the frame on screen through a ref; only the mode changing must send it again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode]);
  useEffect(() => {
    tellLive();
    // A turn or reload goes through tellMode. A pause must not reset the slide's step.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, paused]);

  const host: IDeckPlayHost = {
    slides: deck?.slides ?? [],
    index,
    onGo: go,
    steps,
    step: playStep,
    onStep: (n) => {
      setPlayStep(n);
      post({ type: 'tk:deck-step', n });
    },
    slideRect: () => frameRef.current?.getBoundingClientRect() ?? null,
    onPointer: (listener) => {
      pointerListeners.current.add(listener);
      return () => pointerListeners.current.delete(listener);
    },
    setPointer: (on) => post({ type: 'tk:deck-pointer', on }),
    frameSrc: props.frameSrc,
  };
  const toEditor = () => setScreen(DECK_SCREEN.edit);

  const saveNotes = async (text: string) => {
    if (!slide) return;
    putDeckSlide(id, await putDeckNotes(machine, id, slide.id, text));
  };
  const saveSettings = async (change: Partial<IDeckSettings>) => {
    putDeckSettingsLocal(id, await putDeckSettings(machine, id, change));
  };
  const pickLayout = (layout: TDeckLayout) => {
    if (!slide) return;
    setLayouts({ ...layouts, [slide.id]: layout });
    ask(t('next.deck.style.layoutAsk', { n, layout: t(LAYOUT_KEYS[layout]) }));
  };
  /** An export; an MP4 is of `recId`, else of the last finished recording. */
  const runExport = (format: TDeckExport, recId?: string) => {
    setPop(null);
    const of = format === 'mp4' && deck ? (recId ?? lastRecording(deck) ?? undefined) : undefined;
    return exportDeck(machine, id, format, of);
  };
  const listensTo = dict.state.phase === DICT.listening ? dict.state.target : null;
  const dictation: IDeckSubsDictation = {
    page: listensTo?.kind === 'slide' ? listensTo.page : null,
    said: dict.said,
    available: dict.available,
    onMic: (page) => dict.toggle({ kind: 'slide', page }, t('next.deck.subs.doneToast')),
  };

  const crumbs: Record<TDeckScreen, string> = {
    create: t('next.deck.bar.crumbCreate'),
    edit: current?.title ?? '',
    show: current?.title ?? '',
    rec: current?.title ?? '',
    done: t('next.deck.bar.crumbDone'),
    cut: t('next.deck.bar.crumbCut'),
    link: t('next.deck.bar.crumbLink', { n, total }),
  };
  const panelMode = chatPlace.panelMode;
  const look = sel && slide ? (looks[`${slide.id}:${sel.tpl}`] ?? {}) : {};
  // The sheet the slide rises above (`--esh` by data-sheet); it comes down as the sheet starts to leave.
  const sheetUp = ((): TDeckSheet | null => {
    if (!phone) return null;
    if (pick.draft) return DECK_SHEET.comment;
    if (edit && sheet !== null && shownSheet.state === PRESENCE.open) return sheet;
    return null;
  })();
  const mdock = phone && edit && panelMode === DECK_PANEL.off && sheet === null && !pick.draft;
  // «Поделиться» is the one dialog of every kind; the deck's older popover only where the gateway has none.
  const onShare = access ? () => (access.manage ? togglePop(POP.share) : access.onOpen()) : undefined;

  return (
    <div
      ref={themeRef}
      className="hx-deck"
      data-screen={screen}
      data-panel={panelMode}
      data-dock={chatPlace.dock}
      data-mode={chatPlace.siteMode}
      data-min={chatPlace.min}
      data-pick={picking ? '1' : '0'}
      data-full={screen === DECK_SCREEN.link && lfull ? '1' : '0'}
      data-drag={drag !== null ? '1' : '0'}
      data-grip={grip ? '1' : undefined}
      data-lmode={screen === DECK_SCREEN.link ? lmode : DECK_OPENS.slides}
      data-es={sheetUp !== null ? '1' : '0'}
      data-sheet={sheetUp ?? undefined}
      data-embed={embed ? '1' : '0'}
      data-subs={edit && subsOn && drawn ? '1' : '0'}
      data-paused={screen === DECK_SCREEN.rec && paused ? '1' : '0'}
    >
      {!embed && (
        <DeckPanel
          mode={panelMode}
          tab={tab}
          onMode={chatPlace.setMode}
          onTab={setTab}
          stage={stage?.deckChat ?? null}
          slideIndex={index}
          onGo={go}
          ctx={ctx}
          phone={phone}
          machine={machine}
          artifact={id}
          dict={dict}
          comments={comments}
          site={stage}
          placement={chatPlace.placement}
        />
      )}
      {!embed && panelMode === DECK_PANEL.island && stage?.island}
      {!embed && termSlot && <div className="hx-site__term" ref={termSlot} />}

      <div className="hx-browser hx-deck__surface">
        <DeckBar
          mode={props.mode}
          screen={screen}
          title={title}
          crumb={crumbs[screen]}
          boards={boards}
          index={index}
          onGo={go}
          onAddSlide={stage?.ask ? () => ask(t('next.deck.strip.addAsk', { n })) : undefined}
          onBack={pane ? back : undefined}
          onPanel={chatPlace.togglePanel}
          panelOn={chatPlace.panelOn}
          onComment={startPick}
          pins={
            threads && src !== null && current
              ? {
                  count: threads.boardThreads(current.path).filter((th) => !th.root.resolved).length,
                  shown: threads.shown,
                  toggle: () => threads.setShown(!threads.shown),
                }
              : undefined
          }
          onStyle={() => togglePop(POP.style)}
          styleOn={pop === POP.style}
          onShow={() => onKey(DECK_KEY.show)}
          onRec={() => onKey(DECK_KEY.rec)}
          playBlocked={playBlock === null ? null : t(playBlock)}
          hasVideo={deck !== null && lastRecording(deck) !== null}
          onShare={onShare}
          kit={props.kit}
          shareOn={pop === POP.share}
          onMore={() => togglePop(POP.menu)}
          moreOn={pop === POP.menu}
          lmode={lmode}
          onLmode={(m) => {
            setLmode(m);
            if (m === DECK_OPENS.video) setLfull(false);
          }}
          onFull={() => onKey(DECK_KEY.full)}
          onVideoLink={() => onShare?.()}
          onDownloadMp4={() => runExport('mp4', rec?.summary.id)}
          downloads={[
            ...deckDownloads(
              deck,
              mayEdit,
              (format) => runExport(format),
              current
                ? {
                    onPng: () =>
                      runDeckExport(machine, id, DECK_EXPORT.png, { board: current.path }).catch(
                        () => undefined,
                      ),
                    onPdf: () => downloadPdf(machine, id, current.path),
                    onHtml: () =>
                      runDeckExport(machine, id, DECK_EXPORT.html, { board: current.path }).catch(
                        () => undefined,
                      ),
                  }
                : null,
            ).map((item) => ({
              ...item,
              jobKey: JSON.stringify([
                machine,
                id,
                item.id,
                item.id.startsWith('slide-') ? current?.path : undefined,
              ]),
            })),
            ...offlineDownload(machine, id, title),
          ]}
          downloadOn={downloadOn}
          onDownloadOn={setDownloadOn}
        />

        <DeckStrip
          boards={boards}
          index={index}
          onGo={(to) => go(to, { editStep: null })}
          activeStep={activeStep}
          stepsOf={(board) => slideOfBoard(slides, board)?.steps}
          transitionOf={(board) => slideOfBoard(slides, board)?.transition}
          onGoStep={(to, st) => go(to, { editStep: st })}
          thumb={(board) => {
            const of = slideOfBoard(slides, board);
            // A slide's picture is keyed on its file's version: a picture of the empty board is never kept.
            if (of === null || of.blank) return null;
            return thumbPath(machine, id, board, `${of.version}.${edits}`, true, saving);
          }}
          making={(board) => busy && slideOfBoard(slides, board)?.blank === true}
          pending={busy && total === 0 ? DECK_PENDING_THUMBS : 0}
          onAdd={stage?.ask ? () => ask(t('next.deck.strip.addAsk', { n })) : undefined}
          onDelete={
            mayEdit
              ? (board) => {
                  void changeSitePages(machine, id, { action: 'remove', page: board.path })
                    .then(() => props.onStale?.())
                    .catch((failure: Error) =>
                      toast(t('next.deck.strip.deleteFailed'), {
                        tone: 'error',
                        description: failure.message,
                      }),
                    );
                }
              : undefined
          }
          onReorder={
            mayEdit
              ? (fromIndex, toIndex) => {
                  const nextOrder = [...boards];
                  const [moved] = nextOrder.splice(fromIndex, 1);
                  if (!moved) return;
                  nextOrder.splice(toIndex, 0, moved);
                  void changeSitePages(machine, id, {
                    action: 'reorder',
                    pages: nextOrder.map((b) => b.path),
                  })
                    .then(() => {
                      go(toIndex);
                      props.onStale?.();
                    })
                    .catch((failure: Error) =>
                      toast(t('next.deck.strip.reorderFailed'), {
                        tone: 'error',
                        description: failure.message,
                      }),
                    );
                }
              : undefined
          }
          layouts={kitLayouts}
          onLayout={(l) =>
            addDeckSlide(machine, id, l.address).catch((failure: Error) =>
              toast(t('next.deck.strip.addFailed'), { tone: 'error', description: failure.message }),
            )
          }
        />

        <DeckStage
          src={stageSrc}
          w={w}
          h={h}
          n={n}
          hold={hold}
          frameRef={frameRef}
          transition={slideTransition}
          dir={navDir}
          ahead={aheadSrcs}
          warm={warmAhead}
          onAhead={tellAhead}
          onAway={tellAway}
          onReady={(ready) => onBoard({ k: 'ready', ...ready })}
          onLoad={tellMode}
          painted={painted}
          error={props.slotError}
          onReload={props.onReload}
          overlay={
            <>
              {props.kitLink && kitNode && hold === null && !phone && !picking && (
                <KitOrigin
                  key={kitNode}
                  link={props.kitLink}
                  node={kitNode}
                  shotUrl={(path) =>
                    kitFileUrl(
                      machine,
                      props.kitLink?.kit ?? '',
                      props.kitLink?.version || props.kitLink?.latest || '',
                      path,
                    )
                  }
                  onOpen={(node) => {
                    const link = props.kitLink;
                    if (!link) return;
                    goTo({
                      kind: ROUTE.kit,
                      id: link.kit,
                      theme: link.theme,
                      node,
                      ...(link.version ? { version: link.version } : {}),
                    });
                  }}
                />
              )}
              {commentable && hold === null && threads && src !== null && (
                <CommentsLayer frame={frameRef} origin={frameOrigin(src)} />
              )}
              {commentable && hold === null && !threads && (
                <DeckCommentLayer
                  artifact={id}
                  slideIndex={index}
                  comments={comments}
                  hit={hit}
                  boardPick={bridged}
                  phone={phone}
                  onAdded={() => {
                    if (edit) openPanel(DECK_TAB.comments);
                  }}
                />
              )}
              {edit && !picking && hold === null && (
                <DeckOverlay
                  hover={hover}
                  drag={drag}
                  w={w}
                  h={h}
                  onDrag={(d) => {
                    setGrip(true);
                    setDrag(d);
                    post({ type: 'tk:deck-move', tpl: d.tpl, x: d.x, y: d.y });
                  }}
                  onDrop={(d) => {
                    setGrip(false);
                    setDrag(null);
                    setHover(null);
                    patch(movePatch(d));
                  }}
                  onHot={(on) => {
                    hot.current = on;
                    if (!on && lostHover.current && drag === null) setHover(null);
                  }}
                  onReset={(at) => {
                    post({ type: 'tk:deck-move', tpl: at.tpl, x: 0, y: 0 });
                    setHover(null);
                    patch({ op: 'reset', tpl: at.tpl, was: at.was });
                  }}
                />
              )}
              {edit && sel && !picking && drag === null && !phone && (
                <DeckToolbar
                  image={imageHost}
                  sel={sel}
                  look={look}
                  onStyle={styleBlock}
                  onShorter={shorter}
                  askLabel={embed ? t('next.deck.toolbar.toChat') : t('next.deck.toolbar.ask')}
                  onAsk={askAgent}
                  onHold={() => {
                    heldAt.current = Date.now();
                  }}
                />
              )}
            </>
          }
          below={
            <>
              {(edit || screen === DECK_SCREEN.link) && total > 0 && (
                <DeckPager
                  n={n}
                  total={total}
                  canPrev={n > 1 || (activeStep !== null && activeStep > 0)}
                  canNext={n < total || (activeStep !== null && activeStep < slideSteps)}
                  onPrev={() => step(-1)}
                  onNext={() => step(1)}
                  step={
                    slideSteps > 0
                      ? {
                          current: activeStep,
                          total: slideSteps,
                          editable: edit,
                          onChange: setStepTo,
                        }
                      : undefined
                  }
                  notes={edit ? { on: subsOn, onToggle: () => setSubsOn(!subsOn) } : undefined}
                />
              )}
              {edit && subsOn && drawn && (
                <DeckNotesLine
                  slide={slide}
                  n={n}
                  phone={phone}
                  dictation={dictation}
                  onSave={saveNotes}
                  onAll={() => openPanel(DECK_TAB.notes)}
                  onSheet={() => {
                    setSel(null);
                    setSheet(DECK_SHEET.notes);
                  }}
                />
              )}
              {edit && deck === null && deckError !== null && (
                <div className="hx-deck-subs__failed" role="alert">
                  {t('next.deck.stage.deckFailed')}
                  <small>{deckError}</small>
                </div>
              )}
            </>
          }
        />
      </div>

      {screen === DECK_SCREEN.link && lfull && (
        <DeckFullscreen
          boards={boards}
          index={index}
          total={total}
          step={playStep}
          steps={slideSteps}
          thumb={(board) => {
            const of = slideOfBoard(slides, board);
            if (of === null || of.blank) return null;
            return thumbPath(machine, id, board, `${of.version}.${edits}`, true, saving);
          }}
          onGo={go}
          onStep={step}
          onExit={exitFull}
        />
      )}

      {screen === DECK_SCREEN.show && (
        <DeckShow
          host={host}
          minutes={deck?.settings.minutes ?? 0}
          onExit={toEditor}
          onRecord={() => onKey(DECK_KEY.rec)}
        />
      )}
      {screen === DECK_SCREEN.rec && (
        <DeckRec
          host={host}
          machine={machine}
          artifact={id}
          onFinished={(made) => {
            setRec(made);
            setPaused(false);
            setScreen(DECK_SCREEN.done);
          }}
          onExit={() => {
            setPaused(false);
            toEditor();
          }}
          onPaused={setPaused}
        />
      )}
      {screen === DECK_SCREEN.done && rec && (
        <DeckDone
          machine={machine}
          artifact={id}
          recId={rec.summary.id}
          initial={rec}
          slides={deck?.slides ?? []}
          frameSrc={props.frameSrc}
          onClose={toEditor}
          onMontage={() => setScreen(DECK_SCREEN.cut)}
          onDownload={(recId) => {
            runExport('mp4', recId);
            toEditor();
          }}
        />
      )}
      {screen === DECK_SCREEN.cut && rec && (
        <DeckCut
          machine={machine}
          artifact={id}
          recId={rec.summary.id}
          initial={rec}
          slides={deck?.slides ?? []}
          frameSrc={props.frameSrc}
        />
      )}

      {shownPop.value === POP.style && (
        <DeckStyle
          machine={machine}
          state={shownPop.state}
          settings={deck?.settings ?? null}
          onSettings={saveSettings}
          layout={slide ? (layouts[slide.id] ?? null) : null}
          onLayout={pickLayout}
        />
      )}
      {shownPop.value === POP.share && (
        <DeckShare
          machine={machine}
          project={id}
          title={title}
          closing={shownPop.state === PRESENCE.closing}
          onAsGuest={(flags) => {
            setPop(null);
            setLmode(flags.opens === DECK_OPENS.video ? DECK_OPENS.video : DECK_OPENS.slides);
            setLfull(flags.opens === DECK_OPENS.full);
            setScreen(DECK_SCREEN.link);
          }}
        />
      )}
      {shownPop.value === POP.menu && (
        <DeckMenu
          state={shownPop.state}
          edit={edit}
          onDownload={() => {
            setPop(null);
            setDownloadOn(true);
          }}
          onGuest={() => {
            setPop(null);
            setLmode(DECK_OPENS.slides);
            setScreen(DECK_SCREEN.link);
          }}
          onPanel={() => {
            setPop(null);
            chatPlace.togglePanel();
          }}
          onStyle={() => setPop(POP.style)}
          onShare={
            onShare &&
            (() => {
              setPop(null);
              onShare();
            })
          }
        />
      )}

      {mdock && (
        <DeckMdock
          onAsk={phoneChat ? phoneChat.onOpen : askAgent}
          onComments={() => openPanel(DECK_TAB.comments)}
          count={threads ? threads.threads.filter((th) => !th.root.resolved).length : comments.open}
        />
      )}

      {phone && edit && shownSheet.value === DECK_SHEET.edit && sel && (
        <EditSheet
          image={imageHost}
          state={shownSheet.state}
          machine={machine}
          n={n}
          sel={sel}
          look={look}
          onStyle={styleBlock}
          onShorter={shorter}
          onDone={() => {
            post({ type: 'tk:deck-done' });
            setSheet(null);
            setSel(null);
          }}
          onAsk={
            stage?.ask
              ? (words) => {
                  if (ctx) stage.context?.(deckChatContext(ctx));
                  ask(words);
                }
              : undefined
          }
        />
      )}
      <NotesSheet
        machine={machine}
        artifact={id}
        slide={slide}
        slideIndex={index}
        open={phone && edit && sheet === DECK_SHEET.notes}
        onClose={() => setSheet(null)}
        dict={dict}
        ask={stage?.ask}
      />

      {slide && (
        <ImageActions
          machine={machine}
          artifact={id}
          address={slide.id}
          open={imageOpen}
          write={(change) => write(change, slide.id)}
          onClose={() => setImageOpen(null)}
        />
      )}

      <div className="hx-site__ghost" aria-hidden="true">
        <span className="hx-site__ghost-label" />
      </div>

      <DeckToast />
    </div>
  );
};

export default DeckView;
