// The design's chat on a phone: a sheet over the foot of the design, whatever its kind (a layout, a deck, a
// video, a 3D scene). «Чат» on the design's bar opens it, the handle pulls it to the whole height, back and away, and
// «Просмотр» puts it away. The design itself stays only looked at: the mode kept for a computer is not touched.
import { createContext, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import { usePortalContainer } from '@/next/ui/portal';
import { usePresentFlag, type TPresenceState } from '@/next/ui/presence';
import { useSheetGrab } from '@/next/features/designly/deck/use-sheet-grab';
import { ChatTitleSwitch, type ISiteChatMeta } from '@/next/features/designly/site-chat';

export interface IPhoneChat {
  open: boolean;
  onOpen: () => void;
}

/** The phone's way to the chat for the bars below; null: a wide screen, or a person who may not edit the design. */
export const PhoneChatContext = createContext<IPhoneChat | null>(null);

/** As long as the sheet's fall in site-bar.css. */
const EXIT_MS = 280;

interface ISheetProps {
  meta?: ISiteChatMeta;
  onClose: () => void;
  children: ReactNode;
}

const Sheet = ({ meta, state, onClose, children }: ISheetProps & { state: TPresenceState }) => {
  const [panel, setPanel] = useState<HTMLElement | null>(null);
  const sheet = useSheetGrab(panel, onClose);
  return (
    <section
      ref={setPanel}
      className="hx-phone-chat"
      role="dialog"
      aria-label={t('next.pane.chat')}
      data-state={state}
      data-tall={sheet.tall}
      data-drag={sheet.dragging}
      // The keyboard takes half of the screen: the chat being written in takes all that is left.
      onFocus={(event) => {
        const el = event.target;
        if (el instanceof HTMLTextAreaElement || el.isContentEditable) sheet.setTall(true);
      }}
    >
      <div className="hx-phone-chat__grab" aria-hidden="true" {...sheet.grab}>
        <span />
      </div>
      <header className="hx-phone-chat__head">
        {meta?.chats ? (
          <ChatTitleSwitch title={meta.title} chats={meta.chats} />
        ) : (
          <span className="hx-site__chat-title">{meta?.title || t('next.pane.chat')}</span>
        )}
        <span className="hx-spacer" />
        <button
          type="button"
          className="hx-head-btn"
          aria-label={t(sheet.tall ? 'next.site.phoneChatLess' : 'next.site.phoneChatTall')}
          onClick={() => sheet.setTall(!sheet.tall)}
        >
          <Icon name={sheet.tall ? 'minimize-2' : 'maximize-2'} size="sm" />
        </button>
        <button type="button" className="hx-btn" data-variant="secondary" data-size="sm" onClick={onClose}>
          <Icon name="eye" size="sm" />
          <span>{t('next.site.phoneChatView')}</span>
        </button>
      </header>
      <div className="hx-site__conv">{children}</div>
    </section>
  );
};

export const PhoneChatSheet = ({ open, ...props }: ISheetProps & { open: boolean }) => {
  const { mounted, state } = usePresentFlag(open, EXIT_MS);
  const root = usePortalContainer();
  if (!mounted) return null;
  return createPortal(<Sheet {...props} state={state} />, root?.current ?? document.body);
};
