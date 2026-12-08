// Where the design's chat lives beside the site (the design's .hx-site modes): «Остров» — the field over the site,
// folded into a pill when it is empty and left; «Окно» — the chat in a window over the site that moves by its head and
// grows by its corner; «Чат» — the chat docked to the left or the right edge, its border pulled for the width;
// «Правки» — only notes on the page's blocks. The open chat (a window or an edge) is the usual chat — its feed and its
// field, the host draws it; the island is the chat folded over the site: its field, and over it the agent's last line
// with what it does now and «Стоп». The field, the pill and the chat are dragged by their grabs (site-drag.ts): where
// they would stand shows in the ghost.
import { inHiddenScreen } from '@/next/features/shell/kept-screens';
import Logo from '@/next/ui/logo';
import { usePresence, usePresentFlag } from '@/next/ui/presence';
import {
  Fragment,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import {
  dragChatHead,
  dragFloatCorner,
  dragIsland,
  dragPill,
  dragSplit,
  type IFloat,
  type TDock,
  type TDropZone,
} from '@/next/features/designly/site-drag';
import { PANE_CHATS, type TPaneChat } from '@/next/features/designly/pane-chat';
import { ChatTerminalContext } from '@/next/features/terminal/chat-terminal';
import { KEY_SCOPE, useKeyHint, useKeys } from '@/next/features/designly/sdk/keys';
import LinkCard, { type TCardKind } from '@/next/features/chat/link-card';
import Icon from '@/next/ui/icon';
import { plural, t } from '@/next/i18n';
import FieldHead from '@/next/features/voice-live/field-head';
import '@/next/styles/island.css';
import type { ISpaceLine } from '@/next/features/space-field/line';
import { useSpaceFieldInset } from '@/next/features/space-field/inset';

export const SITE_MODES = ['island', 'float', 'chat', 'notes'] as const;
export type TSiteMode = (typeof SITE_MODES)[number];

const MODE_ICON = {
  island: 'panel-bottom',
  float: 'picture-in-picture-2',
  chat: 'panel-left',
  notes: 'message-square-text',
} as const;

export type { IFloat };

/** The first window: on the right at the top, nearly as tall as the page. */
export const firstFloat = (section: { width: number; height: number }): IFloat => {
  const w = 360;
  return {
    x: Math.max(12, section.width - w - 40),
    y: 64,
    w,
    h: Math.max(320, Math.min(560, section.height - 140)),
  };
};

const PANE_CHAT_ICON = {
  left: 'panel-left',
  float: 'picture-in-picture-2',
  bottom: 'panel-bottom',
} as const;

/** The switch of where the chat stands for a design in the right pane: «Слева», «Поверх», «Снизу». */
export const PaneChatModes = ({ mode, onMode }: { mode: TPaneChat; onMode: (mode: TPaneChat) => void }) => {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    ref.current?.style.setProperty('--seg-i', String(PANE_CHATS.indexOf(mode)));
  }, [mode]);
  return (
    <div ref={ref} className="hx-site-modes" role="radiogroup" aria-label={t('next.site.paneChat')}>
      <span className="hx-site-modes__glider" />
      {PANE_CHATS.map((id) => (
        <button
          key={id}
          type="button"
          className="hx-site-modes__item hx-tipped"
          role="radio"
          aria-checked={id === mode}
          aria-label={t(`next.site.paneChatMode.${id}`)}
          onClick={() => onMode(id)}
        >
          <Icon name={PANE_CHAT_ICON[id]} size="sm" />
          <span className="hx-tip" data-pos="below">
            {t(`next.site.paneChatMode.${id}`)}
          </span>
        </button>
      ))}
    </div>
  );
};

/** The menus' exit, as long as hx-dl-pop-out in site.css. */
const MENU_MS = 190;
/** How long the pointer may be off the placement before its menu folds: the way from the button to the list. */
const HOVER_LEAVE_MS = 180;

/** A small menu that folds on a press elsewhere and on Esc. */
const useMenu = () => {
  const [open, setOpen] = useState(false);
  const menu = usePresence(open ? true : null, MENU_MS);
  const root = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false);
    };
    window.addEventListener('pointerdown', onDown);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('pointerdown', onDown);
      window.removeEventListener('keydown', onKey);
    };
  }, [open]);
  return { open, setOpen, menu, root };
};

/**
 * Where the design's chat stands, named in words: the place it is in now, and on hover (or a press) the list of the
 * places with what each one is.
 */
export const ChatPlacement = ({ mode, onMode }: { mode: TSiteMode; onMode: (mode: TSiteMode) => void }) => {
  const { open, setOpen, menu, root } = useMenu();
  const leave = useRef(0);
  const hold = () => window.clearTimeout(leave.current);
  useEffect(() => () => window.clearTimeout(leave.current), []);
  const pick = (next: TSiteMode) => {
    setOpen(false);
    if (next !== mode) onMode(next);
  };
  return (
    <div
      className="hx-placement"
      ref={root}
      onPointerEnter={(event) => {
        if (event.pointerType !== 'mouse') return;
        hold();
        setOpen(true);
      }}
      onPointerLeave={(event) => {
        if (event.pointerType !== 'mouse') return;
        hold();
        leave.current = window.setTimeout(() => setOpen(false), HOVER_LEAVE_MS);
      }}
    >
      <button
        type="button"
        className="hx-placement__btn"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`${t('next.site.modes')}: ${t(`next.site.placement.${mode}`)}`}
        onPointerDown={(event) => event.stopPropagation()}
        onClick={() => setOpen((on) => !on)}
      >
        <Icon name={MODE_ICON[mode]} size="sm" />
        <span className="hx-placement__name">{t(`next.site.placement.${mode}`)}</span>
        <Icon name="chevron-down" size="sm" className="hx-placement__chev" />
      </button>
      {menu.value !== null && (
        <div
          className="hx-site-menu hx-site-menu--end hx-placement__menu"
          data-state={menu.state}
          role="menu"
          aria-label={t('next.site.modes')}
          onPointerDown={(event) => event.stopPropagation()}
        >
          <div className="hx-dl-pop__label">{t('next.site.modes')}</div>
          {SITE_MODES.map((id) => (
            <button
              key={id}
              type="button"
              role="menuitemradio"
              className="hx-option hx-placement__row"
              aria-checked={id === mode}
              onClick={() => pick(id)}
            >
              <Icon name={MODE_ICON[id]} size="sm" />
              <span className="hx-option__text">
                <span className="hx-option__name">{t(`next.site.placement.${id}`)}</span>
                <span className="hx-option__desc">{t(`next.site.modeTip.${id}`)}</span>
              </span>
              {id === mode && <Icon name="check" size="sm" className="hx-placement__check" />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
};

export interface IChatMoreItem {
  id: string;
  icon: string;
  label: string;
  pick: () => void;
}

/** What the chat's own menu does with the chat itself; absent while the design has no chat yet. */
export interface ISiteChatOwn {
  pinned: boolean;
  onRename: (title: string) => void;
  onPin: () => void;
}

/** The layouts the design's chat menu offers; «Правки» is the picking mode of the page, not a place of the chat. */
const CHAT_LAYOUTS = ['chat', 'float', 'island'] as const;

/**
 * «⋯» of the design's chat, the one button of its head: where the chat stands («Только чат» is the chat's
 * own page), the agent's terminal, the chat's name and its pin, and going on in another model or on another machine.
 */
const ChatMore = ({
  mode,
  onMode,
  onOnlyChat,
  onRename,
  own,
  items,
}: {
  mode: TSiteMode;
  onMode: (mode: TSiteMode) => void;
  onOnlyChat?: () => void;
  onRename?: () => void;
  own?: ISiteChatOwn;
  items: readonly IChatMoreItem[];
}) => {
  const { open, setOpen, menu, root } = useMenu();
  const terminal = useContext(ChatTerminalContext);
  const termKey = useKeyHint('site.terminal');
  useKeys(KEY_SCOPE.site, { 'site.terminal': terminal ? () => terminal.onToggle() : undefined });
  const row = (icon: string, label: string, pick: () => void, kbd?: string | null) => (
    <button
      type="button"
      role="menuitem"
      className="hx-option hx-chatmenu__row"
      onClick={() => {
        setOpen(false);
        pick();
      }}
    >
      <Icon name={icon} size="sm" />
      <span className="hx-option__name">{label}</span>
      {kbd && <kbd className="hx-chatmenu__kbd">{kbd}</kbd>}
    </button>
  );
  return (
    <div className="hx-placement" ref={root}>
      <button
        type="button"
        className="hx-head-btn hx-tipped hx-chatmenu__btn"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={t('next.site.chatMenu')}
        onPointerDown={(event) => event.stopPropagation()}
        onClick={() => setOpen((on) => !on)}
      >
        <Icon name="ellipsis" />
        {!open && (
          <span className="hx-tip" data-pos="below" data-align="end">
            {t('next.site.chatMenu')}
          </span>
        )}
      </button>
      {menu.value !== null && (
        <div
          className="hx-site-menu hx-site-menu--end hx-chatmenu"
          data-state={menu.state}
          role="menu"
          aria-label={t('next.site.chatMenu')}
          onPointerDown={(event) => event.stopPropagation()}
        >
          <div className="hx-dl-pop__label">{t('next.site.layout')}</div>
          {CHAT_LAYOUTS.map((id) => (
            <button
              key={id}
              type="button"
              role="menuitemradio"
              className="hx-option hx-chatmenu__row"
              aria-checked={id === mode}
              onClick={() => {
                setOpen(false);
                if (id !== mode) onMode(id);
              }}
            >
              <Icon name={MODE_ICON[id]} size="sm" />
              <span className="hx-option__name">{t(`next.site.placement.${id}`)}</span>
              {id === mode && <Icon name="check" size="sm" className="hx-chatmenu__check" />}
            </button>
          ))}
          {onOnlyChat && row('message-square', t('next.site.chatOnly'), onOnlyChat)}
          {terminal && (
            <>
              <div className="hx-more__sep" />
              {row(
                'square-terminal',
                t(terminal.open ? 'next.site.termHide' : 'next.site.termShow'),
                terminal.onToggle,
                termKey,
              )}
            </>
          )}
          {own && (
            <>
              <div className="hx-more__sep" />
              {onRename && row('pencil', t('next.rowMenu.rename'), onRename)}
              {row(
                own.pinned ? 'pin-off' : 'pin',
                t(own.pinned ? 'next.rowMenu.unpin' : 'next.rowMenu.pin'),
                own.onPin,
              )}
            </>
          )}
          {items.length > 0 && <div className="hx-more__sep" />}
          {items.map((item) => (
            <Fragment key={item.id}>{row(item.icon, item.label, item.pick)}</Fragment>
          ))}
        </div>
      )}
    </div>
  );
};

export interface ISiteChatSwitch {
  currentId: string | null;
  list: readonly { id: string; title: string }[];
  onPick: (id: string | null) => void;
}

const ChatTitleSwitch = ({ title, chats }: { title: string; chats: ISiteChatSwitch }) => {
  const { open, setOpen, menu, root } = useMenu();
  return (
    <div className="hx-placement hx-site__chat-picker" ref={root}>
      <button
        type="button"
        className="hx-site__chat-switch"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={`${title} · ${t('next.header.switchChat')}`}
        title={title}
        onPointerDown={(event) => event.stopPropagation()}
        onClick={() => setOpen((on) => !on)}
      >
        <span className="hx-site__chat-title">{title}</span>
        <Icon name="chevron-down" size="sm" className="hx-site__chat-chev" />
      </button>
      {menu.value !== null && (
        <div
          className="hx-site-menu hx-chatmenu hx-site__chat-menu"
          data-state={menu.state}
          role="menu"
          aria-label={t('next.header.switchChat')}
          onPointerDown={(event) => event.stopPropagation()}
        >
          <button
            type="button"
            role="menuitem"
            className="hx-option hx-chatmenu__row"
            onClick={() => {
              setOpen(false);
              chats.onPick(null);
            }}
          >
            <Icon name="plus" size="sm" />
            <span className="hx-option__name">{t('next.assistant.newChat')}</span>
          </button>
          {chats.list.length > 0 && <div className="hx-more__sep" />}
          {chats.list.map((row) => (
            <button
              key={row.id}
              type="button"
              role="menuitemradio"
              className="hx-option hx-chatmenu__row"
              aria-checked={row.id === chats.currentId}
              onClick={() => {
                setOpen(false);
                if (row.id !== chats.currentId) chats.onPick(row.id);
              }}
            >
              <Icon name="message-square" size="sm" />
              <span className="hx-option__name">{row.title}</span>
              {row.id === chats.currentId && <Icon name="check" size="sm" className="hx-chatmenu__check" />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
};

export interface ISiteChatProps {
  title: string;
  /** The chat itself (its feed and its field), drawn only while the chat is open and through its exit. */
  children?: ReactNode;
  /** In place of the title: the switch of the design's chats. */
  heading?: ReactNode;
  /** Dropdown arrow beside the chat title to create a new chat or switch between chats for this attachment. */
  chats?: ISiteChatSwitch;
  /** The chat on screen is giving way to the one just picked. */
  swapping?: boolean;
  mode: TSiteMode;
  float: IFloat | null;
  onFloat: (float: IFloat) => void;
  dock: TDock;
  /** The width of the docked chat. */
  width: number;
  onWidth: (width: number) => void;
  /** The chat was dragged to a place: an edge, a window, the field. */
  onZone: TDropZone;
  onHide: () => void;
  /** Where the chat stands, picked in its head; `section` is the design's area, a first window's room. */
  onMode: (mode: TSiteMode, section: { width: number; height: number }) => void;
  /** Going on in another model or on another machine, in the chat's «⋯»; empty without a chat yet. */
  more: readonly IChatMoreItem[];
  /** The chat's name and pin in «⋯»; absent while the design has no chat yet. */
  own?: ISiteChatOwn;
  /** The docked chat is folded to nothing (a double click on its border); the same click unfolds it. */
  folded?: boolean;
  onFolded?: (folded: boolean) => void;
  /** On a phone: the site over the chat. */
  onOpenSite: () => void;
  /** «Только чат»: out of the design to the chat's own page; absent while the design has no chat yet. */
  onToChat?: () => void;
}

/** The chat's fade, as long as .hx-site__chat's opacity transition in site.css. */
const CHAT_EXIT_MS = 300;

export const SiteChat = ({
  title,
  children,
  heading,
  chats,
  swapping = false,
  mode,
  float,
  onFloat,
  dock,
  width,
  onWidth,
  onZone,
  onHide,
  onMode,
  more,
  own,
  folded = false,
  onFolded,
  onOpenSite,
  onToChat,
}: ISiteChatProps) => {
  const shown = (mode === 'chat' && !folded) || mode === 'float';
  const [name, setName] = useState<string | null>(null);
  const saveName = () => {
    const next = name?.trim();
    setName(null);
    if (next && next !== title) own?.onRename(next);
  };
  // The feed and its field are there while the chat is open and while it fades away, not under the folded island: one
  // field takes the words at a time, and a hidden one would take the files dropped on the page.
  const body = usePresentFlag(shown, CHAT_EXIT_MS);

  const moveBy = (event: ReactPointerEvent<HTMLElement>) => {
    if (mode === 'island' || mode === 'notes') return;
    dragChatHead(event, { mode, dock, float, onFloat, onZone });
  };
  const growBy = (event: ReactPointerEvent<HTMLElement>) => {
    if (float) dragFloatCorner(event, float, onFloat);
  };
  const asideRef = useRef<HTMLElement>(null);
  const place = (next: TSiteMode) => {
    const rect = asideRef.current?.closest('.hx-site')?.getBoundingClientRect();
    onMode(next, { width: rect?.width ?? 0, height: rect?.height ?? 0 });
  };

  return (
    <>
      <aside className="hx-site__chat" aria-hidden={!shown} ref={asideRef}>
        <div className="hx-site__chat-head" onPointerDown={moveBy}>
          {name !== null ? (
            <input
              className="hx-item__rename hx-site__chat-rename"
              type="text"
              autoComplete="off"
              aria-label={t('next.chatRow.renameLabel')}
              autoFocus
              value={name}
              onFocus={(event) => event.currentTarget.select()}
              onPointerDown={(event) => event.stopPropagation()}
              onChange={(event) => setName(event.target.value)}
              onBlur={saveName}
              onKeyDown={(event) => {
                if (event.key === 'Enter') saveName();
                if (event.key === 'Escape') {
                  event.stopPropagation();
                  setName(null);
                }
              }}
            />
          ) : (
            (heading ??
            (chats ? (
              <ChatTitleSwitch title={title} chats={chats} />
            ) : (
              <span className="hx-site__chat-title">{title}</span>
            )))
          )}
          <span className="hx-spacer" />
          <button
            type="button"
            className="hx-head-btn hx-site__open"
            aria-label={t('next.site.openSite')}
            onClick={onOpenSite}
          >
            <Icon name="app-window" />
          </button>
          <ChatMore
            mode={mode}
            onMode={place}
            onOnlyChat={onToChat}
            onRename={own && !heading ? () => setName(title) : undefined}
            own={own}
            items={more}
          />
        </div>
        <div className="hx-site__conv" data-state={body.state} data-swap={swapping ? 'out' : undefined}>
          {body.mounted && children}
        </div>
        <span className="hx-site__fres" aria-hidden="true" onPointerDown={growBy} />
      </aside>
      <div
        className="hx-site__split"
        data-folded={folded}
        title={t(folded ? 'next.site.splitUnfold' : 'next.site.splitTip')}
        onPointerDown={(event) => {
          // A folded chat has no width to pull: its border only takes the double click that brings it back.
          if (!folded) dragSplit(event, { w: width, dock, onWidth, onClose: onHide });
        }}
        onDoubleClick={() => onFolded?.(!folded)}
      >
        <span />
      </div>
      <div className="hx-site__ghost" aria-hidden="true">
        <span className="hx-site__ghost-label" />
      </div>
    </>
  );
};

const noFold = () => undefined;

export const ISLAND_STATUS = { run: 'run', wait: 'wait', done: 'done' } as const;

/** The agent's state over the folded chat's field. */
export type TIslandStatus =
  | { k: typeof ISLAND_STATUS.run; text: string }
  /** It asks something the island cannot answer: the chat opens to answer it. */
  | { k: typeof ISLAND_STATUS.wait; text: string }
  | { k: typeof ISLAND_STATUS.done; text: string }
  | null;

export interface ISiteIslandProps {
  /** The field: the chat's own composer, the host's — the design's chat's dock, or a new chat's field. */
  field: ReactNode;
  /** The field holds words, files or a recording: a blur does not fold it. */
  holding: boolean;
  status: TIslandStatus;
  /** What the agent said last (IslandLast): the folded chat shows it over its status. */
  last?: ReactNode;
  onStop: () => void;
  onDismiss: () => void;
  /** Opens the chat beside the site (the line, «Ответить в чате»). */
  onExpand: () => void;
  /** Folded into the pill. */
  min: boolean;
  onMin: (min: boolean) => void;
  mode: TSiteMode;
  /** The field was dragged to a place, or pulled down to fold. */
  onZone: TDropZone;
  /** A design's field says its chat and opens it beside the page, whether or not a turn runs. */
  chatPill?: string;
  /** How many notes go with the words: the folded pill says so. */
  notes: number;
  /**
   * Over a space (boards, documents; HRN-1469): only the field, never folded into a pill, and the result as one line
   * (features/space-field/line.ts) with «Отменить» and «В чат»; an agent's question is answered «Да» or «Нет» here.
   */
  space?: {
    line: ISpaceLine | null;
    onAnswer: (words: string) => void;
    onDismissLine: () => void;
  };
}

/** The status's fold, as long as .hx-island__status's transition in island.css. */
const STATUS_EXIT_MS = 420;
const BLUR_MS = 140;
/** A result line goes by itself after this; a question stays until it is answered or dismissed. */
const LINE_MS = 6_000;

/** The space's one line: the result or the agent's question, with what can be done about it. */
const SpaceLineRow = ({
  line,
  head,
  onAnswer,
  onDismiss,
  onExpand,
}: {
  line: ISpaceLine;
  /** The voice's head while the voice of this field is on. */
  head: ReactNode;
  onAnswer: (words: string) => void;
  onDismiss: () => void;
  onExpand: () => void;
}) => {
  useEffect(() => {
    if (line.question) return;
    const id = window.setTimeout(onDismiss, LINE_MS);
    return () => window.clearTimeout(id);
  }, [line, onDismiss]);
  const answer = (words: string) => {
    onDismiss();
    onAnswer(words);
  };
  return (
    <div className="hx-island__now hx-island__line" data-question={line.question === true}>
      {head}
      <span className="hx-island__step">{line.text}</span>
      <span className="hx-spacer" />
      {line.question && (
        <>
          <button type="button" className="hx-island__act" onClick={() => answer(t('next.space.yes'))}>
            {t('next.space.yes')}
          </button>
          <button type="button" className="hx-island__act" onClick={() => answer(t('next.space.no'))}>
            {t('next.space.no')}
          </button>
        </>
      )}
      {line.undo && (
        <button
          type="button"
          className="hx-island__act"
          onClick={() => {
            onDismiss();
            void line.undo?.();
          }}
        >
          {t('next.space.undo')}
        </button>
      )}
      {line.toChat !== false && (
        <button type="button" className="hx-island__act" onClick={onExpand}>
          {t('next.space.toChat')}
        </button>
      )}
      <button type="button" className="hx-island__x" aria-label={t('next.site.dismiss')} onClick={onDismiss}>
        <Icon name="x" size="sm" />
      </button>
    </div>
  );
};

export interface IIslandCard {
  kind: TCardKind;
  href: string;
  text: string;
}

/**
 * The agent's last line in the folded chat; a press opens the chat. A board or a document the answer links to comes
 * under it as a live card, as in the feed; a line that is only that address is not said twice.
 */
export const IslandLast = ({
  text,
  card = null,
  onExpand,
}: {
  text: string | null;
  card?: IIslandCard | null;
  onExpand: () => void;
}) => {
  const line = card && text?.trim() === card.href ? null : text;
  if (!line && !card) return null;
  return (
    <>
      {line && (
        <button type="button" className="hx-island__last" onClick={onExpand}>
          {line}
        </button>
      )}
      {card && (
        <div className="hx-island__card">
          <LinkCard kind={card.kind} href={card.href} text={card.text} />
        </div>
      )}
    </>
  );
};

export const SiteIsland = (props: ISiteIslandProps) => {
  const { status, mode, holding, space, chatPill } = props;
  // Over a space the field never folds into a pill: the pill covered the space's own tools.
  const min = space ? false : props.min;
  const onMin = space ? noFold : props.onMin;
  const spaceLine = space && status === null ? space.line : null;
  const rootRef = useRef<HTMLDivElement>(null);
  // Over a space the stage keeps its bottom free for this field, as tall as it really is.
  useSpaceFieldInset(rootRef, space !== undefined && mode === 'island');
  // The status folds away with what it said: its words stay while it leaves.
  const { value: held } = usePresence(status, STATUS_EXIT_MS);
  const focusField = () => rootRef.current?.querySelector('textarea')?.focus({ preventScroll: true });

  // «/» outside a field brings the folded field back.
  useEffect(() => {
    if (!min) return;
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as Element | null;
      if (event.key !== '/' || target?.closest('input, textarea, [contenteditable="true"]')) return;
      if (inHiddenScreen(rootRef.current)) return;
      event.preventDefault();
      onMin(false);
      rootRef.current?.querySelector('textarea')?.focus({ preventScroll: true });
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [min, onMin]);

  const expand = () => {
    onMin(false);
    focusField();
  };

  // A press is the gesture's; a click that no pointer made is the keyboard's.
  const onPillClick = (event: ReactMouseEvent) => {
    if (event.detail === 0) expand();
  };

  // An empty field let go of folds into the pill; the latest `holding` is read when the blur has settled.
  const holdingRef = useRef(holding);
  useEffect(() => {
    holdingRef.current = holding;
  });
  const onBlur = () => {
    if (mode !== 'island') return;
    window.setTimeout(() => {
      if (holdingRef.current || rootRef.current?.contains(document.activeElement)) return;
      onMin(true);
    }, BLUR_MS);
  };
  // Escape in an empty field folds it, as before.
  const onKeyDown = (event: ReactKeyboardEvent) => {
    if (event.key !== 'Escape' || mode !== 'island' || holding || event.defaultPrevented) return;
    if (!(event.target as Element).closest('textarea')) return;
    event.preventDefault();
    (event.target as HTMLElement).blur();
    onMin(true);
  };

  return (
    <div className="hx-island" ref={rootRef}>
      <div
        className="hx-island__status"
        data-shown={status !== null || spaceLine !== null || chatPill !== undefined}
        data-done={held?.k === ISLAND_STATUS.done}
        data-quiet={status === null && spaceLine === null}
      >
        <div className="hx-island__status-in">
          {!space && (status !== null || chatPill === undefined) && props.last}
          {space && spaceLine && (
            <SpaceLineRow
              line={spaceLine}
              head={<FieldHead root={rootRef} />}
              onAnswer={space.onAnswer}
              onDismiss={space.onDismissLine}
              onExpand={props.onExpand}
            />
          )}
          <div className="hx-island__now" hidden={spaceLine !== null}>
            <FieldHead root={rootRef} />
            <span className="hx-island__ic">
              <Icon name="loader-circle" size="sm" className="hx-island__spin" />
              <Icon name="circle-check" size="sm" className="hx-island__ok" />
            </span>
            <span className="hx-island__step">{held?.text ?? chatPill}</span>
            <span className="hx-spacer" />
            {held?.k === ISLAND_STATUS.run && (
              <button type="button" className="hx-island__act" onClick={props.onStop}>
                {t('next.site.stop')}
              </button>
            )}
            {held?.k === ISLAND_STATUS.wait && (
              <button type="button" className="hx-island__act" onClick={props.onExpand}>
                {t(space ? 'next.space.toChat' : 'next.site.answerInChat')}
              </button>
            )}
            {held?.k === ISLAND_STATUS.done && (
              <button
                type="button"
                className="hx-island__x"
                aria-label={t('next.site.dismiss')}
                onClick={props.onDismiss}
              >
                <Icon name="x" size="sm" />
              </button>
            )}
            {chatPill !== undefined && (
              <button
                type="button"
                className="hx-island__x hx-island__open"
                aria-label={t('next.site.chatShow')}
                title={t('next.site.chatShow')}
                onClick={props.onExpand}
              >
                <Icon name="maximize-2" size="sm" />
              </button>
            )}
          </div>
        </div>
      </div>
      <div className="hx-island__box">
        <span
          className="hx-island__grab"
          title={t('next.site.grabTip')}
          onPointerDown={(event) => dragIsland(event, props.onZone)}
        />
        <div className="hx-island__field" onBlur={onBlur} onKeyDown={onKeyDown}>
          {props.field}
        </div>
      </div>
      <button
        type="button"
        className="hx-island__mini"
        hidden={space !== undefined}
        tabIndex={min ? 0 : -1}
        onPointerDown={(event) => dragPill(event, expand)}
        onClick={onPillClick}
      >
        <Logo className="hx-island__orb" />
        {props.notes > 0 ? plural(props.notes, 'next.site.askWith') : t('next.site.ask')}
        <kbd>/</kbd>
      </button>
    </div>
  );
};
