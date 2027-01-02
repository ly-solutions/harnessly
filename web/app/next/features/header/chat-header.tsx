import { setConversationAutomationResults, setConversationKeepAwake } from '@/next/commands';
import { useConversationOn } from '@/next/stores/conversations';
import { useMachine } from '@/next/stores/machines';
import type { ConvId, Conversation } from '@/next/protocol/v2';
import { useState, type KeyboardEvent } from 'react';
import { openLookEditor } from '@/next/features/looks/store';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import usePendingList, { PENDING } from '@/next/ui/use-pending-list';
import { UI_REQUEST, useUiRequest } from '@/next/stores/ui-requests';
import ChatShareDialog, { type IChatShare } from '@/next/features/chat-share/share-dialog';
import GoalDialog, { type IHeaderGoal } from '@/next/features/header/goal-dialog';
import ChatMenu, { type IChatMenuExtra } from '@/next/features/sidebar/chat-menu';
import ChatsSheet from '@/next/features/header/chats-sheet';
import { useMedia, usePhone } from '@/next/ui/use-media';
import {
  BackgroundButton,
  TerminalButton,
  type IHeaderBackground,
  type IHeaderToggle,
} from '@/next/features/header/header-buttons';
import MachineCard from '@/next/features/sidebar/machine-card';
import {
  type IChatActions,
  type IMachineCard,
  type IMachineChoice,
  type ISidebarChat,
  type ISidebarProject,
} from '@/next/features/sidebar/types';
import '@/next/styles/delegation.css';

/** The machine the window works on, in the header of a chat and of the start page: its card with the load and
 *  what is wrong on hover, the other machines to move to on a click. */
export interface IHeaderMachine {
  /** null while the machines load, or when none is chosen: the card says so and still offers the others. */
  card: IMachineCard | null;
  others: readonly IMachineChoice[];
  onPick?: (id: string) => Promise<void>;
  onManage?: () => void;
  /** Each new value opens the card pinned (the banner's «Подробнее», a notification). */
  reveal?: number;
}

const preferences = (c: Conversation) => [c.machineId, c.keepAwake, c.automationResults];

const MACHINE_KEY = 'machine';

/** A narrow phone: the title takes the bar, only the bell and «⋯» stay beside it, the rest goes into «⋯». */
const NARROW_QUERY = '(max-width: 600px)';

export type { IHeaderBackground };

export interface IChatHeaderProps {
  /** The open chat; null on the greeting (the header keeps only its buttons). */
  chat: ISidebarChat | null;
  projects: readonly ISidebarProject[] | null;
  actions: IChatActions;
  machine: IHeaderMachine;
  drawerOpen: boolean;
  onOpenDrawer: () => void;
  onNewChat?: () => void;
  pane: { open: boolean; onToggle: () => void } | null;
  paneLayout?: 'open' | 'wide';
  /** The running agent's terminal or a separate project shell. */
  terminal: IHeaderToggle | null;
  background: IHeaderBackground | null;
  /** The chat's /goal and how to set it; null for an agent that has no such command. */
  goal?: IHeaderGoal | null;
  /** Where the chat's snapshot is taken; null when sharing is off (beta «chatShare») or the chat has no machine. */
  share?: IChatShare | null;
  /** The chat whose agent delegated this one, before the title as the way back to it; null for any other chat. */
  parent?: { title: string; onOpen: () => void } | null;
  bell: { unread: boolean; open: boolean; onToggle: (anchor: HTMLElement) => void };
  /** The chats a tap on the title offers on a narrow phone («Чаты»); null leaves the title a plain heading. */
  chats?: { list: readonly ISidebarChat[] | null; onOpen: (id: string) => void } | null;
}

/**
 * The window's header: the chat's title is the largest thing in it, then its machine (an icon with a dot, the rest on
 * hover), «⋯» with the chat's actions and the agent's terminal, the right pane, «В фоне» while something runs, the bell.
 * No agent status here: the sidebar row and the timeline say it.
 */
const ChatHeader = ({
  chat,
  projects,
  actions,
  machine,
  drawerOpen,
  onOpenDrawer,
  onNewChat,
  pane,
  paneLayout,
  terminal,
  background,
  goal = null,
  share = null,
  parent = null,
  bell,
  chats = null,
}: IChatHeaderProps) => {
  const narrow = useMedia(NARROW_QUERY);
  // On the greeting there is no «⋯» to take the buttons: they stay where they are.
  const compact = narrow && chat !== null;
  // On the phone the right pane matters more than the bell: the pane's button takes the bell's place and
  // the notifications go into «⋯».
  const phone = usePhone();
  const paneFirst = phone && chat !== null && pane !== null;
  const [chatsOpen, setChatsOpen] = useState(false);
  const { pending, run } = usePendingList();
  const [rename, setRename] = useState<{ value: string; saving: boolean } | null>(null);
  const [goalOpen, setGoalOpen] = useState(false);
  const [shareOpen, setShareOpen] = useState(false);
  // «/goal» in the field opens the same dialog as the menu's item.
  useUiRequest(UI_REQUEST.goal, () => {
    if (goal) setGoalOpen(true);
  });
  const busy = chat ? pending.get(chat.id) : undefined;

  const saveRename = () => {
    if (!chat || !rename || rename.saving) return;
    const title = rename.value.trim();
    const onRename = actions.onRename;
    if (!title || title === chat.title || !onRename) {
      setRename(null);
      return;
    }
    setRename({ value: rename.value, saving: true });
    void run(chat.id, t('next.sidebar.renameFailed'), () => onRename(chat.id, title)).finally(() =>
      setRename(null),
    );
  };

  const onRenameKey = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      saveRename();
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      setRename(null);
    }
  };

  const chatAction = (failure: string, action: (id: string) => Promise<unknown>) => {
    if (chat) void run(chat.id, failure, () => action(chat.id));
  };

  const [pickedMachine, setPickedMachine] = useState<string | null>(null);
  const switching = pending.get(MACHINE_KEY);

  const extras: IChatMenuExtra[] = [];
  const record = useConversationOn((chat?.id as ConvId) ?? null, preferences);
  const own = useMachine(record?.machineId ?? null);
  if (record && own && own.machine.mine !== false && !chat?.gone) {
    const toggle = (command: typeof setConversationKeepAwake, value: boolean) =>
      chatAction(t('next.automation.changeFailed'), async () => {
        const state = await command(record.machineId, record.id, value).done;
        if (state.k === 'failed') throw new Error('conversation preference');
      });
    extras.push({
      key: 'awake',
      icon: 'clock',
      label: t(record.keepAwake ? 'next.automation.sleep' : 'next.automation.awake'),
      onClick: () => toggle(setConversationKeepAwake, !record.keepAwake),
    });
    if (record.machineId !== 'local')
      extras.push({
        key: 'results',
        icon: 'workflow',
        label: t(record.automationResults ? 'next.automation.hide' : 'next.automation.show'),
        onClick: () => toggle(setConversationAutomationResults, !record.automationResults),
      });
  }
  if (phone && terminal)
    extras.push({
      key: 'terminal',
      icon: 'square-terminal',
      label: t(terminal.project ? 'next.term.project' : 'next.term.label'),
      onClick: terminal.onToggle,
    });
  if (background && compact)
    extras.push({
      key: 'layers',
      icon: 'layers',
      label: t('next.header.layers'),
      onClick: background.onToggle,
    });
  if (machine.onManage && compact)
    extras.push({
      key: 'machine',
      icon: 'server',
      label: t('next.header.machine'),
      onClick: machine.onManage,
    });
  if (paneFirst)
    extras.push({
      key: 'bell',
      icon: 'bell',
      label: t('next.header.bell'),
      onClick: () => {
        const anchor = document.querySelector<HTMLElement>('.hx-header__more, .hx-header');
        if (anchor) bell.onToggle(anchor);
      },
    });

  const menu = chat && !rename && busy === undefined && (
    <ChatMenu
      title={chat.title}
      pinned={chat.pinned}
      projectId={chat.projectId}
      projects={projects}
      actions={actions}
      onStartRename={() => setRename({ value: chat.title, saving: false })}
      onLook={() => openLookEditor({ k: 'chat', id: chat.id })}
      onPin={() => {
        const onPin = actions.onPin;
        if (onPin)
          chatAction(chat.pinned ? t('next.sidebar.unpinFailed') : t('next.sidebar.pinFailed'), (id) =>
            onPin(id, !chat.pinned),
          );
      }}
      onMove={(projectId) => {
        const onMove = actions.onMove;
        if (onMove) chatAction(t('next.sidebar.moveFailed'), (id) => onMove(id, projectId));
      }}
      onDelete={() => {
        const onDelete = actions.onDelete;
        if (onDelete) chatAction(t('next.sidebar.deleteFailed'), onDelete);
      }}
      onCopyLink={
        actions.onCopyLink
          ? () => {
              const onCopyLink = actions.onCopyLink;
              if (onCopyLink) chatAction(t('next.sidebar.copyFailed'), onCopyLink);
            }
          : undefined
      }
      onTerminal={!terminal && actions.onTerminal ? () => actions.onTerminal?.(chat.id) : undefined}
      onStopTerminal={
        actions.onStopTerminal && chat.canStopTerminal
          ? () => {
              const onStop = actions.onStopTerminal;
              if (onStop) chatAction(t('next.sidebar.stopTerminalFailed'), onStop);
            }
          : undefined
      }
      onRetitle={() => {
        const onRetitle = actions.onRetitle;
        if (onRetitle) chatAction(t('next.sidebar.retitleFailed'), onRetitle);
      }}
      onFork={
        actions.onFork && chat.canFork
          ? () => {
              const onFork = actions.onFork;
              if (onFork) chatAction(t('next.handoff.forkFailed'), onFork);
            }
          : undefined
      }
      onMerge={actions.onMerge && chat.canMerge ? () => actions.onMerge?.(chat.id) : undefined}
      onContinue={actions.onContinue && chat.canContinue ? () => actions.onContinue?.(chat.id) : undefined}
      onMoveVm={actions.onMoveVm && chat.canMoveVm ? () => actions.onMoveVm?.(chat.id) : undefined}
      onConnect={actions.onConnect && chat.canConnect ? () => actions.onConnect?.(chat.id) : undefined}
      onGoal={goal ? () => setGoalOpen(true) : undefined}
      onShare={share ? () => setShareOpen(true) : undefined}
      extras={extras.length > 0 ? extras : undefined}
      trigger={
        <button
          type="button"
          className="hx-head-btn hx-item__menu hx-header__more"
          aria-label={paneFirst && bell.unread ? t('next.header.bellUnread') : t('next.rowMenu.label')}
        >
          <Icon name="ellipsis" size="sm" />
          {paneFirst && bell.unread && <span className="hx-header__dot" />}
        </button>
      }
    />
  );

  return (
    <header className="hx-header" data-chat-pane={paneLayout} data-busy={busy !== undefined || undefined}>
      <button
        type="button"
        className="hx-head-btn hx-header__menu"
        aria-label={t('next.header.openMenu')}
        aria-expanded={drawerOpen}
        onClick={onOpenDrawer}
      >
        <Icon name="menu" />
      </button>

      <div className="hx-header__title hx-enter" data-enter="down" data-eb="300">
        {chat && rename && (
          <input
            className="hx-item__rename hx-header__rename"
            type="text"
            autoComplete="off"
            aria-label={t('next.chatRow.renameLabel')}
            autoFocus
            value={rename.value}
            disabled={rename.saving}
            onFocus={(event) => event.currentTarget.select()}
            onChange={(event) => setRename({ value: event.target.value, saving: false })}
            onKeyDown={onRenameKey}
            onBlur={saveRename}
          />
        )}
        {chat && !rename && parent && (
          <button
            type="button"
            className="hx-header__parent"
            title={t('next.delegation.from', { title: parent.title })}
            aria-label={t('next.delegation.from', { title: parent.title })}
            onClick={parent.onOpen}
          >
            <span className="hx-header__parent-name">{parent.title}</span>
            <Icon name="chevron-right" size="sm" className="hx-header__parent-sep" />
          </button>
        )}
        {chat && !rename && compact && chats && (
          <button
            type="button"
            className="hx-header__switch"
            aria-haspopup="dialog"
            aria-expanded={chatsOpen}
            aria-label={`${chat.title} · ${t('next.header.switchChat')}`}
            onClick={() => setChatsOpen(true)}
          >
            <h1 className="hx-header__name">{chat.title}</h1>
            <Icon name="chevron-down" size="sm" className="hx-header__switch-chev" />
          </button>
        )}
        {chat && !rename && !(compact && chats) && (
          <h1 className="hx-header__name" title={chat.title}>
            {chat.title}
          </h1>
        )}
        {chat && busy !== undefined && (
          <i
            className="hx-icon hx-header__busy"
            data-i="loader-circle"
            data-size="sm"
            role="img"
            aria-label={busy === PENDING.slow ? t('next.chatRow.slow') : t('next.chatRow.busy')}
          />
        )}
        {!compact && menu}
      </div>

      {/* The machine always shows (HRN-870), with all about it in its card (HRN-891): on a chat and on the start page;
          on a narrow phone it is an item of «⋯». */}
      {!compact && (
        <div className="hx-headmach-card">
          <MachineCard
            machine={machine.card}
            others={machine.others}
            switching={switching && pickedMachine ? { id: pickedMachine, pending: switching } : null}
            onPick={
              machine.onPick
                ? (id) => {
                    const pick = machine.onPick;
                    if (!pick) return;
                    setPickedMachine(id);
                    void run(MACHINE_KEY, t('next.sidebar.machineFailed'), () => pick(id));
                  }
                : undefined
            }
            onManage={machine.onManage}
            reveal={machine.reveal}
          />
        </div>
      )}

      <span className="hx-spacer" />

      {/* The buttons hang on the window's right edge: when the sidebar slides, they stay (use-side-motion.ts). */}
      <div className="hx-header__end">
        {terminal && !compact && !pane?.open && <TerminalButton terminal={terminal} />}

        {pane && !compact && !paneFirst && !pane.open && (
          <button
            type="button"
            className="hx-head-btn hx-tipped hx-header__tools"
            aria-pressed={pane.open}
            aria-label={t('next.header.pane')}
            onClick={pane.onToggle}
          >
            <Icon name="panel-right" size="sm" />
            <span className="hx-tip" data-pos="below" data-align="end">
              {t('next.header.pane')}
              <kbd>⌥</kbd>
              <kbd>⌘</kbd>
              <kbd>S</kbd>
            </span>
          </button>
        )}

        {chat && !compact && onNewChat && (
          <button
            type="button"
            className="hx-head-btn hx-header__new"
            aria-label={t('next.sidebar.newChat')}
            title={t('next.sidebar.newChat')}
            onClick={onNewChat}
          >
            <Icon name="square-pen" />
          </button>
        )}

        {background && !compact && !pane?.open && <BackgroundButton background={background} />}

        {paneFirst && pane && (
          <button
            type="button"
            className="hx-head-btn hx-header__tools"
            aria-pressed={pane.open}
            aria-label={t('next.header.pane')}
            onClick={pane.onToggle}
          >
            <Icon name="panel-right" />
          </button>
        )}
        {!paneFirst && (
          <button
            type="button"
            className="hx-head-btn hx-header__bell"
            aria-expanded={bell.open}
            aria-label={bell.unread ? t('next.header.bellUnread') : t('next.header.bell')}
            onClick={(event) => bell.onToggle(event.currentTarget)}
          >
            <Icon name="bell" />
            {bell.unread && <span className="hx-header__dot" />}
          </button>
        )}
        {compact && menu}
      </div>
      {chats && (
        <ChatsSheet
          open={chatsOpen}
          onClose={() => setChatsOpen(false)}
          chats={chats.list}
          currentId={chat?.id ?? null}
          onOpen={chats.onOpen}
        />
      )}
      {share && <ChatShareDialog open={shareOpen} share={share} onClose={() => setShareOpen(false)} />}
      {goal && <GoalDialog open={goalOpen} goal={goal} onClose={() => setGoalOpen(false)} />}
    </header>
  );
};

export default ChatHeader;
