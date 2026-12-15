// The chat's right column: Claude's recap of the session, the pictures the agent looked at (ConvSnapshot.shots) and its
// background tasks (ConvSnapshot.background and its events, and the conversation's recap). It is open by itself while there is something in it, there is room for it beside
// the chat's column (the left sidebar takes its width off the stage, so it counts too) and the right pane is shut.
// The pane opening always takes it away, even when the person had opened it; the pane shutting gives back what the room
// says. The header's button shows it or folds it, and a fold stays until the chat is changed. A stop goes to the
// runtime as bg.stop and waits for it.
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useCodeAsks } from '@/next/bindings/code-asks';
import { settled } from '@/next/bindings/outcome';
import { stopBackground } from '@/next/commands';
import BackgroundPanel from '@/next/features/background/background-panel';
import { cancelCode, isSafeRefusal, putCode, type ICodeAsk } from '@/next/features/safe/api';
import CodeAsks, { CODE_EXIT_MS, CODE_SENT, type TCodeSent } from '@/next/features/safe/code-asks';
import { useRailRoom } from '@/next/features/background/rail-room';
import type { IHeaderBackground } from '@/next/features/header/chat-header';
import { machineApi } from '@/next/core/net/machine';
import type { BackgroundTask, ConvId, MachineId, Shot, TurnOutput } from '@/next/protocol/v2';
import { useBackground, useShots } from '@/next/stores/conversation';
import { useConversation } from '@/next/stores/conversations';
import { usePresentFlag } from '@/next/ui/presence';
import { LEAVE_MS } from '@/next/features/notifications/motion';
import { toast } from '@/next/ui/toast';
import { usePhone } from '@/next/ui/use-media';
import NoteAnswer, { NEWS_KINDS } from '@/next/bindings/note-answer';
import NoticeStack from '@/next/features/smart-notice/stack';
import { SMART_KIND } from '@/next/features/smart-notice/smart-notice';
import MachineDrop from '@/next/bindings/machine-drop';
import SideWidgetsBinding from '@/next/bindings/side-widgets';
import ChatDocs from '@/next/bindings/chat-docs';
import RoutineWidgets from '@/next/features/app-views/routines-app/widgets';
import { askDropBack, dismissDrops, useDrops, type IDrop } from '@/next/stores/smart-drops';
import type { IFolderSuggest } from '@/next/features/folder-suggest/use-folder-suggestion';
import { dropNotices, isNews } from '@/next/stores/notices';
import { t } from '@/next/i18n';

/** What is answered right in its card: a question's options, a permission's buttons (the rest opens its chat or the
 *  smart notice). */
/** The column's own exit (styles/background.css, .hx-side). */
const SIDE_EXIT_MS = 200;

const NO_FOLDER: IFolderSuggest = { pending: false, node: null };

const IN_PLACE: ReadonlySet<string> = new Set([
  SMART_KIND.question,
  SMART_KIND.permission,
  SMART_KIND.plan,
  ...NEWS_KINDS,
]);

/** Takes cards off the stack: what waits stays in the centre, the news of a chat is read and goes from the store too. */
const dismissNotes = (keys: readonly string[]): void => {
  dismissDrops(keys);
  const gone = new Set(keys);
  dropNotices((n) => gone.has(n.key) && isNews(n));
};

export const useChatBackground = (
  conv: ConvId | null,
  machine: MachineId | null,
  now: number,
  onOpenChat: (id: string) => void,
  /** Opens a thing of the chat in the pane: a row of «Документы». */
  onOpenOutput?: (output: TurnOutput) => void,
  /** The folder's offer for this chat (features/folder-suggest): a notice of the column's own. */
  folder: IFolderSuggest = NO_FOLDER,
): { header: IHeaderBackground | null; panel: React.ReactNode; show: () => void } => {
  const tasks = useBackground(conv);
  const recap = useConversation(conv)?.recap ?? null;
  const shots = useShots(conv);
  // What the person asked of the column by the header's button: null leaves it to the room there is. It holds in every
  // chat and after a reload until the button is pressed again: the widgets stay while they are on.
  const [asked, setAskedState] = useState<{ shown: boolean } | null>(readAsked);
  const setAsked = useCallback((next: { shown: boolean } | null) => {
    setAskedState(next);
    writeAsked(next);
  }, []);
  const [rail, setRail] = useState<HTMLElement | null>(null);
  const [stopping, setStopping] = useState<ReadonlySet<string>>(() => new Set());
  const { room, pane } = useRailRoom(rail);
  const codeAsks = useCodeAsks(machine);
  // Only this chat's commands: a code is typed where its agent works.
  const codes = conv ? codeAsks.asks.filter((a) => a.conv === conv) : [];
  // The column stays while the last card folds away, then leaves with it.
  const codesMounted = usePresentFlag(codes.length > 0, CODE_EXIT_MS * 2).mounted;
  // What waits and was put away from the smart notice stands here as a stack, whichever chat it is of; the machine's
  // card stands apart, under the column, not among the chats.
  const all = useDrops();
  const drops = useMemo(() => all.filter((d) => d.item.kind !== SMART_KIND.machine), [all]);
  const machineDrops = useMemo(() => all.filter((d) => d.item.kind === SMART_KIND.machine), [all]);
  // The last card answered elsewhere flies off before the stack (and the column it keeps) goes.
  const dropsMounted = usePresentFlag(drops.length > 0, LEAVE_MS).mounted;
  const machineMounted = usePresentFlag(machineDrops.length > 0, LEAVE_MS).mounted;
  // Stable: each card reads its own chat (note-answer.tsx), so an update of any chat draws no card of the stack again.
  const renderAnswer = useCallback(
    (drop: IDrop) =>
      drop.item.chatId && IN_PLACE.has(drop.item.kind) ? (
        <NoteAnswer key={drop.item.key} item={drop.item} onOpenChat={onOpenChat} />
      ) : null,
    [onOpenChat],
  );
  // The machine's card says what is wrong right where it stands: no flight into the smart notice for the details.
  const renderMachine = useCallback(
    (drop: IDrop) => (drop.item.machine ? <MachineDrop machine={drop.item.machine} /> : null),
    [],
  );
  const phone = usePhone();
  // The island holds what is about the chat itself; the notices (the folder's offer, what waits in other chats) are
  // cards of their own beside it, and either one gives the column its reason to show.
  const islandHas = tasks.length > 0 || recap !== null || (shots?.length ?? 0) > 0 || codesMounted;
  const notesHas = dropsMounted || folder.pending;
  const has = islandHas || notesHas;
  // The person's ask holds in the room it was made in. When the column loses its room beside the chat (the pane opens,
  // the sidebar opens, the window narrows), it steps aside instead of standing over the feed's text, and comes back as
  // asked when the room returns; the button opens it over the chat again. A page that opens without room
  // starts aside too: what was asked in another room is no ask here. This runs in render, once per change.
  const roomy = room && !pane;
  const [roomyWas, setRoomyWas] = useState(roomy);
  const [aside, setAside] = useState(!roomy);
  if (roomy !== roomyWas) {
    setRoomyWas(roomy);
    setAside(!roomy);
  }
  const override = aside ? null : (asked?.shown ?? null);
  // On its own the column is open when it has room and the pane is shut, and whenever a command waits for a code.
  // A drop does not open it by itself where there is no room beside the chat or the pane is open: the column would stand
  // over the feed's text. There the header's button says it (and a notice still reaches the notification centre).
  const auto = roomy || codes.length > 0;
  const shown = has && (override ?? auto);
  // A chat with nothing for the column takes it away with its slide and fade (data-shown), not from one frame to the next.
  const hasMounted = usePresentFlag(has, SIDE_EXIT_MS).mounted;
  // The person's widgets stand under the column on a computer, where it has room beside the chat and the pane
  // is shut, or where the person opened them by the header's button; on a phone there is no room beside the chat (the limits are on the model's pill there). Away, they are not
  // drawn at all: no frame, no ask.
  const widgetsWanted = !phone && conv !== null && machine !== null;
  const widgetsShown = widgetsWanted && !pane && (override ?? room);
  // A chat with nothing for the column but the widgets: the header's button folds and unfolds them.
  const open = has ? shown : widgetsShown;
  const widgetsMounted = usePresentFlag(widgetsShown, SIDE_EXIT_MS).mounted;
  // Where the column has no room beside the chat, the widgets the button opened stand at the button over the feed's
  // edge. They stay there until the button folds them: a click elsewhere or on a card does not.
  const widgetsPop = widgetsShown && !room;
  // What the button asks for: what the room already says is no ask at all, so the column keeps following the room.
  const toggle = () => {
    const next = !open;
    setAside(false);
    setAsked(next === (has ? auto : roomy) ? null : { shown: next });
  };

  useEffect(() => {
    if (!shown || !notesHas || roomy || phone || codes.length > 0) return;
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      setAside(true);
      setAsked(null);
    };
    document.addEventListener('keydown', escape);
    return () => document.removeEventListener('keydown', escape);
  }, [shown, notesHas, roomy, phone, codes.length, setAsked]);

  const onStop = (task: BackgroundTask) => {
    if (!conv || !machine) return;
    setStopping((s) => new Set(s).add(task.id));
    void settled(stopBackground(machine, conv, task.id))
      .catch((error: Error) => toast(t('next.bg.stopFailed'), { tone: 'error', description: error.message }))
      .finally(() =>
        setStopping((s) => {
          const next = new Set(s);
          next.delete(task.id);
          return next;
        }),
      );
  };

  // One function per chat: the column keeps the last chat's pictures with their own addresses while they fade out.
  const shotSrc = useCallback(
    (shot: Shot): string =>
      conv && machine
        ? machineApi(machine).http(`/conversations/${conv}/shot?id=${encodeURIComponent(shot.id)}`)
        : '',
    [conv, machine],
  );

  const header: IHeaderBackground | null =
    conv && (has || widgetsWanted)
      ? {
          running: tasks.filter((x) => x.status === 'running').length,
          total: tasks.length,
          recap: recap !== null,
          waits: drops.length > 0,
          folder: folder.pending,
          widgets: !has,
          docked: !has && room,
          open,
          onToggle: toggle,
        }
      : null;

  const putOne = async (ask: ICodeAsk, code: string): Promise<TCodeSent> => {
    if (!machine) return CODE_SENT.failed;
    const res = await putCode(machine, ask.id, code);
    if (!('ok' in res)) return CODE_SENT.failed;
    if (!isSafeRefusal(res.value)) return CODE_SENT.ok;
    if (res.value.refused === 'not-found') return CODE_SENT.gone;
    return res.value.refused === 'bad-code' ? CODE_SENT.bad : CODE_SENT.failed;
  };

  const panel =
    hasMounted || machineMounted || widgetsWanted ? (
      <BackgroundPanel
        ref={setRail}
        chat={conv}
        tasks={tasks}
        recap={recap}
        shots={shots}
        shotSrc={shotSrc}
        // On a phone the sheet is the island and holds the notices; on a computer the island has its own reason.
        shown={phone ? shown : shown && islandHas}
        notesShown={shown}
        notesCount={drops.length + (folder.pending ? 1 : 0)}
        notes={
          notesHas ? (
            <>
              {folder.node}
              <NoticeStack
                drops={drops}
                now={now}
                label={t('next.notes.title')}
                icon="bell"
                onBack={askDropBack}
                onOpenChat={onOpenChat}
                onDismiss={dismissNotes}
                renderAnswer={renderAnswer}
                inPlace={(drop) => IN_PLACE.has(drop.item.kind)}
              />
            </>
          ) : null
        }
        now={now}
        stopping={stopping}
        onStop={onStop}
        onHide={shown ? toggle : undefined}
        below={
          machineMounted || widgetsMounted ? (
            <>
              {machineMounted && (
                <NoticeStack
                  drops={machineDrops}
                  now={now}
                  label={t('next.smart.stack.machine')}
                  onBack={askDropBack}
                  onDismiss={dismissDrops}
                  renderAnswer={renderMachine}
                />
              )}
              {widgetsMounted && machine && (
                <div className="hx-wgs-wrap" data-shown={widgetsShown} data-pop={widgetsPop || undefined}>
                  {conv && onOpenOutput && <ChatDocs machine={machine} conv={conv} onOpen={onOpenOutput} />}
                  {conv && <RoutineWidgets machine={machine} chat={conv} />}
                  <SideWidgetsBinding machine={machine} chat={conv} onOpenChat={onOpenChat} />
                </div>
              )}
            </>
          ) : null
        }
        codes={
          <>
            <CodeAsks
              asks={codes}
              now={now}
              skew={codeAsks.skew}
              onPut={putOne}
              onCancel={async (ask) => {
                if (machine) await cancelCode(machine, ask.id);
              }}
              onDone={(ask) => codeAsks.drop(ask.id)}
            />
          </>
        }
      />
    ) : null;

  return { header, panel, show: () => setAsked({ shown: true }) };
};

/** Where the button's ask is kept for the next visit; storage that is off or full only forgets it. */
const ASKED_KEY = 'hx.widgets.asked';

function readAsked(): { shown: boolean } | null {
  try {
    const v = window.localStorage.getItem(ASKED_KEY);
    return v === '1' ? { shown: true } : v === '0' ? { shown: false } : null;
  } catch {
    return null;
  }
}

function writeAsked(next: { shown: boolean } | null) {
  try {
    if (next === null) window.localStorage.removeItem(ASKED_KEY);
    else window.localStorage.setItem(ASKED_KEY, next.shown ? '1' : '0');
  } catch {
    // Private mode or full storage: the ask lasts for this page only.
  }
}
