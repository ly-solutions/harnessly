// One conversation on the stores: its feed over its dock. The feed is never replaced by a skeleton because of the
// connection or a slow machine (spec §12): it is rows from the store at any state of the socket, and the only thing
// that comes of a bad connection is the strip over the field and a live turn that says it waits.
import SelBar from '@/next/features/chat/selbar';
import {
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  cancelMessage,
  decideLimit,
  decidePermission,
  interrupt,
  loadEntries,
  loadOlderTurns,
  loadRewindPlan,
  loadRewound,
  resendRefused,
  resumeQueue,
  retryMessage,
  rewind,
  sendMessage,
  setGoal,
  undoRewind,
} from '@/next/commands';
import { machineNow } from '@/next/core/clock';
import { deviceId } from '@/next/core/device';
import { pageText, settled } from '@/next/bindings/outcome';
import BeforeTurnGates from '@/next/bindings/before-turn-gates';
import { useCentralFeed } from '@/next/bindings/use-central';
import ChatDock, { type IDockExtra } from '@/next/bindings/chat-dock';
import { resendable, uploadSrc } from '@/next/commands/uploads';
import { AttachmentSrc } from '@/next/ui/attachment-thumb';
import { useRecoverFinishedTurn } from '@/next/bindings/use-recover-finished-turn';
import { useFeedItems, withOrigin } from '@/next/bindings/feed-items';
import { useChatHandoff } from '@/next/bindings/chat-handoff';
import DesktopMode from '@/next/features/chat-move/desktop-mode';
import ChatDesktopPermissions from '@/next/features/chat/desktop-permissions';
import { useChatMove } from '@/next/bindings/chat-move';
import { useConnectChat } from '@/next/bindings/connect-chat';
import { inheritedMrs } from '@/next/bindings/inherited-mrs';
import { liftedByTurn, useInheritedMade } from '@/next/bindings/inherited-made';
import MovedNote from '@/next/features/chat-move/moved-note';
import { ChatLinks } from '@/next/features/chat/handoff';
import { chatUrl, terminalStopText } from '@/next/bindings/shell-model';
import { modelName, pickerAgentOf } from '@/next/features/composer/agents';
import Feed from '@/next/features/chat/feed';
import FileShare from '@/next/features/filedoc/file-share';
import LimitCard from '@/next/features/chat/limit-card';
import TerminalFailureCard, { retryPrompt } from '@/next/features/chat/terminal-failure';
import ChatDesktopRequests from '@/next/features/chat/desktop-requests';
import ChatLiveSession from '@/next/features/chat/live-session';
import ChatLogin, { loginLostTurn } from '@/next/bindings/chat-login';
import type { ChatTerminal, FeedItem, UserEntry } from '@/next/features/chat/types';
import { ChatTerminalContext } from '@/next/features/terminal/chat-terminal';
import GateCard from '@/next/features/questions/gate-card';
import type { PermissionScope } from '@/next/features/questions/types';
import { hub, useConversationChannel } from '@/next/core/realtime/hub';
import AppBackground from '@/next/features/app-views/background';
import type { ConvId, Conversation, MachineAgent, MachineId, TurnOutput } from '@/next/protocol/v2';
import { sameItems, useAll } from '@/next/core/store';
import { useFeedKinds } from '@/next/stores/feed-kinds';
import { downloadUrl, viewUrl } from '@/next/features/pane/delivered';
import { saveFrom } from '@/next/features/pane/download';
import { useAutoDownload } from '@/next/features/chat/auto-download';
import { linkReason, useConnection, useLinkRestored } from '@/next/stores/connection';
import { checkNet, useOffline } from '@/next/offline/net';
import { useBackground, useFeed, useGates, usePictures, useQueue } from '@/next/stores/conversation';
import { runsByCall, WorkflowRuns } from '@/next/features/workflows/run';
import { machineApi } from '@/next/core/net/machine';
import { ImageHost, type IImageHost } from '@/next/features/chat/image-card';
import { MockupHost, type IMockupHost } from '@/next/features/chat/mockup-to-design';
import { MessagePictures, type IMessagePictures } from '@/next/features/chat/pictures';
import { useAgentState } from '@/next/stores/chat-state';
import { conversationsStore, useConversation } from '@/next/stores/conversations';
import { convOfRef, parsePeer, PeerActions, type IPeerActions } from '@/next/features/chat/peer';
import { AskSource, type IAskSource } from '@/next/features/asks/parse';
import { AppViewHost, type IAppViewHost } from '@/next/features/app-views/host';
import PostedCards from '@/next/features/app-views/posted';
import SubagentModel from '@/next/bindings/subagent-model';
import { AutomationWidget } from '@/next/bindings/automation-chat';
import { RoutineResultCard, RoutineStartCard } from '@/next/features/app-views/routines-app/cards';
import { useIsRunChat } from '@/next/features/app-views/routines-app/store';
import { RewindActions, type IRewindActions } from '@/next/features/chat/rewind';
import {
  DelegatedChats,
  LiftedMade,
  SubchatsMade,
  WaitingBelow,
  waitingBelow,
} from '@/next/features/chat/delegation';
import { sendPeer } from '@/next/features/peers/api';
import { goTo, ROUTE } from '@/next/routes/routes';
import { useMachine } from '@/next/stores/machines';
import { useWaitingAgents } from '@/next/bindings/waiting';
import { useMe } from '@/next/stores/me';
import { messagesStore } from '@/next/stores/messages';
import { doneReveal, useReveal } from '@/next/stores/reveal';
import { t } from '@/next/i18n';
import { copyLink } from '@/next/features/chat/link-menu';
import { toast } from '@/next/ui/toast';
import { useDeadline } from '@/next/ui/use-deadline';
import { requestContinue } from '@/next/stores/ui-requests';
import { takeBackMessage } from '@/next/bindings/take-back';
import { ReplyMachine } from '@/next/features/composer/reply-field';

interface IChatViewProps {
  conv: ConvId;
  machine: MachineId;
  /** A file of a turn, in the right pane. */
  onOpenFile?: (path: string) => void;
  /** A thing a turn made (a page, a design, a document, a merge request, a stand), in the right pane. */
  onOpenOutput?: (output: TurnOutput) => void;
  /** A task, a merge request or a link of the text, in the right pane: the runtime says which of its tabs shows it. */
  onOpenRef?: (ref: string, kind?: 'task') => void;
  /** Brings up the right column, with the background agents the finished answer waits for. */
  onShowBackground: () => void;
  /** What the host adds to the dock (a design's notes). */
  dockExtra?: IDockExtra | null;
  /** Drawn while the feed is not read yet instead of its skeleton: a chat just created shows its first message. */
  pendingItems?: FeedItem[] | null;
  /** Opens the chat's terminal on the agent's pane (a gate the page could not decide); null while it has none. */
  onOpenTerminal?: (() => void) | null;
  turnTerminal?: ChatTerminal;
  /** What stands before the first turn and scrolls with them: the thing the chat is about (the day's opened item). */
  lead?: ReactNode;
}

/** Where the chat's chips, links and cards open: a host without a right pane of its own passes its pane's. */
export type TChatOpeners = Pick<IChatViewProps, 'onOpenFile' | 'onOpenOutput' | 'onOpenRef'>;

interface IGateOfProps {
  machine: MachineId;
  conv: ConvId;
  permissionId: string;
  onOpenTerminal: (() => void) | null;
}

/** How finely the subchats' activity asks again for what they made. */
const MOVED_STEP_MS = 10_000;
const NO_AGENTS: readonly MachineAgent[] = [];

/** A permission's card in the steps of its turn: the answer it was given stays on it as the person's choice. */
const GateOf = ({ machine, conv, permissionId, onOpenTerminal }: IGateOfProps) => {
  const gates = useGates(conv);
  const terminal = useContext(ChatTerminalContext);
  const [decided, setDecided] = useState<PermissionScope | null>(null);
  const permission = gates?.permissions.find((p) => p.id === permissionId);
  if (!permission) return null;
  return (
    <GateCard
      permission={permission}
      device={deviceId()}
      decided={decided}
      onOpenTerminal={
        onOpenTerminal ??
        (terminal
          ? () => {
              if (!terminal.open) terminal.onToggle();
            }
          : null)
      }
      onDecide={async (id, optionId) => {
        await settled(decidePermission(machine, conv, id, optionId));
        const scope = permission.options.find((o) => o.id === optionId)?.scope;
        if (scope) setDecided(scope);
      }}
    />
  );
};

/** The states the agent is at work in, or waits for the person's answer in: a rewind stops it first. */
const BUSY: ReadonlySet<string> = new Set(['starting', 'working', 'waiting-question', 'waiting-permission']);

const ChatView = ({
  conv,
  machine,
  onOpenFile,
  onOpenOutput,
  onOpenRef,
  onShowBackground,
  dockExtra = null,
  pendingItems = null,
  onOpenTerminal = null,
  turnTerminal,
  lead,
}: IChatViewProps) => {
  useConversationChannel(machine, conv);
  useCentralFeed(machine, conv);
  const read = useFeedItems(conv, machine);
  const feed = useFeed(conv);
  const connection = useConnection(machine);
  const machineView = useMachine(machine);
  const record = useConversation(conv);
  useRecoverFinishedTurn(machine, conv, connection?.k === 'live', record?.lastTurn);
  const handoff = useChatHandoff(machine, conv, record);
  const move = useChatMove(machine, conv);
  const connectSheet = useConnectChat(machine, conv);
  const hasOlderTurns = (feed?.beforeTurnId ?? null) !== null;
  const items = useMemo(
    () => (read ? [...withOrigin(read, handoff.origin, handoff.originTurn, hasOlderTurns)] : pendingItems),
    [read, pendingItems, handoff.origin, handoff.originTurn, hasOlderTurns],
  );
  const waitingAgents = useWaitingAgents(conv);
  const queue = useQueue(conv);
  // The chat's workflows by the Workflow call that started each: the feed's card of a call draws its run.
  const background = useBackground(conv);
  const workflowRuns = useMemo(() => runsByCall(background), [background]);
  const agentState = useAgentState(conv);
  const workingSince = agentState?.k === 'working' ? agentState.since : null;
  const terminalStop = record ? terminalStopText(record) : null;
  const limited = record?.limited ?? null;
  const machineClock = useCallback(() => machineNow(machine), [machine]);
  const me = useMe();
  const reveal = useReveal(conv);
  const shown = useFeedKinds();
  // A file the agent hands over in this chat is saved at once, the card stays to open it.
  const deliveredHref = useCallback(
    (output: TurnOutput) => downloadUrl(machine, output.ref, output),
    [machine],
  );
  useAutoDownload({
    conv,
    items,
    subscribedAt: feed?.subscribedAt ?? null,
    live: feed?.source === 'live' && shown.delivery,
    hrefOf: deliveredHref,
    save: saveFrom,
  });
  // A document file of a turn that is being shared: its card's «Поделиться» opens the dialog here.
  const [sharing, setSharing] = useState<{ path: string; open: boolean } | null>(null);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [olderFailed, setOlderFailed] = useState<string | null>(null);
  const [openedAt] = useState(() => Date.now());

  const density = me.k === 'ready' ? me.me.settings.density : 'compact';
  const before = feed?.beforeTurnId ?? null;

  // Search, restoring the reading position and scrolling can ask for the same page in one frame,
  // before React commits the pending state.
  const readingOlder = useRef(false);
  const onLoadOlder = useCallback(() => {
    if (!before || loadingOlder || readingOlder.current) return;
    readingOlder.current = true;
    setLoadingOlder(true);
    void loadOlderTurns(machine, conv, before)
      .then((res) => {
        if (!('ok' in res) && res.r === 'refused' && res.code === 'conflict') return;
        setOlderFailed('ok' in res ? null : pageText(res));
      })
      .finally(() => {
        readingOlder.current = false;
        setLoadingOlder(false);
      });
  }, [machine, conv, before, loadingOlder]);

  // The link came back after an older page failed: it is asked again quietly, the feed on screen stays as it is.
  const restored = useLinkRestored(machine);
  const askOlderAgain = useEffectEvent(() => {
    if (olderFailed !== null) onLoadOlder();
  });
  useEffect(() => {
    if (restored === 0) return;
    const timer = setTimeout(askOlderAgain, 0);
    return () => clearTimeout(timer);
  }, [restored]);

  // A conversation that does not come within the deadline says so with a retry, not a skeleton for ever. Once it is
  // on screen nothing here replaces it, whatever the connection does.
  const notFound = feed?.error === 'not-found';
  const wait = useDeadline(items === null && !notFound);
  const failedReason = linkReason(connection) ?? t('next.load.noAnswer');
  // Offline, a chat this device did not keep cannot come: it says so at once, and opens by itself once the network is
  // back.
  const offline = useOffline();
  const offlineMissing = offline && items === null && !notFound;
  // The feed drawn from the browser's copy until the runtime's snapshot (or the end of its replay) comes; while the
  // machine is offline the strip over the field says why nothing comes, the bar does not run for ever.
  const catchingUp = feed?.source === 'cached' && !feed.error && connection?.k !== 'offline' && !offline;

  const onLoadSteps = useCallback(
    (turnId: string) => {
      const attempt = (): Promise<boolean> =>
        loadEntries(machine, conv, turnId).then((res) => {
          // A rewind or an account switch retired this turn while the page was in flight.
          if (!('ok' in res) && res.r === 'refused' && res.code === 'conflict') return false;
          if (!('ok' in res))
            toast(t('next.feed.stepsFailed'), {
              tone: 'error',
              description: pageText(res),
              action: { label: t('next.pending.retry'), onClick: () => void attempt() },
            });
          return 'ok' in res;
        });
      return attempt();
    },
    [machine, conv],
  );

  /** «Продолжить» and «Повторить» of a turn that ended badly send the person's words again. */
  const resend = useCallback(
    (prompt: Pick<UserEntry, 'text' | 'attachments'>) => {
      const attachments = prompt.attachments.flatMap((a) => resendable(a) ?? []);
      if (attachments.length < prompt.attachments.length)
        toast(t('next.turnEnd.filesNotResent'), { tone: 'error' });
      if (prompt.text || attachments.length > 0)
        sendMessage(machine, { conversationId: conv, text: prompt.text, attachments });
      return Promise.resolve();
    },
    [machine, conv],
  );

  // The feed calls this from a row's render through a stable function, so the card reads its gate itself.
  const renderGate = useCallback(
    (permissionId: string) => (
      <GateOf
        key={permissionId}
        machine={machine}
        conv={conv}
        permissionId={permissionId}
        onOpenTerminal={onOpenTerminal}
      />
    ),
    [machine, conv, onOpenTerminal],
  );

  const turnPrompt = useMemo(() => {
    const byTurn = new Map<string, UserEntry>();
    for (const item of items ?? [])
      if (item.kind === 'turn' && item.prompt) byTurn.set(item.key, item.prompt);
    return byTurn;
  }, [items]);

  const loginLost = useMemo(() => loginLostTurn(items), [items]);

  const srcOf = useCallback((item: { id: string }) => uploadSrc(machine, item), [machine]);
  // The pictures the messages name, by their id on the machine (never by their path).
  const listedPictures = usePictures(conv);
  const pictures = useMemo<IMessagePictures | null>(
    () =>
      listedPictures && listedPictures.length > 0
        ? {
            pictures: listedPictures,
            srcOf: (picture) =>
              machineApi(machine).http(`/conversations/${conv}/shot?id=${encodeURIComponent(picture.id)}`),
          }
        : null,
    [listedPictures, machine, conv],
  );

  const imageHost = useMemo<IImageHost>(() => ({ machine, conv }), [machine, conv]);
  // An ```html mockup of the feed goes on to Sinopia Studio beside this chat.
  const mockupHost = useMemo<IMockupHost>(
    () => ({
      machine,
      conv,
      open: (m, design, chat) =>
        void import('@/next/bindings/right-pane').then((pane) => pane.openDesignFull(m, design, chat)),
    }),
    [machine, conv],
  );

  // A model as the machine's agent names it («Sonnet 5.5»), for the lines of changed models in the feed.
  const agents = machineView?.machine.agents;
  const provider = record?.provider;
  const profile = record?.model?.profile;
  const modelLabel = useCallback(
    (id: string) => {
      const agent = provider ? pickerAgentOf(agents ?? [], provider, profile ?? null) : null;
      return agent ? modelName(agent, id) : id;
    },
    [agents, provider, profile],
  );

  // Going on from an earlier message: any of the person's messages but the first of the transcript (nothing before it
  // to go on from), while the machine can.
  const canRewind =
    !!record && record.provider !== 'antigravity' && !!machineView?.features.includes('rewind');
  const firstTurn = before === null ? (items ?? []).find((item) => item.kind === 'turn')?.key : undefined;
  const agentBusy = BUSY.has(agentState?.k ?? 'unknown');
  const rewindActions = useMemo<IRewindActions | null>(
    () =>
      canRewind
        ? {
            can: (turnId) => {
              const text = turnPrompt.get(turnId)?.text;
              return turnId !== firstTurn && text !== undefined && parsePeer(text) === null;
            },
            busy: agentBusy,
            plan: async (turnId) => {
              const res = await loadRewindPlan(machine, conv, turnId);
              if (!('ok' in res)) throw new Error(pageText(res));
              return res.value;
            },
            rewind: (turnId, text, files) => settled(rewind(machine, conv, turnId, text, files)),
            stop: () => settled(interrupt(machine, conv)),
            undo: () => settled(undoRewind(machine, conv)),
            rewound: async (n) => {
              const res = await loadRewound(machine, conv, n);
              if (!('ok' in res)) throw new Error(pageText(res));
              return res.value;
            },
          }
        : null,
    [canRewind, turnPrompt, firstTurn, agentBusy, machine, conv],
  );

  // The chats this chat's agent delegated (and their descendants for WaitingBelow): only these belong to this chat,
  // so activity in unrelated chats on the same machine does not re-render the open feed and dock.
  const subchatTree = useAll(
    conversationsStore,
    (store) => {
      const byParent = new Map<string, Conversation[]>();
      for (const c of store.values()) {
        if (c.machineId !== machine || c.parentId === undefined) continue;
        const list = byParent.get(c.parentId);
        if (list) list.push(c);
        else byParent.set(c.parentId, [c]);
      }
      const out: Conversation[] = [];
      const seen = new Set<string>([conv]);
      let level = byParent.get(conv) ?? [];
      for (let depth = 0; depth < 6 && level.length > 0; depth++) {
        const next: Conversation[] = [];
        for (const c of level) {
          if (seen.has(c.id)) continue;
          seen.add(c.id);
          out.push(c);
          const kids = byParent.get(c.id);
          if (kids) next.push(...kids);
        }
        level = next;
      }
      return out;
    },
    sameItems,
  );
  const delegated = useMemo(
    () => subchatTree.filter((c) => c.parentId === conv).sort((a, b) => a.createdAt - b.createdAt),
    [subchatTree, conv],
  );
  // The chats below the subchats that wait for the person: their cards here say so.
  const below = useMemo(() => waitingBelow(subchatTree, conv), [subchatTree, conv]);
  // What the subchats made: their merge requests under a finished task, the rest under each card «Поручено»; asked
  // again as the subchats move, so the card fills while they work: at most once in ten seconds of their
  // steps, not on each one.
  const subchatsMoved = `${agentState?.k ?? ''}|${delegated.map((c) => `${c.id}:${c.state.k}:${Math.floor(c.lastActivityAt / MOVED_STEP_MS)}`).join(',')}`;
  const subchatsMade = useInheritedMade(
    machine,
    conv,
    (agentState !== null && !BUSY.has(agentState.k)) || delegated.length > 0,
    subchatsMoved,
  );
  const inherited = useMemo(() => inheritedMrs(subchatsMade), [subchatsMade]);
  // What the helpers made shows in this chat's own turns: the person works here, not in the subchats.
  const lifted = useMemo(
    () =>
      liftedByTurn(
        subchatsMade,
        (items ?? []).flatMap((item) =>
          item.kind === 'turn'
            ? [{ key: item.key, startedAt: item.turn.startedAt, endedAt: item.turn.endedAt }]
            : [],
        ),
        new Map(delegated.map((child) => [child.id, child.createdAt])),
      ),
    [subchatsMade, items, delegated],
  );

  // Another agent's card: its chat opens here when it is one of the person's, an answer goes back from this chat.
  const peerActions = useMemo<IPeerActions>(
    () => ({
      chatOf: (ref) => {
        const id = convOfRef(ref);
        return id && conversationsStore.get(id) ? id : null;
      },
      onOpen: (id) => goTo({ kind: ROUTE.chat, id }),
      onReply: (ref, text) => sendPeer(machine, conv, ref, text),
    }),
    [machine, conv],
  );

  // The agent's questions to people (`harnessly ask`) read from this machine's list of asks.
  const askSource = useMemo<IAskSource>(() => ({ machine, conversation: conv }), [machine, conv]);
  // The apps' cards in this feed work beside this chat.
  const appViewHost = useMemo<IAppViewHost>(() => ({ machine, conversation: conv }), [machine, conv]);

  // A chat the hub started for a routine's run: the routines app's cards stand at its head and, once it reported, its end.
  const runChat = useIsRunChat(conv);
  const feedLead = (
    <>
      {lead}
      {runChat && <RoutineStartCard machine={machine} chat={conv} />}
      {!runChat && (
        <DesktopMode
          key={`${machine}/${conv}`}
          machine={machine}
          conversation={conv}
          busy={workingSince !== null}
        />
      )}
    </>
  );

  const metGoal = record?.goal?.status === 'met' ? record.goal : null;
  const goalReached =
    metGoal === null
      ? null
      : {
          text: metGoal.text,
          onContinue: () => settled(setGoal(machine, conv, metGoal.text)),
        };

  return (
    <AttachmentSrc.Provider value={srcOf}>
      <ChatLinks.Provider value={handoff.links}>
        <MessagePictures.Provider value={pictures}>
          <ImageHost.Provider value={imageHost}>
            <MockupHost value={mockupHost}>
              <PeerActions.Provider value={peerActions}>
                <ReplyMachine.Provider value={machine}>
                  <AskSource.Provider value={askSource}>
                    <AppViewHost value={appViewHost}>
                      <RewindActions value={rewindActions}>
                        <DelegatedChats.Provider value={delegated}>
                          <WaitingBelow.Provider value={below}>
                            <SubchatsMade.Provider value={subchatsMade}>
                              <LiftedMade.Provider value={lifted}>
                                <WorkflowRuns value={workflowRuns}>
                                  <Feed
                                    key={machine}
                                    items={items}
                                    lead={feedLead}
                                    placeKey={conv}
                                    onCopyChatLink={() => copyLink(chatUrl(conv))}
                                    onReloadChat={() => hub.reloadConversation(machine, conv)}
                                    failed={notFound || wait.expired || offlineMissing}
                                    failedTitle={offlineMissing ? t('next.offline.chatTitle') : undefined}
                                    failedReason={
                                      offlineMissing
                                        ? t('next.offline.chatBody')
                                        : notFound
                                          ? null
                                          : failedReason
                                    }
                                    onRetryLoad={() => {
                                      if (offlineMissing) {
                                        void checkNet();
                                        return;
                                      }
                                      hub.reloadConversation(machine, conv);
                                      wait.restart();
                                    }}
                                    olderFailed={olderFailed}
                                    hasOlder={before !== null}
                                    loadingOlder={loadingOlder}
                                    catchingUp={catchingUp}
                                    onLoadOlder={onLoadOlder}
                                    reveal={reveal}
                                    onRevealed={doneReveal}
                                    density={density}
                                    offline={connection !== undefined && connection.k !== 'live'}
                                    enterAfter={feed?.subscribedAt ?? openedAt}
                                    machineName={machineView?.machine.name ?? machine}
                                    workingSince={workingSince}
                                    compacting={agentState?.k === 'working' && agentState.compacting}
                                    terminalStop={terminalStop}
                                    goalReached={goalReached}
                                    limit={
                                      <LimitCard
                                        limited={limited}
                                        clock={machineClock}
                                        controls={machineView?.features.includes('auto-continue') ?? false}
                                        onDecide={(action) => settled(decideLimit(machine, conv, action))}
                                      />
                                    }
                                    terminalFailure={
                                      <>
                                        <PostedCards />
                                        <AutomationWidget machine={machine} chat={conv} />
                                        {runChat && <RoutineResultCard machine={machine} chat={conv} />}
                                        <TerminalFailureCard
                                          failure={record?.terminalFailure ?? null}
                                          onChooseTarget={
                                            handoff.handoff ? () => requestContinue(conv) : null
                                          }
                                          onRetry={() => {
                                            const prompt = retryPrompt(items, queue?.items.length ?? 0);
                                            if (prompt) void resend(prompt);
                                            return settled(resumeQueue(machine, conv));
                                          }}
                                        />
                                        {loginLost && provider && (
                                          <ChatLogin
                                            key={loginLost.key}
                                            machine={machine}
                                            provider={provider}
                                            onRetry={
                                              loginLost.prompt
                                                ? () =>
                                                    loginLost.prompt
                                                      ? resend(loginLost.prompt)
                                                      : Promise.resolve()
                                                : null
                                            }
                                          />
                                        )}
                                      </>
                                    }
                                    waiting={
                                      waitingAgents.length > 0
                                        ? { agents: waitingAgents, onOpen: onShowBackground }
                                        : null
                                    }
                                    modelLabel={modelLabel}
                                    onOpenFile={onOpenFile}
                                    onOpenOutput={onOpenOutput}
                                    onReviewMr={(url) => goTo({ kind: ROUTE.review, url, chat: conv })}
                                    inheritedMrs={inherited}
                                    onShareFile={(path) => setSharing({ path, open: true })}
                                    shown={shown}
                                    downloadUrl={(path, output) => downloadUrl(machine, path, output)}
                                    viewUrl={(path, output) => viewUrl(machine, path, output)}
                                    machine={machine}
                                    onOpenRef={
                                      onOpenFile || onOpenRef
                                        ? (kind, label, href) => {
                                            // A chat the answer names opens as its row in the sidebar does.
                                            if (kind === 'chat') goTo({ kind: ROUTE.chat, id: label });
                                            else if (kind === 'file' && !href)
                                              onOpenFile?.(label.replace(/:\d+$/, ''));
                                            else if (kind === 'task' && !href) onOpenRef?.(label, 'task');
                                            else onOpenRef?.(href ?? label);
                                          }
                                        : undefined
                                    }
                                    turnTerminal={turnTerminal}
                                    onLoadSteps={onLoadSteps}
                                    stepsVersion={`${machine}/${conv}/${restored}/${feed?.source ?? ''}`}
                                    onContinueTurn={() =>
                                      resend({ text: t('next.turnEnd.continueText'), attachments: [] })
                                    }
                                    onRetryTurn={(turnId) =>
                                      resend(
                                        turnPrompt.get(turnId) ?? {
                                          text: t('next.turnEnd.continueText'),
                                          attachments: [],
                                        },
                                      )
                                    }
                                    onRetryMessage={(clientId) => settled(retryMessage(clientId))}
                                    onResendMessage={(clientId) => {
                                      resendRefused(clientId);
                                      return Promise.resolve();
                                    }}
                                    onDeleteMessage={(clientId) => {
                                      const m = messagesStore.get(clientId);
                                      if (!m) return Promise.resolve();
                                      return settled(cancelMessage(clientId));
                                    }}
                                    onEditMessage={(clientId) => takeBackMessage(conv, clientId)}
                                    renderGate={renderGate}
                                    onForkTurn={handoff.onForkTurn}
                                    dock={
                                      move.moved ? (
                                        <MovedNote moved={move.moved} onOpen={move.openMoved} />
                                      ) : (
                                        <>
                                          <BeforeTurnGates conv={conv} renderGate={renderGate} />
                                          <ChatDesktopPermissions
                                            key={`permissions:${machine}/${conv}`}
                                            machine={machine}
                                            machineName={machineView?.machine.name ?? machine}
                                            conversation={conv}
                                          />
                                          <ChatDesktopRequests
                                            key={`requests:${machine}/${conv}`}
                                            machine={machine}
                                            conversation={conv}
                                          />
                                          <ChatLiveSession
                                            key={`live:${machine}/${conv}`}
                                            machine={machine}
                                            conversation={conv}
                                          />
                                          <SubagentModel
                                            key={`subagents:${machine}/${conv}`}
                                            machine={machine}
                                            conv={conv}
                                            agents={agents ?? NO_AGENTS}
                                            beat={agentState?.k ?? ''}
                                          />
                                          <ChatDock
                                            conv={conv}
                                            machine={machine}
                                            extra={dockExtra}
                                            handoff={handoff.handoff}
                                          />
                                        </>
                                      )
                                    }
                                  />
                                </WorkflowRuns>
                              </LiftedMade.Provider>
                            </SubchatsMade.Provider>
                          </WaitingBelow.Provider>
                        </DelegatedChats.Provider>
                      </RewindActions>
                    </AppViewHost>
                  </AskSource.Provider>
                </ReplyMachine.Provider>
              </PeerActions.Provider>
            </MockupHost>
          </ImageHost.Provider>
        </MessagePictures.Provider>
      </ChatLinks.Provider>
      {handoff.sheets}
      {move.sheet}
      {connectSheet}
      {sharing && (
        <FileShare
          machine={machine}
          conv={conv}
          path={sharing.path}
          open={sharing.open}
          onClose={() => setSharing({ path: sharing.path, open: false })}
        />
      )}
      <SelBar conv={conv} aside={provider === 'claude'} machine={machine} />
      <AppBackground machine={machine} conversation={conv} apps={record?.apps} />
    </AttachmentSrc.Provider>
  );
};

export default ChatView;
