// Designly over the machine's library: loads it with the design systems, asks again while a card is drawing (a
// conversation in its folder works), starts a new project from a brief and waits for the runtime before the field
// clears, then opens the project with its chat, where the agent is already at work. A pin waits for the machine too.
import { useDataSaver } from '@/next/core/net/data-saver';
import { useTourFill } from '@/next/features/tour/use-tour-fill';
import { uploadSrc } from '@/next/commands/uploads';
import { AttachmentSrc } from '@/next/ui/attachment-thumb';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import DesignlyHome, {
  DESIGN_KIND,
  type IDesignCard,
  type IDesignStart,
  type TDesignKind,
} from '@/next/features/designly/designly-home';
import {
  createDesign,
  fetchLibrary,
  fetchStoreLibrary,
  fetchSystems,
  lastLibraryView,
  LIBRARY_FROM,
  readLibrary,
  storeBoardHref,
  pinDesign,
  restoreDemoDesigns,
  thumbPath,
  type IDesign,
  type IDesignSystem,
} from '@/next/features/designly/api';
import { useLibraryOrganizer } from '@/next/bindings/use-library-organizer';
import type { ILibraryLayout } from '@/next/features/designly/api';
import { primeHome } from '@/next/features/designly/home';
import { useHomeVitals } from '@/next/features/designly/web-vitals';
import { useLinkRestored } from '@/next/stores/connection';
import { useConversationList } from '@/next/stores/conversations';
import { bindDesignConv } from '@/next/bindings/design-conv';
import { designKey } from '@/next/features/designly/design-conv';
import { LIBRARY_SAFETY_MS, watchLibrary } from '@/next/features/designly/library-watch';
import { onLibraryView } from '@/next/stores/library-views';
import type { Conversation, MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';
import { toast } from '@/next/ui/toast';
import { fetchKitCards, kitCover, shelfCards, type IKitCard } from '@/next/features/designly/kit/kit-api';
import { useStartChoice } from '@/next/bindings/use-start-choice';
import { rememberChoice } from '@/next/features/composer/start-choice';
import type { IModelPickerProps } from '@/next/features/composer/model-picker';
import { useVoice } from '@/next/bindings/use-voice';
import { useAgentLimits } from '@/next/bindings/use-limits';
import { limitsOwnerOf } from '@/next/features/limits/model';
import { limitsOf } from '@/next/stores/machines';
import { useUploads } from '@/next/bindings/use-uploads';
import { clearDraft, DESIGN_START_DRAFT, setDraftText, useDraft } from '@/next/stores/drafts';
import {
  createKindDocument,
  loadKindDocs,
  loadKinds,
  type IAppKind,
  type IKindDoc,
} from '@/next/features/app-catalog/api';
import { HUB_MACHINE } from '@/next/core/net/machine';
import { t } from '@/next/i18n';

/** How often the library is asked again while an agent draws. */
const DRAWING_POLL_MS = 5000;
const TITLE_MAX = 42;

/** A conversation of the project is starting or in a turn. */
const isDrawing = (design: IDesign, working: ReadonlySet<string>) =>
  design.convs.some((id) => working.has(id));

const workingOf = (list: Conversation[] | null) =>
  new Set((list ?? []).filter((c) => c.state.k === 'starting' || c.state.k === 'working').map((c) => c.id));

/** Only the owner deletes a project; a runtime that restricts nobody names no role, and then the owner is who made it. */
const DELETERS: ReadonlySet<string> = new Set(['owner']);

const BRIEF_FILLER =
  /^(?:добрый\s+день|добрый\s+вечер|доброе\s+утро|нам\s+надо|нам\s+нужно|мне\s+надо|мне\s+нужно|а\s+ещё|а\s+еще|помоги\s+пожалуйста|сделай\s+пожалуйста|привет|здравствуйте|здравствуй|хай|слушай|смотри|короче|плиз|пожалуйста|можешь|помоги|надо|нужно|хочу|давай|сделай|сделать|нарисуй|нарисовать|создай|создать|собери|собрать|набросай|набросать|подготовь|подготовить|мне|нам|просто|быстро|быстренько|тут|ещё|еще|could\s+you|would\s+you|can\s+you|help\s+me|make\s+me|i\s+need|i\s+want|we\s+need|let'?s|hello|hey|hi|please|make|create|build|design|draw|generate|prepare|a|an|the)(?:[\s,.:;!?—–-]+|$)/i;

const titleOf = (brief: string) => {
  let s = (brief.split(/\r?\n/)[0] ?? '').replace(/\s+/g, ' ').trim();
  for (let i = 0; i < 8; i++) {
    const trimmed = s.replace(/^[\s,.:;!?—–\-/]+/, '');
    const m = BRIEF_FILLER.exec(trimmed);
    if (!m) {
      s = trimmed;
      break;
    }
    const rest = trimmed.slice(m[0].length).replace(/^[\s,.:;!?—–\-/]+/, '');
    if (!rest) {
      s = trimmed;
      break;
    }
    s = rest;
  }
  s = s.replace(/[\s.,:;!?…—–-]+$/, '');
  if (s.length > TITLE_MAX) {
    const cut = s.slice(0, TITLE_MAX);
    const space = cut.lastIndexOf(' ');
    s = (space > TITLE_MAX / 3 ? cut.slice(0, space) : cut).replace(/[\s.,:;!?…—–-]+$/, '');
  }
  if (!s) return brief.slice(0, TITLE_MAX).trim();
  return s[0].toUpperCase() + s.slice(1);
};

const cardOf = (
  m: MachineId,
  design: IDesign,
  working: ReadonlySet<string>,
  layout: ILibraryLayout,
  saving: boolean,
): IDesignCard => {
  const board = design.boards[0];
  return {
    id: design.id,
    title: design.title,
    boards: design.boards.length,
    updatedAt: design.updatedAt,
    image: board ? thumbPath(m, design.id, board.path, design.updatedAt, false, saving) : null,
    kind: design.kind,
    pinned: design.pinned,
    drawing: isDrawing(design, working),
    owner: design.owner ?? null,
    role: design.role,
    accessSource: design.accessSource,
    accessUntil: design.accessUntil,
    ...(design.cardKey ? { cardKey: design.cardKey } : {}),
    canDelete: design.role === undefined ? design.owner?.me === true : DELETERS.has(design.role),
    folder: layout.placed[design.id] ?? null,
    system: layout.systems[design.id] ?? null,
    ...(design.appKind ? { appLabel: design.appKind.title } : {}),
    ...(design.check && design.check.finishedAt !== null && design.check.broken > 0
      ? { broken: design.check.broken }
      : {}),
    ...(design.release?.upgrade && !design.release.pinned ? { upgrade: design.release.upgrade } : {}),
  };
};

/** A document of an app's type as a card: no picture, no boards; the type's name stands where a design shows its kind. */
const appDocCard = (doc: IKindDoc): IDesignCard => ({
  id: doc.document,
  title: doc.title,
  boards: 0,
  updatedAt: doc.updatedAt,
  image: null,
  kind: 'site',
  pinned: false,
  drawing: false,
  owner: null,
  canDelete: false,
  appKind: doc.kindTitle,
});

const useNow = (ms: number) => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), ms);
    return () => clearInterval(timer);
  }, [ms]);
  return now;
};

/** The machine's library as the cards show it: read on open and again when the link returns, kept while an agent draws. */
const useDesignLibrary = (machine: MachineId, withAppDocs = false) => {
  // The last library shown for this machine is on screen at once; it is read anew behind it.
  const [designs, setDesigns] = useState<IDesign[] | null>(() => lastLibraryView(machine)?.designs ?? null);
  // The hub's copy is on screen (the machine did not answer): its shelves; null while the cards are the machine's.
  const [storeCopy, setStoreCopy] = useState<ILibraryLayout | null>(() => {
    const view = lastLibraryView(machine);
    return view?.from === LIBRARY_FROM.store ? view.layout : null;
  });
  // The documents of the types apps add; an older runtime, or none, lists none (they are an addition, not the library).
  const [appDocs, setAppDocs] = useState<IKindDoc[]>([]);
  const [error, setError] = useState<string | null>(null);
  const convs = useConversationList(machine);
  const [attempt, setAttempt] = useState(0);
  const now = useNow(60_000);
  const loaded = useRef(lastLibraryView(machine) !== null);
  // The library on screen stays when the link goes; when it returns the library is read again, quietly.
  const restored = useLinkRestored(machine);

  const load = useCallback(
    (signal?: AbortSignal) => {
      // The home's parts in one answer of the machine; each reader below takes its own from it.
      if (machine !== HUB_MACHINE) primeHome(machine);
      // The machine's library when it answers in time, else the hub's copy from its store until it does.
      return readLibrary(
        machine,
        {
          machine: () =>
            machine === HUB_MACHINE ? Promise.reject(new Error('no machine')) : fetchLibrary(machine, signal),
          store: () => fetchStoreLibrary(machine, signal),
        },
        (view) => {
          if (signal?.aborted) return;
          loaded.current = true;
          setDesigns(view.designs);
          setStoreCopy(view.from === LIBRARY_FROM.store ? view.layout : null);
          setError(null);
        },
      ).then(
        async () => {
          const docs =
            withAppDocs && machine !== HUB_MACHINE ? await loadKindDocs(machine).catch(() => []) : null;
          if (signal?.aborted) return;
          if (docs) setAppDocs(docs);
        },
        (failure: Error) => {
          if (signal?.aborted) return;
          // A failed refresh keeps the cards on screen; only the first load turns into the error.
          if (!loaded.current) setError(failure.message);
        },
      );
    },
    [machine, withAppDocs],
  );

  // The library an earlier page kept comes back from IndexedDB a moment after the first frame: it is drawn
  // while nothing better is on screen, and read anew behind.
  useEffect(
    () =>
      onLibraryView((m, view, restored) => {
        if (!restored || m !== machine || loaded.current) return;
        setDesigns(view.designs as IDesign[]);
      }),
    [machine],
  );

  useEffect(() => {
    const abort = new AbortController();
    void load(abort.signal);
    return () => abort.abort();
  }, [load, attempt, restored]);

  const working = useMemo(() => workingOf(convs), [convs]);

  const drawing = designs?.some((d) => isDrawing(d, working)) ?? false;
  useEffect(() => {
    // A new grant can arrive while an empty library is open. Only active drawing needs the fast fallback.
    return watchLibrary(machine, load, drawing ? DRAWING_POLL_MS : LIBRARY_SAFETY_MS);
  }, [drawing, load, machine]);

  const forget = useCallback((ids: string[]) => {
    const gone = new Set(ids);
    setDesigns((list) => list?.filter((d) => !gone.has(d.id)) ?? null);
  }, []);
  const reload = useCallback(() => load(), [load]);
  const { layout, organizer, readLayout } = useLibraryOrganizer(machine, reload, forget, storeCopy);

  const saving = useDataSaver();
  const cards = useMemo(() => {
    if (designs === null) return null;
    return [
      ...designs.map((design) => cardOf(machine, design, working, layout, saving)),
      ...appDocs.map(appDocCard),
    ];
  }, [designs, appDocs, machine, working, layout, saving]);
  useHomeVitals(cards !== null);
  const appDocIds = useMemo(() => new Set(appDocs.map((d) => d.document)), [appDocs]);

  const onPin = async (id: string, pinned: boolean) => {
    try {
      await pinDesign(machine, id, pinned);
    } catch (failure) {
      toast(t('next.designly.pinFailed'), { tone: 'error', description: (failure as Error).message });
      throw failure;
    }
    setDesigns((list) => list?.map((d) => (d.id === id ? { ...d, pinned } : d)) ?? null);
  };

  const onDelete = (id: string) => organizer.onDeleteMany([id]);

  const onRestoreDemo = async () => {
    try {
      await restoreDemoDesigns(machine);
    } catch (failure) {
      toast(t('next.designly.restoreDemoFailed'), { tone: 'error', description: (failure as Error).message });
      throw failure;
    }
    // The copies lie in the person's «Демо» folder: the library and the layout are read again.
    await Promise.all([load(), readLayout()]);
  };

  const onRetry = () => {
    loaded.current = false;
    setDesigns(null);
    setError(null);
    setAttempt((n) => n + 1);
  };

  // On the hub's copy a project opens read-only from the store: its first board, in a tab of its own.
  const openCopy = (id: string, card?: string): boolean => {
    const project = designs?.find((d) => d.id === id && d.cardKey === card);
    // A recorded Hub project opens in Sinopia, where the normal reader selects its live or stored copy.
    if (storeCopy === null || project?.accessSource) return false;
    const board = project?.boards[0];
    if (!board) {
      toast(t('next.designly.copyNoBoards'), { tone: 'error' });
      return true;
    }
    window.open(storeBoardHref(id, board.path, '', card), '_blank', 'noopener');
    return true;
  };
  const notice = storeCopy !== null ? t('next.designly.storeCopy') : null;

  return {
    cards,
    error,
    now,
    load,
    onPin,
    onDelete,
    onRestoreDemo,
    onRetry,
    appDocIds,
    organizer,
    notice,
    openCopy,
  };
};

interface IDesignlyLibraryProps {
  machine: MachineId;
  onOpen: (id: string, card?: string) => void;
}

/** The library alone, for the right pane: its chat is the field that starts a design, so there is none here. */
export const DesignlyLibrary = ({ machine, onOpen }: IDesignlyLibraryProps) => {
  // The documents of the types apps add are listed here as in the whole library; opening one is the pane's to tell.
  const { cards, error, now, load, onPin, onDelete, onRestoreDemo, onRetry, organizer, notice, openCopy } =
    useDesignLibrary(machine, true);
  return (
    <DesignlyHome
      cards={cards}
      error={error}
      now={now}
      onPin={onPin}
      onDelete={onDelete}
      organizer={organizer}
      onRestoreDemo={onRestoreDemo}
      onOpen={(id, card) => {
        if (!openCopy(id, card)) onOpen(id, card);
      }}
      onRetry={onRetry}
      notice={notice}
      pack={{ machine, onImported: () => void load() }}
      compose={null}
    />
  );
};

export interface IDesignlyViewProps {
  machine: MachineId;
  /** The machines a design can be made on, for a person with several; picking one makes it the open machine. */
  machines?: IModelPickerProps['machine'];
  /** The kind the field opens on; an address of its own can ask for one. */
  initialKind?: TDesignKind;
}

/** The draft of the start's field, one for every kind: the brief and its uploaded files survive a reload. */
const START_DRAFT = DESIGN_START_DRAFT;
const setBrief = (value: string) => setDraftText(START_DRAFT, value);

const DesignlyView = ({ machine, machines = null, initialKind }: IDesignlyViewProps) => {
  const {
    cards,
    error,
    now,
    load,
    onPin,
    onDelete,
    onRestoreDemo,
    onRetry,
    appDocIds,
    organizer,
    notice,
    openCopy,
  } = useDesignLibrary(machine, true);
  const [systems, setSystems] = useState<IDesignSystem[] | null>(null);
  const [kitsAdded, setKitsAdded] = useState(0);
  const restored = useLinkRestored(machine);

  // The systems are only an offer: without them the field has no chip, nothing else changes.
  useEffect(() => {
    const abort = new AbortController();
    fetchSystems(machine, abort.signal).then(setSystems, () => {
      // Without a list the field simply has no chip; a returning link asks again.
      if (!abort.signal.aborted) setSystems((have) => have ?? []);
    });
    return () => abort.abort();
  }, [machine, restored, kitsAdded]);

  // The installed kits for the folder «UI-киты»; a failed read leaves the folder empty.
  const [kitCards, setKitCards] = useState<IKitCard[] | null>(null);
  useEffect(() => {
    const abort = new AbortController();
    fetchKitCards(machine, abort.signal).then(setKitCards, () => {
      if (!abort.signal.aborted) setKitCards([]);
    });
    return () => abort.abort();
  }, [machine, restored, kitsAdded]);

  // The agent that draws starts the way a new chat does: the person's pick, else the CLI settings file's model and
  // effort, else the last pick. Backend profiles follow the same selection and launch path.
  const { choice, agents, onPick } = useStartChoice(machine);

  const draft = useDraft(START_DRAFT);
  const brief = draft?.text ?? '';
  const uploads = useUploads(machine, START_DRAFT, draft?.attachments ?? []);
  const voice = useVoice(machine, brief, setBrief);
  useTourFill(brief, setBrief);
  const limits = useAgentLimits(machine, limitsOwnerOf(choice), choice?.model);

  // The document types installed apps add are only an offer: an older runtime, or none installed, shows no tile.
  const [appKinds, setAppKinds] = useState<IAppKind[] | null>(null);
  useEffect(() => {
    let live = true;
    loadKinds(machine).then(
      (kinds) => live && setAppKinds(kinds),
      () => live && setAppKinds(null),
    );
    return () => {
      live = false;
    };
  }, [machine, restored]);

  // «3D scene»: the dialog that picks a blender-lab project of the machine.

  const onAppKind = async (kind: IAppKind, name: string) => {
    const title = name ? titleOf(name) : kind.title;
    let created: { document: string };
    try {
      created = await createKindDocument(machine, kind.id, title);
    } catch (failure) {
      toast(t('next.designly.createFailed'), { tone: 'error', description: (failure as Error).message });
      throw failure;
    }
    // The new document opens at once: in Sinopia's editor when its type is made of a site, else in the app's editor.
    goTo(
      kind.extends
        ? { kind: ROUTE.site, id: created.document, edit: true }
        : { kind: ROUTE.appDoc, id: created.document, edit: true },
    );
  };

  const srcOf = useCallback((item: { id: string }) => uploadSrc(machine, item), [machine]);

  const onCreate = async ({ brief, kind, designSystem, deck, video, attachmentIds }: IDesignStart) => {
    const title = titleOf(brief);
    if (choice) rememberChoice(choice);
    let made: { id: string; conv: string };
    try {
      const created = await createDesign(machine, {
        title,
        brief,
        kind,
        provider: choice?.provider ?? 'claude',
        ...(choice?.profile ? { profile: choice.profile } : {}),
        model: choice?.model ?? null,
        effort: choice?.effort ?? null,
        ...(choice?.ultracode ? { ultracode: true } : {}),
        ...(choice?.fast ? { fast: true } : {}),
        ...(choice?.permission ? { permission: choice.permission } : {}),
        designSystem,
        ...(deck ? { deck } : {}),
        ...(video ? { video } : {}),
        ...(attachmentIds.length > 0 ? { attachmentIds } : {}),
      });
      made = created;
      // The chat that draws the new design is the one its page opens on.
      bindDesignConv(designKey(machine, created.id), { id: created.conv, fresh: true });
    } catch (failure) {
      toast(t('next.designly.createFailed'), { tone: 'error', description: (failure as Error).message });
      // A project whose chat did not start is in the library all the same: it is read again.
      void load();
      throw failure;
    }
    clearDraft(START_DRAFT);
    uploads.reset();
    // Every kind opens at once, with the chat that draws it beside the page. A 3D scene has no page until the agent
    // has built it (and its screen has no chat): its chat opens, and the agent opens the scene beside it.
    goTo(
      kind === DESIGN_KIND.scene3d
        ? { kind: ROUTE.chat, id: made.conv }
        : { kind: ROUTE.site, id: made.id, chat: made.conv, machine, edit: true },
    );
  };

  return (
    <AttachmentSrc.Provider value={srcOf}>
      <DesignlyHome
        cards={cards}
        error={error}
        now={now}
        onPin={onPin}
        onDelete={onDelete}
        organizer={organizer}
        onRestoreDemo={onRestoreDemo}
        onOpen={(id, card) => {
          if (!openCopy(id, card))
            goTo(
              appDocIds.has(id)
                ? { kind: ROUTE.appDoc, id }
                : { kind: ROUTE.site, id, ...(card ? { card } : {}) },
            );
        }}
        onRetry={onRetry}
        notice={notice}
        pack={{
          machine,
          onImported: () => {
            void load();
            setKitsAdded((n) => n + 1);
          },
        }}
        kits={{
          // The folder «UI-киты» is on the home before the kits are read: null draws its skeleton inside.
          cards: kitCards ? shelfCards(kitCards) : null,
          cover: (k) => kitCover(machine, { id: k.kit, version: k.version, cover: k.cover }),
          onOpen: (k) => goTo({ kind: ROUTE.kit, id: k.kit, ...(k.theme ? { theme: k.theme } : {}) }),
        }}
        compose={{
          machine,
          initialKind,
          systems,
          onKitAdded: () => setKitsAdded((n) => n + 1),
          onCreate,
          brief,
          onBrief: setBrief,
          uploads,
          picker: choice && {
            value: choice,
            agents,
            locked: false,
            mediaMachine: machine,
            onChange: onPick,
            machine: machines,
          },
          appKinds,
          onAppKind,
          voice: {
            recording: voice.recording,
            onMic: voice.onMic,
            onCancel: voice.onCancelRecording,
            onFinish: voice.onFinishRecording,
            recognized: voice.recognized,
            caret: voice.caret,
            dictated: voice.dictated,
          },
          limits,
          maxText: limitsOf(machine).maxText,
        }}
      />
    </AttachmentSrc.Provider>
  );
};

export default DesignlyView;
