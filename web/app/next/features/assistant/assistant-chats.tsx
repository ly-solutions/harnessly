// The bar of the chats under the assistant's control: title, what the agent is doing, the focus marked,
// and the actions: open, make current, stop, let go; «+ Новый чат» starts one and takes it under control.
import type { IAssistantChat } from '@/next/features/assistant/api';
import { CHAT_STATE, chatStateOf } from '@/next/features/assistant/chat-state';
import { t } from '@/next/i18n';
import type { ConvId } from '@/next/protocol/v2';
import { useConversation } from '@/next/stores/conversations';
import Icon from '@/next/ui/icon';

interface IChipProps {
  chat: IAssistantChat;
  focused: boolean;
  onOpen: (conv: ConvId) => void;
  onFocus: (conv: ConvId) => void;
  onStop: (conv: ConvId) => void;
  onLetGo: (conv: ConvId) => void;
}

export const ChatChip = ({ chat, focused, onOpen, onFocus, onStop, onLetGo }: IChipProps) => {
  const conv = useConversation(chat.conv);
  const state = chatStateOf(conv);
  const title = conv?.title || chat.title || t('next.assistant.untitled');
  return (
    <li className="hx-asst-chat" data-focus={focused ? 'true' : undefined} data-state={state}>
      <button type="button" className="hx-asst-chat__main" onClick={() => onOpen(chat.conv)}>
        <span className="hx-asst-chat__dot" aria-hidden="true" />
        <span className="hx-asst-chat__title">{title}</span>
        <span className="hx-asst-chat__state">{t(`next.assistant.state.${state}`)}</span>
        {focused && <span className="hx-asst-chat__mark">{t('next.assistant.focus')}</span>}
      </button>
      <span className="hx-asst-chat__acts">
        {!focused && (
          <button
            type="button"
            className="hx-asst-act"
            aria-label={t('next.assistant.makeCurrent', { title })}
            title={t('next.assistant.makeCurrent', { title })}
            onClick={() => onFocus(chat.conv)}
          >
            <Icon name="crosshair" size="sm" />
          </button>
        )}
        {state === CHAT_STATE.working && (
          <button
            type="button"
            className="hx-asst-act"
            aria-label={t('next.assistant.stop', { title })}
            title={t('next.assistant.stop', { title })}
            onClick={() => onStop(chat.conv)}
          >
            <Icon name="square" size="sm" />
          </button>
        )}
        <button
          type="button"
          className="hx-asst-act"
          aria-label={t('next.assistant.letGo', { title })}
          title={t('next.assistant.letGo', { title })}
          onClick={() => onLetGo(chat.conv)}
        >
          <Icon name="x" size="sm" />
        </button>
      </span>
    </li>
  );
};

interface IBarProps {
  chats: readonly IAssistantChat[];
  focus: ConvId | null;
  busy: boolean;
  onOpen: (conv: ConvId) => void;
  onFocus: (conv: ConvId) => void;
  onStop: (conv: ConvId) => void;
  onLetGo: (conv: ConvId) => void;
  onNew: () => void;
}

const ChatsBar = ({ chats, focus, busy, onOpen, onFocus, onStop, onLetGo, onNew }: IBarProps) => (
  <section className="hx-asst-chats" aria-label={t('next.assistant.chats')}>
    <ul className="hx-asst-chats__list">
      {chats.map((chat) => (
        <ChatChip
          key={chat.conv}
          chat={chat}
          focused={chat.conv === focus}
          onOpen={onOpen}
          onFocus={onFocus}
          onStop={onStop}
          onLetGo={onLetGo}
        />
      ))}
    </ul>
    <button type="button" className="hx-asst-new" disabled={busy} onClick={onNew}>
      <Icon name="plus" size="sm" />
      {t('next.assistant.newChat')}
    </button>
  </section>
);

export default ChatsBar;
