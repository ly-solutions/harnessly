// The video's left panel, «Чат | Комментарии», in the deck panel's classes: docked beside the stage, floating over it,
// or off; on a phone a bottom sheet with a handle (thresholds in deck/panel-sheet.ts). The chat tab hosts the site
// chat; the comments tab is the slot of VideoComments. The chat's field wears the context the view gives it.
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import { PANEL_DROP, panelDrop, panelFollow } from '@/next/features/designly/deck/panel-sheet';
import { DOCK_W, type IPanelPlacement } from '@/next/features/designly/deck/panel-drag';
import { DECK_PANEL, type TDeckPanelMode } from '@/next/features/designly/deck/types';
import { dragChatHead, dragFloatCorner, dragSplit } from '@/next/features/designly/site-drag';
import { ChatMore, ChatTitleSwitch, type TSiteMode } from '@/next/features/designly/site-chat';
import type { ISiteStage } from '@/next/features/designly/site-view';
import { t } from '@/next/i18n';
import { PRESENCE, usePresence } from '@/next/ui/presence';

const EXIT_MS = 170;
const SHEET_EXIT_MS = 240;

export const VIDEO_TAB = { chat: 'chat', comments: 'comments' } as const;
export type TVideoTab = (typeof VIDEO_TAB)[keyof typeof VIDEO_TAB];

const TABS: readonly { id: TVideoTab; key: string }[] = [
  { id: VIDEO_TAB.chat, key: 'next.video.shell.chat' },
  { id: VIDEO_TAB.comments, key: 'next.video.shell.comments' },
];

export interface IVideoChatContext {
  label: string;
  text: string;
  selected: boolean;
  /** `text` is a whole `<annotation kind="video">` block (a stretch sent to the chat). */
  block: boolean;
}

export interface IVideoPanelProps {
  mode: TDeckPanelMode;
  tab: TVideoTab;
  onMode: (mode: TDeckPanelMode) => void;
  onTab: (tab: TVideoTab) => void;
  phone: boolean;
  /** The chat's node (the site stage's `deckChat`). */
  chat: ReactNode;
  /** The comments tab's body. */
  comments: ReactNode;
  /** What the chat's field wears while the chat shows; null for nothing. */
  context: IVideoChatContext | null;
  site?: Pick<ISiteStage, 'context' | 'chatMeta'>;
  /** Unified drag/dock/float/island placement shared with SiteView. */
  placement?: IPanelPlacement;
  /** «Чат на весь экран»: back to the chat with the video beside it; absent where there is no such way. */
  onChatFull?: () => void;
}

/** The handle of the phone sheet: a tap toggles the tall sheet, a pull makes it tall, comes back or closes it. */
const useSheetGrab = (panel: HTMLElement | null, onClose: () => void) => {
  const [tall, setTall] = useState(false);
  const [dragging, setDragging] = useState(false);
  const from = useRef<{ y: number; t: number } | null>(null);
  const reset = () => {
    from.current = null;
    setDragging(false);
    panel?.style.setProperty('--pd', '0px');
  };
  const onDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    event.currentTarget.setPointerCapture?.(event.pointerId);
    from.current = { y: event.clientY, t: performance.now() };
    setDragging(true);
    panel?.style.setProperty('--pd', '0px');
  };
  const onMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!from.current) return;
    const dy = event.clientY - from.current.y;
    panel?.style.setProperty('--pd', `${Math.round(panelFollow(dy, tall, window.innerHeight))}px`);
  };
  const onUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    const start = from.current;
    if (!start) return;
    const drop = panelDrop(event.clientY - start.y, performance.now() - start.t, tall);
    reset();
    if (drop === PANEL_DROP.tap) setTall(!tall);
    else if (drop === PANEL_DROP.tall) setTall(true);
    else if (drop === PANEL_DROP.normal) setTall(false);
    else if (drop === PANEL_DROP.close) {
      setTall(false);
      onClose();
    }
  };
  return {
    tall,
    dragging,
    grab: { onPointerDown: onDown, onPointerMove: onMove, onPointerUp: onUp, onPointerCancel: onUp },
  };
};

const VideoPanel = ({
  mode,
  tab,
  onMode,
  onTab,
  phone,
  chat,
  comments,
  context,
  site,
  placement,
  onChatFull,
}: IVideoPanelProps) => {
  const panelShown = mode !== DECK_PANEL.off && mode !== DECK_PANEL.island;
  const shown = usePresence(panelShown ? mode : null, phone ? SHEET_EXIT_MS : EXIT_MS);
  const [panel, setPanel] = useState<HTMLElement | null>(null);
  const sheet = useSheetGrab(panel, () => onMode(DECK_PANEL.off));

  const chip =
    (shown.value !== null && tab === VIDEO_TAB.chat) || mode === DECK_PANEL.island ? context : null;
  const label = chip?.label ?? null;
  const text = chip?.text ?? null;
  const selected = chip?.selected ?? false;
  const block = chip?.block ?? false;
  const put = useRef(site?.context);
  useLayoutEffect(() => {
    put.current = site?.context;
  });
  useEffect(() => {
    put.current?.(label === null || text === null ? null : { label, text, selected, block });
    return () => put.current?.(null);
  }, [label, text, selected, block]);

  if (shown.value === null) return null;
  const closing = shown.state === PRESENCE.closing;
  const floating = shown.value === DECK_PANEL.float;
  const chatMeta = site?.chatMeta;
  const pickMode = (next: TSiteMode) => {
    if (next === 'chat') onMode(DECK_PANEL.dock);
    else if (next === 'float') onMode(DECK_PANEL.float);
    else if (next === 'island') {
      if (placement) placement.onZone('island', null);
      else onMode(DECK_PANEL.island);
    } else if (next === 'notes') {
      onTab(VIDEO_TAB.comments);
    }
  };

  const onHeadDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (phone || !placement) return;
    dragChatHead(event, {
      mode: floating ? 'float' : 'chat',
      dock: placement.dock,
      float: placement.float,
      onFloat: placement.onFloat,
      onZone: placement.onZone,
    });
  };

  return (
    <section
      ref={setPanel}
      className="hx-deck-panel hx-video-panel"
      data-closing={closing ? '1' : '0'}
      data-tall={sheet.tall ? '1' : '0'}
      data-drag={sheet.dragging ? '1' : '0'}
      aria-label={t('next.video.shell.panelLabel')}
    >
      <div className="hx-deck-pgrab" aria-label={t('next.video.shell.grab')} {...sheet.grab} />
      <div className="hx-site__chat-head hx-deck-ph" onPointerDown={onHeadDown}>
        {chatMeta?.chats ? (
          <ChatTitleSwitch title={chatMeta.title} chats={chatMeta.chats} />
        ) : (
          <span className="hx-site__chat-title">{chatMeta?.title || t('next.video.shell.chat')}</span>
        )}
        <span className="hx-spacer" />
        <ChatMore
          mode={floating ? 'float' : 'chat'}
          onMode={pickMode}
          onOnlyChat={onChatFull ?? chatMeta?.onToChat}
          own={chatMeta?.own}
          items={chatMeta?.more ?? []}
        />
      </div>
      <div className="hx-deck-panel__tabs">
        <div className="hx-deck-seg" role="tablist" aria-label={t('next.video.shell.panelLabel')}>
          {TABS.map(({ id, key }) => (
            <button
              key={id}
              type="button"
              role="tab"
              aria-selected={tab === id}
              data-on={tab === id ? '1' : '0'}
              onClick={() => onTab(id)}
            >
              {t(key)}
            </button>
          ))}
        </div>
      </div>
      {tab === VIDEO_TAB.chat && (
        <div className="hx-deck-chat" role="tabpanel">
          {chat}
        </div>
      )}
      {tab === VIDEO_TAB.comments && (
        <div className="hx-video-panel__comments" role="tabpanel">
          {comments}
        </div>
      )}
      {!phone && !floating && placement && (
        <div
          className="hx-deck-psplit"
          aria-hidden="true"
          onPointerDown={(event) =>
            dragSplit(event, {
              w: placement.chatW,
              dock: placement.dock,
              onWidth: placement.onChatW,
              onClose: () => onMode(DECK_PANEL.off),
            })
          }
          onDoubleClick={() => placement.onChatW(DOCK_W.default)}
        >
          <span />
        </div>
      )}
      {!phone && floating && placement && (
        <div
          className="hx-deck-pres"
          aria-hidden="true"
          onPointerDown={(event) => {
            if (placement.float) dragFloatCorner(event, placement.float, placement.onFloat);
          }}
        />
      )}
    </section>
  );
};

export default VideoPanel;
