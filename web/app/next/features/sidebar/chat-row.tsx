import { formatWhen } from '@/next/i18n/format';
import { nativeShellNow } from '@/next/lib/native/native';
import { toast } from '@/next/ui/toast';
import { archiveAction, changeMark, Snooze, wakeLabel } from './inbox-actions';
import { isGone } from './inbox-state';
import ChatOffline from '@/next/features/sidebar/chat-offline';
import type { ConvId } from '@/next/protocol/v2';
import { memo, useRef, useState, type KeyboardEvent } from 'react';
import { openLookEditor } from '@/next/features/looks/store';
import Icon from '@/next/ui/icon';
import { menuPointOf, wantsSystemMenu, type IMenuPoint } from '@/next/ui/context-menu';
import { t } from '@/next/i18n';
import { PENDING, type TPending } from '@/next/ui/use-pending-list';
import ChatMenu, { type IChatMenuProps } from '@/next/features/sidebar/chat-menu';
import { statusLookOf } from '@/next/features/sidebar/status';
import { CHAT_STATUS, type ISidebarChat } from '@/next/features/sidebar/types';
import { useVoiceLookOf, VOICE_LOOK, type TVoiceLook } from '@/next/features/voice-live/field';
import MiniWave from '@/next/features/voice-live/mini-wave';
import VoiceHead, { HEAD } from '@/next/features/voice-live/voice-head';
import { useVoiceMascot } from '@/next/stores/me';
import { PRESENCE, usePresence } from '@/next/ui/presence';

/** The talk's mark leaves the row in this long (hx-voice-row-out). */
const VOICE_ROW_EXIT_MS = 300;
export const HEAD_OF_LOOK = {
  [VOICE_LOOK.speak]: HEAD.speak,
  [VOICE_LOOK.listen]: HEAD.listen,
  [VOICE_LOOK.think]: HEAD.think,
};

/** The talk going on in this chat («Голос — в другом чате»): the row is lit with the accent, the voice's head
 *  stands before the title and a small wave at the end; it all fades out when the talk ends. */
export const useRowVoice = (conv: string): { look: TVoiceLook; closing: boolean } | null => {
  const { value, state } = usePresence(useVoiceLookOf(conv), VOICE_ROW_EXIT_MS);
  return value ? { look: value, closing: state === PRESENCE.closing } : null;
};

export const ROW_VARIANT = { item: 'item', kid: 'kid', pinned: 'pinned', delegated: 'delegated' } as const;
export type TRowVariant = (typeof ROW_VARIANT)[keyof typeof ROW_VARIANT];

const ROW_CLASS: Record<TRowVariant, string> = {
  item: 'hx-item',
  kid: 'hx-item hx-nav__kid',
  pinned: 'hx-item hx-pinned',
  delegated: 'hx-item hx-item--delegated',
};

/** The rename field: its own text while it is open, saved on Enter or when it loses focus, dropped on Escape. */
export const RenameField = ({
  title,
  saving,
  label = t('next.chatRow.renameLabel'),
  onDone,
}: {
  title: string;
  saving: boolean;
  /** What the field is called for a screen reader. */
  label?: string;
  onDone: (title: string | null) => void;
}) => {
  const [original] = useState(title);
  const [value, setValue] = useState(title);
  const finished = useRef(false);
  const commit = (cancel = false) => {
    // Disabling or removing a focused field can blur it in the same turn as Enter or Escape.
    if (finished.current || saving) return;
    finished.current = true;
    const next = value.trim();
    // An untouched field must not undo another device's rename while it was open.
    onDone(!cancel && next && next !== original && next !== title ? next : null);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Enter') {
      event.preventDefault();
      commit();
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      commit(true);
    }
  };
  return (
    <input
      className="hx-item__rename"
      type="text"
      autoComplete="off"
      aria-label={label}
      // The field opens on a click of «Переименовать»: focus goes to it as the menu goes away.
      autoFocus
      value={value}
      disabled={saving}
      onFocus={(event) => event.currentTarget.select()}
      onChange={(event) => setValue(event.target.value)}
      onKeyDown={onKeyDown}
      onBlur={() => commit()}
    />
  );
};

/** What a row does with its chat; one stable object for the whole list, so a row redraws only when its chat does. */
export interface IRowHandlers {
  open: (id: string) => void;
  renameStart: (id: string) => void;
  renameEnd: (chat: ISidebarChat, title: string | null) => void;
  pin: (chat: ISidebarChat) => void;
  move: (id: string, projectId: string | null) => void;
  remove: (id: string) => void;
  /** A chat into the favorites, in a group or (null) ungrouped. */
  place: (chat: ISidebarChat, groupId: string | null) => void;
  /** A favorite one place up (-1) or down (1). */
  shift: (chat: ISidebarChat, direction: -1 | 1) => void;
  copyLink: ((id: string) => void) | undefined;
  openInNewTab: ((id: string) => void) | undefined;
  terminal: ((id: string) => void) | undefined;
  stopTerminal: ((id: string) => void) | undefined;
  fork: ((id: string) => void) | undefined;
  continueIn?: ((id: string) => void) | undefined;
  moveVm?: ((id: string) => void) | undefined;
  connect?: ((id: string) => void) | undefined;
  /** Shows or hides the chats a chat delegated. */
  toggleKids?: (id: string) => void;
}

export const RENAME = { off: 'off', editing: 'editing', saving: 'saving' } as const;
export type TRename = (typeof RENAME)[keyof typeof RENAME];

/**
 * The row's menu is mounted on demand: a list of a hundred chats does not carry a hundred menus. A mouse arms it on
 * hover, so the click lands on the real trigger; a tap or a key presses a plain «…» that mounts the menu open.
 */
const MENU_MOUNT = { none: 'none', ready: 'ready', open: 'open' } as const;
type TMenuMount = (typeof MENU_MOUNT)[keyof typeof MENU_MOUNT];

/** Where a favorite chat stands: its group (null: ungrouped) and whether it can go up or down in that place. */
export interface IFavSlot {
  groupId: string | null;
  prev: boolean;
  next: boolean;
}

export interface IChatRowProps {
  chat: ISidebarChat;
  variant: TRowVariant;
  current: boolean;
  /** An action of this row waits for the server. */
  pending: TPending | undefined;
  /** It came in after the list was drawn: it slides in. */
  fresh: boolean;
  rename: TRename;
  projects: IChatMenuProps['projects'];
  actions: IChatMenuProps['actions'];
  /** The groups of the favorites, for «Избранное» of the menu. */
  favGroups: IChatMenuProps['favGroups'];
  /** Set on a favorite chat: it takes drops and its menu can move it. */
  slot: IFavSlot | null;
  handlers: IRowHandlers;
  /** Its place in the sidebar's entrance: the group's delay and the index in its cascade. */
  enter?: IRowEnter;
  /** Set on a chat that delegated chats: whether they show under it. */
  kidsOpen?: boolean;
  /** The inbox names where the chat lives (its project or app) after the title; absent elsewhere. */
  tag?: string;
  inboxNow?: number;
  stored?: 'later' | 'archived';
  wake?: number;
  due?: boolean;
}

export interface IRowEnter {
  base: string;
  index: number;
}

/**
 * One chat of the sidebar: the title opens it; the end cell holds the agent's status and, on hover, «…» in its
 * place. On a touch screen a tap on the status opens the menu. A busy row dims and spins until the server answers.
 */
const ChatRow = ({
  chat,
  variant,
  current,
  pending,
  fresh,
  rename,
  projects,
  actions,
  favGroups,
  slot,
  handlers,
  enter,
  kidsOpen,
  tag,
  inboxNow,
  stored,
  wake,
  due,
}: IChatRowProps) => {
  const [snooze, setSnooze] = useState(0);
  const inbox = inboxNow !== undefined;
  // A chat that cannot go on is in the archive by itself: there is no bringing it back.
  const gone = isGone(chat) && stored !== 'later' && !due;
  const archive = gone ? null : archiveAction(chat, inbox, !!stored);
  const [menuOpen, setMenuOpen] = useState(false);
  const [menuMount, setMenuMount] = useState<TMenuMount>(MENU_MOUNT.none);
  /** A right click opened the menu at this point; null when «…» did. */
  const [menuAt, setMenuAt] = useState<IMenuPoint | null>(null);
  const look = chat.status === CHAT_STATUS.none ? null : statusLookOf(chat.status, chat);
  const busy = pending !== undefined;
  const said = gone ? t('next.sidebar.inbox.gone') : (chat.waitsFor ?? look?.label);
  const label = pending === PENDING.slow ? t('next.chatRow.slow') : said;
  const { copyLink, openInNewTab, terminal, stopTerminal, fork, continueIn, moveVm, connect } = handlers;
  const showMenu = !busy && rename === RENAME.off;
  const rowTitle = chat.launch && !chat.launch.named ? chat.launch.model : chat.title;
  const rowClass = enter ? `${ROW_CLASS[variant]} hx-enter` : ROW_CLASS[variant];
  const voice = useRowVoice(chat.id);
  const mascot = useVoiceMascot();

  return (
    <div
      className={fresh ? `${ROW_CLASS[variant]} hx-slot-in` : rowClass}
      data-enter={enter && !fresh ? 'up' : undefined}
      data-eb={enter && !fresh ? enter.base : undefined}
      data-i={enter && !fresh ? Math.min(enter.index, 24) : undefined}
      data-status={chat.status}
      data-voice={voice ? (voice.closing ? 'out' : 'on') : undefined}
      data-terminal={chat.terminal ? undefined : 'off'}
      data-chat={chat.id}
      data-inbox-row={inbox || undefined}
      data-snoozing={!!snooze || undefined}
      data-launch={chat.launch ? '' : undefined}
      data-busy={busy || undefined}
      data-slow={pending === PENDING.slow || undefined}
      data-menu={menuOpen || undefined}
      data-drag={busy ? undefined : 'chat'}
      data-drag-id={busy ? undefined : chat.id}
      data-flip={slot ? chat.id : undefined}
      data-drop={slot ? 'chat' : undefined}
      data-drop-id={slot ? chat.id : undefined}
      aria-current={current ? 'page' : undefined}
      aria-busy={busy || undefined}
      onPointerEnter={(event) => {
        if (event.pointerType === 'mouse' && menuMount === MENU_MOUNT.none) setMenuMount(MENU_MOUNT.ready);
      }}
      onContextMenu={(event) => {
        // A held finger is the list's (it carries the row, or opens the menu when let go where it was).
        if (!showMenu || event.defaultPrevented || wantsSystemMenu(event.target, false)) return;
        event.preventDefault();
        if ((event.nativeEvent as Partial<PointerEvent>).pointerType === 'touch') return;
        setMenuAt(menuPointOf(event));
        setMenuMount(MENU_MOUNT.open);
        setMenuOpen(true);
      }}
    >
      {/* The folded rail shows this mark at the title's place: same row, same height, so a chat never moves on fold. */}
      <span className="hx-item__mark" aria-hidden="true">
        <span className="hx-mono">{chat.title.slice(0, 1).toUpperCase()}</span>
        {look && (
          <span className="hx-item__badge">
            <i
              className="hx-icon hx-chat-status"
              data-i={look.icon}
              data-size="sm"
              data-status={chat.status}
            />
          </span>
        )}
      </span>
      {rename === RENAME.off ? (
        <button
          type="button"
          className="hx-item__open"
          data-tip={[chat.title, label, chat.hub].filter(Boolean).join(' · ')}
          onClick={() => {
            if (due) changeMark(chat.id, 0);
            handlers.open(chat.id);
          }}
        >
          {voice && (
            <span className="hx-item__voice-head">
              <VoiceHead state={HEAD_OF_LOOK[voice.look]} kind={mascot} />
            </span>
          )}
          {inbox ? (
            <span className="hx-inbox-copy">
              <span className="hx-inbox-line">
                <span className="hx-item__title">{rowTitle}</span>
                <span className="hx-inbox-time">
                  {formatWhen(Math.max(chat.lastActivityAt, chat.lastPromptAt), inboxNow)}
                </span>
              </span>
              <span className="hx-inbox-line hx-inbox-detail">
                {chat.hub && <span className="hx-item__hub">{chat.hub}</span>}
                {tag && <span className="hx-item__tag">{tag}</span>}
                <span className="hx-item__title">
                  {wake
                    ? wakeLabel(wake)
                    : due
                      ? t('next.sidebar.inbox.due')
                      : (label ?? chat.preview ?? t('next.sidebar.inbox.idle'))}
                </span>
              </span>
            </span>
          ) : (
            <>
              <span className="hx-item__title">{rowTitle}</span>
              {chat.hub && <span className="hx-item__hub">{chat.hub}</span>}
            </>
          )}
        </button>
      ) : (
        <RenameField
          title={chat.title}
          saving={rename === RENAME.saving}
          onDone={(title) => handlers.renameEnd(chat, title)}
        />
      )}
      {kidsOpen !== undefined && rename === RENAME.off && (
        <button
          type="button"
          className="hx-item__fold"
          aria-expanded={kidsOpen}
          aria-label={kidsOpen ? t('next.sidebar.hideDelegated') : t('next.sidebar.showDelegated')}
          title={kidsOpen ? t('next.sidebar.hideDelegated') : t('next.sidebar.showDelegated')}
          onClick={() => handlers.toggleKids?.(chat.id)}
        >
          <Icon name="chevron-right" size="sm" />
        </button>
      )}
      {/* In the folders the archive is an item of «…»: a button of its own came up under the pointer and took clicks
          meant for the chat. The inbox keeps its quick «settle» and «snooze», an archived row its «restore». */}
      {showMenu && archive && variant !== ROW_VARIANT.delegated && (inbox || stored) && (
        <span className="hx-inbox-actions">
          {inbox && !stored && <Snooze id={chat.id} open={snooze} setOpen={setSnooze} />}
          <button
            type="button"
            data-settle=""
            title={archive.label}
            aria-label={archive.label}
            onClick={archive.onClick}
          >
            <Icon name={archive.icon} size="sm" />
          </button>
        </span>
      )}
      <span className="hx-item__end">
        <ChatOffline conv={chat.id as ConvId} />
        {voice && <MiniWave look={voice.look} />}
        {showMenu && menuMount === MENU_MOUNT.none && (
          <button
            type="button"
            className="hx-item__more hx-item__menu"
            aria-label={t('next.rowMenu.label')}
            aria-haspopup="menu"
            onClick={() => {
              setMenuMount(MENU_MOUNT.open);
              setMenuOpen(true);
            }}
          >
            <Icon name="ellipsis" size="sm" />
          </button>
        )}
        {showMenu && menuMount !== MENU_MOUNT.none && (
          <ChatMenu
            key={menuAt ? `at:${menuAt.x}:${menuAt.y}` : 'more'}
            at={menuAt}
            onClosed={() => setMenuAt(null)}
            defaultOpen={menuMount === MENU_MOUNT.open}
            title={chat.title}
            pinned={chat.pinned}
            projectId={chat.projectId}
            projects={projects}
            actions={chat.projectsElsewhere ? { ...actions, onMove: undefined } : actions}
            machine={chat.machine}
            favGroups={favGroups}
            slot={slot}
            onStartRename={() => {
              // The menu goes with the rename field (it is not drawn while the field is): it must not come back
              // open, nor leave its row marked as holding a menu, when the field is done.
              setMenuMount(MENU_MOUNT.none);
              setMenuOpen(false);
              setMenuAt(null);
              handlers.renameStart(chat.id);
            }}
            extras={[
              ...(nativeShellNow()?.has('desktop.control')
                ? [
                    {
                      key: 'window',
                      icon: 'app-window',
                      label: t('next.rowMenu.openInWindow'),
                      onClick: () => {
                        const split = chat.id.indexOf('~');
                        const args =
                          split < 0
                            ? { chat: chat.id }
                            : { server: chat.id.slice(0, split), chat: chat.id.slice(split + 1) };
                        void nativeShellNow()
                          ?.call('desktop.call', { op: 'chat.window', args })
                          .catch(() => toast(t('next.desktopSidebar.callFailed'), { tone: 'error' }));
                      },
                    },
                  ]
                : []),
              ...(variant === ROW_VARIANT.delegated || !archive ? [] : [archive]),
            ]}
            onPin={() => handlers.pin(chat)}
            onLook={() => openLookEditor({ k: 'chat', id: chat.id })}
            onPlace={(groupId) => handlers.place(chat, groupId)}
            onShift={(direction) => handlers.shift(chat, direction)}
            onMove={(projectId) => handlers.move(chat.id, projectId)}
            onDelete={() => handlers.remove(chat.id)}
            onCopyLink={copyLink ? () => copyLink(chat.id) : undefined}
            onOpenInNewTab={openInNewTab ? () => openInNewTab(chat.id) : undefined}
            onTerminal={terminal ? () => terminal(chat.id) : undefined}
            onStopTerminal={stopTerminal && chat.canStopTerminal ? () => stopTerminal(chat.id) : undefined}
            onFork={fork && chat.canFork ? () => fork(chat.id) : undefined}
            onContinue={continueIn && chat.canContinue ? () => continueIn(chat.id) : undefined}
            onMoveVm={moveVm && chat.canMoveVm ? () => moveVm(chat.id) : undefined}
            onConnect={connect && chat.canConnect ? () => connect(chat.id) : undefined}
            onOpenChange={(open) => {
              setMenuOpen(open);
              // Opened by a tap, it opened once: coming back after a rename or an action it stays shut.
              if (!open) setMenuMount((now) => (now === MENU_MOUNT.open ? MENU_MOUNT.ready : now));
            }}
            trigger={
              <button
                type="button"
                className="hx-item__more hx-item__menu"
                aria-label={t('next.rowMenu.label')}
              >
                <Icon name="ellipsis" size="sm" />
              </button>
            }
          />
        )}
        {busy && (
          <i
            className="hx-icon hx-chat-status"
            data-i="loader-circle"
            data-size="sm"
            data-status="busy"
            role="img"
            aria-label={label ?? t('next.chatRow.busy')}
            title={label ?? t('next.chatRow.busy')}
          />
        )}
        {!busy && look && (
          <i
            className="hx-icon hx-chat-status"
            data-i={look.icon}
            data-size="sm"
            data-status={chat.status}
            role="img"
            aria-label={chat.waitsFor ?? look.label}
            title={chat.waitsFor ?? look.label}
          />
        )}
      </span>
    </div>
  );
};

/** the place in the entrance comes as a new object on each draw of the list; it is the same place when its
 *  numbers are. Every other prop is compared as memo does. */
const sameRowProps = (a: IChatRowProps, b: IChatRowProps): boolean => {
  const keys = Object.keys(a) as (keyof IChatRowProps)[];
  if (keys.length !== Object.keys(b).length) return false;
  return keys.every((k) =>
    k === 'enter'
      ? a.enter?.base === b.enter?.base && a.enter?.index === b.enter?.index
      : Object.is(a[k], b[k]),
  );
};

export default memo(ChatRow, sameRowProps);
