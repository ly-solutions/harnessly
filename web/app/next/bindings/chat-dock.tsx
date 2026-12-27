// The dock over the bottom of the feed, on the stores: the connection strip, the open question, the limit notice,
// the queue and the composer. Every action goes through a command and ends in the UI (spec §12): the control is busy
// at once, the draft goes only once the machine has the message, a refusal says why.
import { continueMoveWithAgent } from '@/next/bindings/machine-move';
import { moveCodes, moveLine, moveStopped } from '@/next/features/settings/machine-move';
import { retryMove, useMachineMove } from '@/next/stores/machine-move';
import {
  clearQuotes,
  quoteLabel,
  quoteTitle,
  removeQuote,
  useQuotes,
  withQuotes,
  editQuote,
} from '@/next/stores/quotes';
import { showFeedNote, useFeedNoteChips } from '@/next/features/chat/selbar';
import type { INoteChipGroup } from '@/next/ui/notes/note-chips';
import { automationIntents, useAutomationIntent } from '@/next/stores/automation-intent';
import { automationOverhead, withAutomation } from '@/next/features/composer/automation-context';
import { useContextWindow } from '@/next/bindings/use-context-window';
import { useAgentLimits, useMachineLimits } from '@/next/bindings/use-limits';
import { useProviderAccounts } from '@/next/bindings/use-provider-accounts';
import { limitsOwnerOf } from '@/next/features/limits/model';
import { useLimitAlerts } from '@/next/features/limits/alerts';
import {
  Fragment,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  answerQuestion,
  cancelMessage,
  interrupt,
  moveQueued,
  promoteMessage,
  resumeQueue,
  retryMessage,
  sendMessage,
  setGoal,
  setModel,
  switchModelHere,
} from '@/next/commands';
import { deviceId } from '@/next/core/device';
import { openConnectProvider } from '@/next/bindings/connect-provider';
import { HOME, ROUTE, goTo } from '@/next/routes/routes';
import { UI_REQUEST, requestContinue, requestUi } from '@/next/stores/ui-requests';
import { useSlashSource } from '@/next/bindings/slash-source';
import { VoiceSlot } from '@/next/features/voice-live/voice-layer';
import type { IAppObject } from '@/next/features/voice-live/api';
import { applyAgyMode, type AgyMode } from '@/next/features/composer/agents';
import { appCommandsOf } from '@/next/features/composer/app-commands';
import { AppButtons, AppStarters, appButtonsOf, appStartersOf } from '@/next/features/composer/app-parts';
import type { ISlashActions } from '@/next/features/composer/slash-model';
import { failureText, settled } from '@/next/bindings/outcome';
import { isHanded } from '@/next/bindings/feed-items';
import { useMachineInstall } from '@/next/bindings/use-machine-install';
import { useUploads } from '@/next/bindings/use-uploads';
import { readGeneration } from '@/next/stores/kept-reads';
import { useCentral } from '@/next/stores/central';
import ConnectionBanner from '@/next/features/connection/banner';
import {
  chatAgent,
  pickerAgents,
  modelOf,
  supportedEffort,
  removedKeyOf,
  type IModelChoice,
  type IPickerAgent,
} from '@/next/features/composer/agents';
import type { IModelPickerProps } from '@/next/features/composer/model-picker';
import { beginChoice, rememberChoice } from '@/next/features/composer/start-choice';
import { type IComposerQuote, type TSendMode } from '@/next/features/composer/composer';
import type { IComposerProps } from '@/next/features/composer/composer';
import ScreenField from '@/next/features/composer/one-field';
import { renumberBlock, withAnnotations } from '@/next/features/designly/annotation';
import {
  CARRIED_PREFIX,
  clearCarriedNotes,
  dropCarriedNote,
  useCarriedNotes,
} from '@/next/stores/carried-notes';
import { formatNote, noteAttachments, noteChip } from '@/next/features/designly/site-notes';
import { notesHeard } from '@/next/features/designly/note-ear';
import { clearDesignNotes, patchDesignNotes, useDesignNotes } from '@/next/stores/design-notes';
import { putFileSelectionChip, useFileSelectionChip } from '@/next/stores/file-selection';
import {
  FILE_SELECTION_ID,
  fileSelectionQuote,
  formatFileSelection,
} from '@/next/features/pane/file-selection';
import { dismissFileSelection } from '@/next/features/pane/report-selection';
import DockBar from '@/next/features/composer/dock-bar';
import { refusalReason } from '@/next/features/chat/model-switch';
import GoalBar from '@/next/features/composer/goal-bar';
import DockStatus from '@/next/features/composer/dock-status';
import { useDockStatus } from '@/next/bindings/use-dock-status';
import Queue from '@/next/features/composer/queue';
import { inQueueOrder } from '@/next/features/composer/queue-order';
import type { ComposerMode, DockNotice, QueueRow } from '@/next/features/composer/types';
import { ChatTerminalContext } from '@/next/features/terminal/chat-terminal';
import QuestionCard, { type TCardSend } from '@/next/features/questions/question-card';
import type { AttachmentRef, ConvId, Conversation, MachineId, PromoteTo } from '@/next/protocol/v2';
import { reconnectNow, useConnection } from '@/next/stores/connection';
import {
  cardQuestion,
  openGates,
  useBackground,
  useFedClients,
  useGates,
  useQueue,
} from '@/next/stores/conversation';
import { useAgentState } from '@/next/stores/chat-state';
import { useConversationOn } from '@/next/stores/conversations';
import {
  addDraftRef,
  clearDraft,
  draftText,
  editDraftAnnotation,
  removeDraftAnnotation,
  removeDraftRef,
} from '@/next/stores/drafts';
import { annotationWords } from '@/next/features/pane/annotations';
import { refKey } from '@/next/features/chat/attached';
import { designThumb } from '@/next/features/composer/attach-sources';
import type { IPlusAttach } from '@/next/features/composer/plus-menu';
import type { IPlusApps } from '@/next/features/composer/apps-pane';
import { useInstalledApps } from '@/next/features/app-views/api';
import { ConsentAsks } from '@/next/features/app-consent/consent-ask';
import { ConnectorActions } from '@/next/bindings/connector-actions';
import { SettingsProposals } from '@/next/bindings/settings-proposals';
import { useChatApps } from '@/next/bindings/use-chat-apps';
import { REFS_MAX, type MessageRef } from '@/next/protocol/v2';
import { limitPlaceholder } from '@/next/features/chat/limit';
import { machineNow } from '@/next/core/clock';
import { useDraftParts, useDraftText } from '@/next/bindings/use-draft';
import { hintContext, hintView, reportChatPromptSent, useNextPrompt } from '@/next/bindings/next-prompt';
import { useFieldStash } from '@/next/bindings/use-stash';
import { agyBridgedOf, limitsOf, useMachine } from '@/next/stores/machines';
import { useVoice } from '@/next/bindings/use-voice';
import { useTakesMenu } from '@/next/bindings/use-takes';
import { usePendingMessages, waitsInQueue, type MessageView } from '@/next/stores/messages';
import { conversationsStore } from '@/next/stores/conversations';
import { useAll } from '@/next/core/store';
import { useWaitingAgents } from '@/next/bindings/waiting';
import { t } from '@/next/i18n';
import { bindLaunch } from '@/next/ui/flight';
import { toast } from '@/next/ui/toast';
import { useEnterSends } from '@/next/stores/me';
import { takeBackMessage } from '@/next/bindings/take-back';
import { useDelayed } from '@/next/ui/skeleton';
import { countRender } from '@/next/core/perf-journal';
import { nothingToSend } from '@/next/features/composer/nothing-to-send';
import { useLocalBrowserAhead, withLocalBrowser } from '@/next/lib/native/local-browser';
import { useLiveSessionAhead } from '@/next/features/chat/live-session-ahead';

const rowOf = (m: MessageView): QueueRow => ({
  clientId: m.clientId,
  text: m.text,
  attachments: m.attachments,
  refs: m.refs,
  state: m.state,
  steer: m.mode === 'steer',
  ahead: m.mode === 'now',
  handed: isHanded(m),
  cancelling: m.cancelling === true,
});

/**
 * «Right now» to a working agent is typed into its turn (steer): «now» only puts a message at the head of the line, and
 * it would wait for the turn to end all the same. To an agent that does not work, «now» is the next thing it gets.
 */
const straightTo = (working: boolean): PromoteTo => (working ? 'steer' : 'now');

/** What a host adds to the dock (a design's notes on its blocks): chips that go with the message, buttons on the bar. */
export interface IDockExtra {
  quotes: readonly IComposerQuote[];
  /** The host's annotations (a design's notes on its blocks): numbered chips of their own, like their pins. */
  notes?: INoteChipGroup;
  attachments?: readonly AttachmentRef[];
  onRemoveQuote: (id: string) => void;
  /** The message as it goes: the field's words with the host's own. */
  wrap: (text: string) => string;
  /** The wrap once the notes' voices are written down; null when none is awaited. */
  wrapLater?: () => Promise<(text: string) => string> | null;
  /** The message went: the host lets go of what it added. */
  onSent: () => void;
  tools?: ReactNode;
  /** The field's placeholder in place of the usual one (a deck's: what to change on the slide). */
  placeholder?: string;
  /** A line for the voice mode about what is open beside the chat (a design and its page). */
  voiceContext?: string;
  /** The file open beside the chat (a design's board): the voice's small edits go to it fast (quickEdit). */
  voiceEdit?: {
    file: string;
    selection: () => string;
    tpl?: () => number | null;
    /** An app's object open instead of a file (a board, a document; HRN-1469): the app changes it (quickEditApp). */
    app?: IAppObject;
  } | null;
}

interface IChatDockProps {
  conv: ConvId;
  /** The machine of the chat: known from the cached feed before the conversation's record has come. */
  machine: MachineId;
  extra?: IDockExtra | null;
  /** The other agents the picker hands the chat's context to (a new chat); null where it cannot. */
  handoff?: IModelPickerProps['handoff'];
}

/**
 * Why the chat's model cannot change: only an agent that has no such command. A model asked while the agent works or
 * is not started is not refused — the server holds it and applies it at the first moment it can.
 */
const keepText = (text: string) => text;

/** How long the machine is away before the bar over the field says so; a restart for an update passes unseen. */
export const OFF_NOTICE_MS = 120_000;

const modelBlocked = (agent: IPickerAgent): string | null =>
  agent.canSwitch ? null : t('next.picker.cantSwitch', { agent: agent.name });

/** The chat's field with its text: the one part of the dock that renders on a key. */
const DockField = ({ draftKey, ...props }: Omit<IComposerProps, 'value'> & { draftKey: ConvId }) => {
  const value = useDraftText(draftKey);
  return <ScreenField {...props} value={value} glideIn="chat" />;
};

/** What the dock reads of its chat's record (here and in useDockStatus): it draws again when one of them changed. */
const dockView = (c: Conversation) => [
  c.provider,
  c.model,
  c.pendingModel,
  c.modelLog?.at(-1),
  c.runsIn,
  c.queue.count,
  c.lastTurn === null,
  c.cwd,
  c.limited,
  c.goal,
  c.state.k,
  hintView(c),
];

const ChatDock = ({ conv, machine, extra = null, handoff = null }: IChatDockProps) => {
  countRender('dock');
  const enterSends = useEnterSends();
  const record = useConversationOn(conv, dockView);
  const promptContext = hintContext(record);
  const machineView = useMachine(machine);
  const automation = useAutomationIntent(conv);
  const intent = machineView?.machine.mine === false ? undefined : automation.intent;
  const accounts = useProviderAccounts({
    provider: record?.provider ?? null,
    profile: record?.model?.profile ?? null,
    machine,
  });
  const bridged = agyBridgedOf(machineView);
  useLocalBrowserAhead(machine);
  useLiveSessionAhead(machine, conv);
  const connection = useConnection(machine);
  const queue = useQueue(conv);
  const gates = useGates(conv);
  const pending = usePendingMessages(conv);
  const fed = useFedClients(conv);
  // the dock does not re-render on a key; the text is the field's (DockField) and read() at the send.
  const {
    empty: fieldEmpty,
    slash: slashed,
    files,
    refs,
    notes,
    setText: onChange,
    read,
    field,
  } = useDraftParts(conv);
  const uploads = useUploads(machine, conv, files, true);
  const stash = useFieldStash(conv);
  const quotes = useQuotes(conv);
  // The annotations of the feed's words: numbered chips of their own, the bar «Аннотирование · N» over the field.
  const feedChips = useFeedNoteChips(conv);
  const sendRef = useRef<(() => void) | null>(null);
  // The notes made on a design in the pane beside this chat ride in its field like quotes and go with the message.
  const designNotes = useDesignNotes(conv);
  // The notes made on a design in the pane: numbered like their pins; the words change in the chip's card.
  const designChips = useMemo(() => designNotes.map(noteChip), [designNotes]);
  const noteGroups = useMemo<INoteChipGroup[]>(
    () => [
      {
        key: 'feed',
        notes: feedChips,
        onEdit: (id, comment) => editQuote(conv, id, comment),
        onRemove: (id) => removeQuote(conv, id),
        onOpen: (id, missing) => showFeedNote(conv, id, missing),
      },
      {
        key: 'design',
        notes: designChips,
        onEdit: (id, comment) =>
          patchDesignNotes(conv, (have) =>
            have.map((n) => {
              if (n.id !== id) return n;
              n.ear?.write(comment);
              return { ...n, text: comment };
            }),
          ),
        onRemove: (id) => patchDesignNotes(conv, (have) => have.filter((n) => n.id !== id)),
      },
    ],
    [conv, feedChips, designChips],
  );
  const allGroups = useMemo(
    () => (extra?.notes ? [...noteGroups, extra.notes] : noteGroups),
    [noteGroups, extra],
  );
  const fileChip = useFileSelectionChip(conv);
  // The notes of a queued message taken back into the field: chips before the new ones, numbered first.
  const carried = useCarriedNotes(conv);
  const open = useMemo(() => openGates(gates), [gates]);
  const question = open.questions[0] ?? null;
  const [askedId, setAskedId] = useState<string | null>(null);
  if (question && question.id !== askedId) setAskedId(question.id);
  const asked = cardQuestion(gates, askedId);
  const terminal = useContext(ChatTerminalContext);
  // The words an answer took from the field: they leave it once the agent has them, and stay if it did not take them.
  const sentWords = useRef<{ id: string; text: string } | null>(null);
  const answeredId = asked?.state.k === 'answered' ? asked.id : null;
  useEffect(() => {
    const sent = sentWords.current;
    if (!sent || sent.id !== answeredId) return;
    sentWords.current = null;
    if (draftText(conv).trim() === sent.text) clearDraft(conv);
  }, [answeredId, conv]);
  // The answer typed for a question card: the text is read only while a card asks.
  const ownAnswer = useDraftText(question ? conv : null);
  const chatState = useAgentState(conv);
  const working = chatState?.k === 'working';
  const background = useBackground(conv);
  const waitingAgents = useWaitingAgents(conv);
  const activeSubchats = useAll(
    conversationsStore,
    (store) => {
      const titles: string[] = [];
      for (const c of store.values()) {
        if (c.machineId !== machine || c.parentId !== conv) continue;
        const k = c.state.k;
        if (k === 'working' || k === 'starting' || k === 'waiting-permission' || k === 'waiting-question') {
          titles.push(c.title || c.id);
        }
      }
      return titles;
    },
    (a, b) => a.length === b.length && a.every((v, i) => v === b[i]),
  );
  const stopped = chatState?.k === 'stopped' && chatState.resumable;
  let mode: ComposerMode = 'idle';
  if (question) mode = 'answer';
  else if (working) mode = 'working';
  else if (stopped) mode = 'stopped';
  const maxText = limitsOf(machine).maxText;
  // A chat of a vendor whose key was removed cannot run: the bar says so and the field waits.
  const goneVendor = record
    ? removedKeyOf(machineView?.machine.agents ?? [], record.provider, record.model?.profile)
    : null;
  // the machine is off and the chat is the cluster's copy. The field stays usable: a message waits
  // in the outbox (kept through F5) and goes when the machine is back, a dictation is kept in the browser. A restart
  // for an update takes about a minute, so the bar says so only once the machine has been away for a while.
  const central = useCentral();
  const machineOff = central.enabled && central.off.has(machine) && connection?.k !== 'live';
  const longOff = useDelayed(machineOff, OFF_NOTICE_MS);
  const machineName = machineView?.machine.name ?? central.names.get(machine) ?? machine;
  const keyNotice = useMemo<DockNotice | null>(
    () =>
      longOff
        ? { kind: 'off', machine: machineName }
        : goneVendor === null
          ? null
          : {
              kind: 'key',
              vendor: goneVendor,
              onOpen: () => goTo({ kind: ROUTE.settings, section: 'models' }),
              onContinue: handoff ? () => requestContinue(conv) : null,
            },
    [longOff, machineName, goneVendor, handoff, conv],
  );

  // the move of the machine's data into the hub stopped on errors: the bar says so with «Повторить» and
  // «Продолжить с агентом» (a chat on that machine with the brief).
  const move = useMachineMove(machine, !machineOff);
  const moveNotice = useMemo<DockNotice | null>(() => {
    if (!move || !moveStopped(move)) return null;
    return {
      kind: 'move',
      line: moveLine(move, machineName) ?? '',
      codes: moveCodes(move),
      onRetry: async () => {
        if (!(await retryMove(machine))) throw new Error('the machine did not take the retry');
      },
      onAgent: () => continueMoveWithAgent(machine, machineName, move),
    };
  }, [move, machine, machineName]);

  // Held on the usage limit: the queue waits for the reset by itself, so it is not a pause to resume. The card in the
  // feed is the control; here the field and the rows only say what a message written now waits for.
  const limitHold = record?.limited ?? null;
  const heldOnLimit = limitHold !== null || queue?.paused?.reason === 'limited';
  const hint = goneVendor
    ? t('next.dockBar.keyGone', { vendor: goneVendor })
    : heldOnLimit
      ? limitPlaceholder(limitHold ?? { resetsAt: null }, machineNow(machine))
      : undefined;

  const agentState = chatState?.k;
  // The rows stand in the order of the machine's line; a runtime that cannot put them in another order has no grips.
  const line = queue?.items;
  const rows = useMemo(
    () =>
      inQueueOrder(
        pending.filter((m) => waitsInQueue(m, agentState) && !fed.has(m.clientId)).map(rowOf),
        line,
      ),
    [pending, agentState, fed, line],
  );
  const canMove = machineView?.features.includes('queue-move') ?? false;

  const {
    notice: voiceNotice,
    insert,
    isOn: _on,
    onceSaid,
    ...voice
  } = useVoice(machine, '', onChange, read, conv);
  const suggestion = useNextPrompt(
    record,
    fieldEmpty &&
      !intent &&
      !voice.recording &&
      !fileChip &&
      !working &&
      !heldOnLimit &&
      !goneVendor &&
      !files.length &&
      !refs.length &&
      !notes.length &&
      !quotes.length &&
      !carried.length &&
      !allGroups.some((group) => group.notes.length) &&
      !extra?.attachments?.length &&
      !pending.length &&
      !open.questions.length &&
      !open.permissions.length &&
      !line?.length,
    !machineOff &&
      connection?.k === 'live' &&
      !!machineView &&
      machineView.machine.mine !== false &&
      record?.machineId === machine,
  );
  const takes = useTakesMenu(insert);
  const provider = record?.provider ?? null;
  const { install } = useMachineInstall(machine);
  const antigravity = provider === 'antigravity';
  const window = useContextWindow(machine, conv, working, antigravity);
  // The usage meter of whoever the chat spends: the agent's own account, or the vendor's profile it runs on.
  const limits = useAgentLimits(
    machine,
    limitsOwnerOf(record ? { provider: record.provider, profile: record.model?.profile } : null),
    record?.model?.id,
  );
  const allLimits = useMachineLimits(machine);
  // A limit running out is told at the top as it reaches each step.
  useLimitAlerts(limits);
  const compacting = chatState?.k === 'working' && chatState.compacting;
  const idle = chatState?.k === 'idle' || chatState?.k === 'ready';
  const compact = useMemo(
    () =>
      idle && !antigravity
        ? () =>
            sendMessage(machine, { conversationId: conv, text: '/compact', attachments: [], mode: 'queue' })
        : undefined,
    [idle, antigravity, machine, conv],
  );

  // What «/» can do on this screen beyond typing: the goal dialog (Claude's /goal), a new chat, the earlier sessions.
  const slashActions = useMemo<ISlashActions>(
    () => ({
      newChat: () => goTo(HOME),
      resume: () => requestUi(UI_REQUEST.resume),
      goal: provider === 'claude' ? () => requestUi(UI_REQUEST.goal) : undefined,
      compact,
    }),
    [provider, compact],
  );
  const onChat = useCallback((ref: MessageRef) => addDraftRef(conv, ref, REFS_MAX), [conv]);

  // The apps on in this chat: «+» → «Приложение» turns them on and off (no row over the field). The installed list is
  // read only once the chat has an app (the «+» pane reads it when it opens).
  const chatApps = useChatApps(machine, conv);
  // A command of an app turns it on (see onSubmit): the list is read once the field starts with one.
  const installedApps = useInstalledApps(
    machine,
    0,
    chatApps.on.length > 0 || (provider === 'claude' && slashed),
  ).list;
  // The commands of the apps on in the chat join the «/» palette.
  const appCommands = useMemo(
    () => appCommandsOf(installedApps?.apps ?? [], chatApps.on),
    [installedApps, chatApps.on],
  );
  // What the apps on in the chat put at its field: their buttons, and the lines an empty chat offers.
  const appButtons = useMemo(
    () => appButtonsOf(installedApps?.apps ?? [], chatApps.on),
    [installedApps, chatApps.on],
  );
  const empty = record !== undefined && record.lastTurn === null && record.queue.count === 0;
  const starters = useMemo(
    () => (empty ? appStartersOf(installedApps?.apps ?? [], chatApps.on) : []),
    [empty, installedApps, chatApps.on],
  );
  const intoField = useCallback(
    (words: string) => {
      onChange(words);
      requestAnimationFrame(() => {
        const el = field.current;
        if (!el) return;
        el.focus({ preventScroll: true });
        el.setSelectionRange(words.length, words.length);
      });
    },
    [onChange, field],
  );
  const slash = useSlashSource({
    machine,
    conv,
    provider,
    cwd: record?.cwd ?? null,
    actions: slashActions,
    appCommands,
    onChat,
    appMentions: (installedApps?.apps ?? []).some((a) => a.mentions && chatApps.on.includes(a.id)),
  });
  const cardSend = useRef<(() => TCardSend) | null>(null);
  // The marks sent from the pane's browser: chips in the field, in words after the text once the message goes.
  const withMarks = useCallback(
    (words: string): string => {
      if (notes.length === 0) return words;
      const marks = annotationWords(notes, (from) => from, {
        annotation: t('next.pane.annot.words.annotation'),
        element: t('next.pane.pick.words.element'),
        component: t('next.pane.pick.words.component'),
        comment: t('next.pane.pick.words.comment'),
        data: t('next.pane.pick.words.data'),
      });
      return words === '' ? marks : `${words}\n\n${marks}`;
    },
    [notes],
  );
  const [agyModes, setAgyModes] = useState<Record<string, AgyMode | null>>({});
  const agyMode = agyModes[conv] ?? null;
  const onSubmit = useCallback(
    (sendMode: TSendMode, keepQueue = false) => {
      if (provider === 'antigravity' && !bridged && working && sendMode === 'now') {
        toast(t('next.agents.noSteering'), { tone: 'info' });
        return;
      }
      if (question) {
        // Files ride only with a message: with them the words go to the chat too, never into the card, which would
        // drop them. Words the card cannot take go on below as a message: the machine closes the dialog
        // by «Chat about this» and types them in as the reply.
        const sent =
          uploads.ready.length > 0 || uploads.uploading ? 'chat' : (cardSend.current?.() ?? 'none');
        if (sent === 'answered') return;
        if (sent === 'none') {
          toast(t('next.ask.useCard'), { tone: 'info' });
          return;
        }
      }
      if (uploads.uploading) {
        toast(t('next.composer.uploadingWait'), { tone: 'info' });
        return;
      }
      // A command an installed app answers to (`activation.on: ["command:/x"]`) turns the app on in this chat first: the
      // resting agent is stopped, and this message brings it back with the app.
      const text = read();
      // No words and nothing attached: the context alone (the board, the page) is no message. A block picked
      // on the host's board (Sinopia beside the chat) is a message of its own, words or not.
      const attached =
        uploads.ready.length +
        refs.length +
        notes.length +
        quotes.length +
        designNotes.length +
        carried.length +
        (extra?.notes?.notes.length ?? 0) +
        (fileChip ? 1 : 0);
      if (nothingToSend({ text, attached })) return;
      reportChatPromptSent(
        machine,
        conv,
        record?.lastTurn?.id,
        text,
        record?.lastTurn?.startedAt,
        promptContext,
      );
      const word = text.trim().split(/\s/, 1)[0] ?? '';
      const byCommand =
        provider === 'claude' && word.startsWith('/')
          ? installedApps?.apps.find((a) => a.command === word && !chatApps.on.includes(a.id))
          : undefined;
      // Harnessly Desktop: the browser of this computer goes with the prompt (lib/native/local-browser.ts), aside
      // where the machine takes it, under the text where it does not.
      const hinted = (out: string) => (out.trim() ? withLocalBrowser(machine, conv, out) : { text: out });
      const send = (wrap: (text: string) => string, design: typeof designNotes) =>
        sendMessage(machine, {
          conversationId: conv,
          ...hinted(
            applyAgyMode(
              withAutomation(
                withAnnotations(wrap(withQuotes(quotes, withMarks(text.trim()))), [
                  ...carried.map((note, i) => renumberBlock(note.raw, i + 1)),
                  ...design.map((note, i) => formatNote(note, carried.length + i + 1, note.port)),
                  ...(fileChip
                    ? [
                        formatFileSelection(
                          carried.length + design.length + 1,
                          fileChip.path,
                          fileChip.selection,
                        ),
                      ]
                    : []),
                ]),
                intent,
              ),
              provider ? { provider, agyMode } : null,
            ),
          ),
          attachments: [...uploads.ready, ...noteAttachments(design), ...(extra?.attachments ?? [])],
          refs,
          // ↵ and the voice go into the working agent's turn; only ⌃↵ (or the menu) waits for the turn to end.
          mode: sendMode === 'now' && working ? 'steer' : 'queue',
          ...(keepQueue && working ? { keepQueue: true } : {}),
        });
      // A transcription or an app activation can finish after a switch of
      // account. Changing tabs alone must still let this message through.
      const owner = readGeneration();
      const wrap = extra?.wrap ?? keepText;
      // A note whose voice is still being written down: the field is free at once, the message goes with the words.
      const wrapLater = extra?.wrapLater?.() ?? null;
      const designLater = notesHeard(designNotes);
      if (wrapLater || designLater) {
        toast(t('next.notes.sendHeard'), { tone: 'info' });
        void Promise.all([wrapLater ?? wrap, designLater ?? designNotes]).then(([w, notes]) => {
          if (owner === readGeneration()) send(w, notes);
        });
      } else if (byCommand)
        void chatApps.turn(byCommand.id, true).finally(() => {
          if (owner === readGeneration()) send(wrap, designNotes);
        });
      // The bubble of this message grows out of the place the text left (ui/flight.ts).
      else bindLaunch(send(wrap, designNotes));
      automationIntents.delete(conv);
      extra?.onSent();
      // The message is on its way as its own record (submitting), the field is free for the next one.
      clearDraft(conv);
      clearQuotes(conv);
      clearDesignNotes(conv);
      clearCarriedNotes(conv);
      putFileSelectionChip(conv, null);
      uploads.reset();
    },
    [
      machine,
      conv,
      record?.lastTurn?.id,
      record?.lastTurn?.startedAt,
      promptContext,
      intent,
      read,
      refs,
      notes.length,
      withMarks,
      quotes,
      designNotes,
      carried,
      fileChip,
      uploads,
      question,
      working,
      extra,
      provider,
      bridged,
      installedApps,
      chatApps,
      agyMode,
    ],
  );

  // «Изменить»: the runtime lets the message go (pessimistic), and only then its text is back in the field.
  const onEdit = useCallback(
    async (clientId: string) => {
      if (rows.some((r) => r.clientId === clientId)) await takeBackMessage(conv, clientId);
    },
    [rows, conv],
  );

  // What «+» attaches besides files: places of the machine and the team, kept in the draft like the files. A pick only
  // adds the chip, a design too: it opens in the pane from the chip, when the person asks.
  const cwd = record?.cwd ?? null;
  const attachedKeys = useMemo(() => new Set(refs.map(refKey)), [refs]);
  const attach = useMemo<IPlusAttach | null>(
    () =>
      record
        ? {
            scope: { machine, cwd },
            attached: attachedKeys,
            onAttach: (row) => addDraftRef(conv, row.ref, REFS_MAX),
          }
        : null,
    [record, machine, cwd, attachedKeys, conv],
  );
  const plusApps = useMemo<IPlusApps | null>(
    () =>
      // Apps run in Claude Code chats for now.
      record && provider === 'claude'
        ? {
            machine,
            on: chatApps.on,
            onPick: (id, next) => void chatApps.turn(id, next),
            busy: chatApps.busy,
            onAll: () => goTo({ kind: ROUTE.apps }),
          }
        : null,
    [record, provider, machine, chatApps],
  );
  const refChips = useMemo(
    () => refs.map((r) => ({ ...r, thumb: r.kind === 'design' ? designThumb(machine, r.id) : null })),
    [refs, machine],
  );

  // The field is there from the first frame, so the page does not jump when the chat's record arrives; the pill that
  // needs the record comes later inside it.
  const agent = record
    ? chatAgent(machineView?.machine.agents ?? [], record.provider, record.model?.profile)
    : null;
  const status = useDockStatus(record, pending, agent, machineView?.machine.agents ?? []);
  // Accepted requests belong to the status line. The selector tracks the confirmed runtime.
  const active = record?.model;
  const listed = agent ? modelOf(agent, active?.id ?? null) : null;
  // The pill shows what the agent last said; a change waits for its answer and a refusal says why.
  const [modelBusy, setModelBusy] = useState(false);
  // Only an explicit local pick can become a future default. The command can finish before the upsert.
  const [askedChoice, setAskedChoice] = useState<{
    choice: IModelChoice;
    request: ReturnType<typeof beginChoice>;
    after?: number;
  } | null>(null);
  const consumed = useRef<typeof askedChoice>(null);
  const recent = record?.modelLog?.at(-1);
  useEffect(() => {
    if (!askedChoice || consumed.current === askedChoice || !record || record.pendingModel) return;
    const { choice, after } = askedChoice;
    const matches =
      record.provider === choice.provider &&
      active &&
      active.id === choice.model &&
      (active.profile ?? null) === (choice.profile ?? null) &&
      active.effort === choice.effort &&
      !!active.fast === !!choice.fast &&
      !!active.ultracode === choice.ultracode &&
      (!choice.permission || active.permission === choice.permission);
    if (!matches && recent?.at === after) return;
    if (matches && !(recent?.refused && recent.at !== after)) rememberChoice(choice, askedChoice.request);
    consumed.current = askedChoice;
  }, [askedChoice, record, active, recent]);
  const switchModel = async (choice: IModelChoice, model: NonNullable<IModelChoice['model']>) => {
    const request = beginChoice();
    const handle = setModel(machine, conv, model, choice.effort, choice.ultracode, {
      fast: choice.fast === true,
      permission: choice.permission ?? null,
    });
    const st = handle ? await handle.done : null;
    if (st?.k === 'done') setAskedChoice({ choice, request, after: record?.modelLog?.at(-1)?.at });
    // The agent kept its model, or the model has no such mode: said in words of the switch, the pill stays true.
    if (st?.k === 'failed') {
      const reason = st.failure.r === 'refused' ? refusalReason(st.failure.code) : failureText(st.failure);
      toast(t('next.picker.failed'), { tone: 'error', description: reason });
    }
  };
  // Promise.finally, not try/finally: the React Compiler does not take a finally yet, and the dock draws on every frame
  // of an answer.
  const onModel = async (choice: IModelChoice) => {
    if (
      !record ||
      !agent ||
      !agent.canSwitch ||
      status.switching ||
      choice.provider !== record.provider ||
      (choice.profile ?? null) !== (record.model?.profile ?? null)
    )
      return;
    if (choice.provider === 'antigravity' && (choice.agyMode ?? null) !== agyMode) {
      const nextMode = choice.agyMode ?? null;
      setAgyModes((prev) => ({ ...prev, [conv]: nextMode }));
      const sameModel =
        choice.model === (record.model?.id ?? null) &&
        choice.effort === (record.model?.effort ?? null) &&
        (choice.permission ?? null) === (record?.model?.permission ?? null);
      if (sameModel) return;
    }
    if (choice.model === null) return;
    setModelBusy(true);
    await switchModel(choice, choice.model).finally(() => setModelBusy(false));
  };

  const canApplyHere =
    machineView?.features.includes('model-switch') &&
    record &&
    record.provider !== 'antigravity' &&
    agent?.canSwitch;
  const destinations =
    canApplyHere && record
      ? pickerAgents(machineView?.machine.agents ?? []).filter(
          (a) =>
            a.provider !== 'antigravity' &&
            a.available &&
            a.canSwitch &&
            (a.provider !== record.provider || (a.profile ?? null) !== (record.model?.profile ?? null)),
        )
      : [];
  const applyHere = async (target: IPickerAgent, model: string, effort: IModelChoice['effort']) => {
    const current = conversationsStore.get(conv);
    const live = destinations.find(
      (a) => a.provider === target.provider && a.profile === target.profile && a.name === target.name,
    );
    const offer = live?.models.find((m) => m.id === model);
    if (
      !current ||
      !record ||
      current.pendingModel ||
      current.provider !== record.provider ||
      current.model?.profile !== record.model?.profile ||
      !offer ||
      target.provider === 'antigravity' ||
      (effort && !offer.efforts.includes(effort)) ||
      connection?.k !== 'live' ||
      modelBusy
    )
      throw new Error(t('next.picker.switchUnavailable'));
    setModelBusy(true);
    const result = await switchModelHere(
      machine,
      conv,
      target.provider,
      target.profile ?? null,
      model,
      effort,
    ).done.finally(() => setModelBusy(false));
    if (result.k === 'failed') {
      throw new Error(
        result.failure.r === 'refused' ? refusalReason(result.failure.code) : failureText(result.failure),
      );
    }
  };

  const waitingLine = useMemo(() => {
    if (working) return null;
    if (activeSubchats.length === 1) {
      return t('next.dock.waitingSubchatOne', { title: activeSubchats[0] });
    }
    if (activeSubchats.length > 1) {
      const preview = activeSubchats.slice(0, 2).join(', ');
      return t('next.dock.waitingSubchats', {
        count: activeSubchats.length,
        titles: activeSubchats.length > 2 ? `${preview}…` : preview,
      });
    }
    if (waitingAgents.length === 1) {
      return t('next.dock.waitingAgentOne', { title: waitingAgents[0].title || t('next.bg.subagent') });
    }
    if (waitingAgents.length > 1) {
      return t('next.dock.waitingAgents', { count: waitingAgents.length });
    }
    return null;
  }, [working, activeSubchats, waitingAgents]);
  const queued = status.switching ? undefined : record?.pendingModel;
  const ultracodeAsked = queued ? queued.ultracode === true : null;
  // The fast and permission modes are shown as the agent last ran them too, an ask that waits only on its control.
  const fastAsked = queued ? queued.fast === true : null;
  const permissionAsked = queued?.permission ?? null;

  return (
    <>
      <input
        key={`${machine}:${conv}`}
        hidden
        type="file"
        data-hl-notch-machine={machine}
        data-hl-notch-chat={conv}
        onChange={(event) => {
          const input = event.currentTarget;
          const file = input.files?.item(0);
          const transfer = input.dataset.hlNotchTransfer;
          if (!file || !transfer) return;
          uploads.onFiles([file]);
          input.dataset.hlNotchReceived = transfer;
          input.value = '';
        }}
      />
      <ConnectionBanner
        connection={machineOff ? undefined : connection}
        machineName={machineName}
        onRetryNow={() => reconnectNow(machine)}
      />
      <QuestionCard
        question={asked}
        device={deviceId()}
        ownAnswer={ownAnswer}
        onSendReady={(send) => {
          cardSend.current = send;
        }}
        onWrite={() => sendRef.current?.()}
        onTaken={() => clearDraft(conv)}
        onOpenTerminal={
          terminal
            ? () => {
                if (!terminal.open) terminal.onToggle();
              }
            : null
        }
        onAnswer={async (id, answers) => {
          const words = answers.find((a) => a.text !== undefined && a.text === ownAnswer.trim());
          sentWords.current = words?.text === undefined ? null : { id, text: words.text };
          await settled(answerQuestion(machine, conv, id, answers));
        }}
      />
      <ConsentAsks machine={machine} conversation={conv} variant="dock" watch />
      <SettingsProposals machine={machine} conversation={conv} />
      <ConnectorActions machine={machine} conversation={conv} />
      <DockBar notice={keyNotice} />
      <DockBar notice={moveNotice} />
      <DockBar notice={voiceNotice} />
      <DockStatus
        pending={status.pending ?? waitingLine}
        steps={status.steps}
        background={machineOff ? undefined : background}
      />
      <GoalBar
        goal={provider === 'claude' ? (record?.goal ?? null) : null}
        stopping={pending.some(
          (m) => m.kind === 'command' && m.text === '/goal clear' && m.state.k !== 'failed',
        )}
        onStop={() => settled(setGoal(machine, conv, ''))}
      />
      <Queue
        rows={rows}
        paused={queue?.paused?.reason === 'limited' ? null : (queue?.paused ?? null)}
        launchFailure={chatState?.k === 'launch-failed' ? chatState.reason : null}
        provider={provider}
        onInstall={
          provider
            ? async () => {
                const installed = await install(`install:${provider}`);
                if (installed) await settled(resumeQueue(machine, conv));
                return installed;
              }
            : undefined
        }
        waitingLimit={heldOnLimit}
        onRemove={(id) => settled(cancelMessage(id))}
        onEdit={onEdit}
        onSendNow={(id) => settled(promoteMessage(id, straightTo(working)))}
        onMove={canMove ? (id, before) => settled(moveQueued(machine, conv, id, before)) : undefined}
        onResume={() => settled(resumeQueue(machine, conv))}
        onRetry={(id) => settled(retryMessage(id))}
      />
      {fieldEmpty && <AppStarters lines={starters} onPick={intoField} />}
      <DockField
        draftKey={conv}
        automation={machineView?.machine.mine === false ? undefined : automation}
        enterSends={enterSends}
        onChange={onChange}
        inputRef={field}
        onSubmit={onSubmit}
        mode={mode}
        placeholder={hint ?? extra?.placeholder}
        suggestion={suggestion}
        quiet={goneVendor !== null}
        onStop={() => settled(interrupt(machine, conv))}
        waiting={waitingAgents.length > 0}
        picker={
          record && agent
            ? {
                value: {
                  provider: record.provider,
                  ...(record.model?.profile ? { profile: record.model.profile } : {}),
                  model: active?.id ?? null,
                  effort: listed ? supportedEffort(listed, active?.effort ?? null) : (active?.effort ?? null),
                  ultracode: listed?.ultracode === true && active?.ultracode === true,
                  fast: listed?.fast === true && active?.fast === true,
                  ...(record.provider === 'antigravity' ? { agyMode } : {}),
                  permission: record.model?.permission ?? null,
                },
                effortAsked: queued && supportedEffort(listed, queued.effort),
                ultracodeAsked,
                fastAsked,
                permissionAsked,
                runsIn: record.runsIn ?? null,
                busy: modelBusy,
                blocked: status.switching ? status.pending : modelBlocked(agent),
                agents: [agent],
                mediaMachine: machine,
                locked: true,
                handoff,
                inPlace: canApplyHere
                  ? {
                      chat: conv,
                      agents: destinations,
                      disabled: !!record.pendingModel || connection?.k !== 'live',
                      onConfirm: applyHere,
                    }
                  : undefined,
                accounts,
                allLimits,
                onConnectProvider: openConnectProvider,
                onChange: (choice) => void onModel(choice),
              }
            : null
        }
        slash={slash}
        attachments={uploads.attachments}
        onFiles={
          provider === 'antigravity' && !bridged
            ? () => toast(t('next.agents.noNativeAttachments'), { tone: 'info' })
            : uploads.onFiles
        }
        onRemoveAttachment={uploads.onRemove}
        onRetryAttachment={uploads.onRetry}
        refs={refChips}
        onRemoveRef={(ref) => removeDraftRef(conv, ref)}
        notes={notes}
        onEditNote={(id, comment) => editDraftAnnotation(conv, id, comment)}
        onRemoveNote={(id) => removeDraftAnnotation(conv, id)}
        noteGroups={allGroups}
        sendRef={sendRef}
        attach={attach}
        stash={stash}
        takes={voice.onMic ? takes : null}
        apps={plusApps}
        acceptsChats
        quotes={[
          ...quotes
            .filter((q) => q.anchor === undefined)
            .map((q) => ({
              id: q.id,
              label: quoteLabel(q),
              title: quoteTitle(q),
              remark: q.note !== null,
            })),
          ...carried.map((note, i) => ({
            id: `${CARRIED_PREFIX}${i}`,
            label: [`#${i + 1}`, note.page, note.comment || note.element].filter(Boolean).join(' '),
            title: [note.comment, note.element].filter(Boolean).join('\n'),
            remark: true,
            icon: 'map-pin',
          })),
          ...(fileChip ? [fileSelectionQuote(fileChip.path, fileChip.selection)] : []),
          ...(extra?.quotes ?? []),
        ]}
        onRemoveQuote={(id) => {
          if (id === FILE_SELECTION_ID) dismissFileSelection(machine, conv);
          else if (id.startsWith(CARRIED_PREFIX))
            dropCarriedNote(conv, Number(id.slice(CARRIED_PREFIX.length)));
          else if (extra?.quotes.some((q) => q.id === id)) extra.onRemoveQuote(id);
          else removeQuote(conv, id);
        }}
        tools={
          <>
            <Fragment key="extra">{extra?.tools}</Fragment>
            {appButtons.length > 0 && <AppButtons key="apps" buttons={appButtons} onField={intoField} />}
            <VoiceSlot key="voice" machine={machine} conv={conv} extra={extra} />
          </>
        }
        {...voice}
        onSendOnceSaid={(mode, keepQueue) => onceSaid(() => onSubmit(mode, keepQueue))}
        limits={limits}
        contextRing={
          window && {
            used: window.usedTokens,
            limit: window.limitTokens,
            compactAt: window.compactAtTokens,
            showCompaction: !antigravity,
            compacting,
            onCompact: compact,
          }
        }
        chatCost={window?.costUsd}
        maxText={maxText - automationOverhead(intent)}
      />
    </>
  );
};

export default ChatDock;
