// The screen of a new chat the machine is making (`/c/new:<key>`, starting-chats.ts): the first message and the agent
// starting, opened the moment the person sent it from the start page. The chat itself takes the address once the
// machine has made it; a refused one goes back to the start page, whose field still holds the text (the toast says why).
import { useEffect } from 'react';
import { forgetStartingChat, useStartingChat } from '@/next/commands/starting-chats';
import { t } from '@/next/i18n';
import { goTo, HOME, ROUTE } from '@/next/routes/routes';
import '@/next/styles/queued-chat.css';

export const StartingChatScreen = ({ chatKey }: { chatKey: string }) => {
  const item = useStartingChat(chatKey);
  const convId = item?.convId ?? null;
  const failed = item?.failed ?? false;
  // Not this page's (a reload, a link): there is nothing to wait for here.
  const gone = item === null;
  useEffect(() => {
    if (convId) {
      goTo({ kind: ROUTE.chat, id: convId }, { replace: true });
      forgetStartingChat(chatKey);
    } else if (failed || gone) {
      goTo(HOME, { replace: true });
      forgetStartingChat(chatKey);
    }
  }, [convId, failed, gone, chatKey]);
  if (!item) return null;
  return (
    <div className="hx-queued">
      {item.text !== '' && (
        <div className="hx-msg-user hx-queued__msg" data-send="waiting">
          <div className="hx-bubble">
            <p>{item.text}</p>
          </div>
        </div>
      )}
      <div className="hx-queued__status" role="status" data-view="starting">
        <span className="hx-spin" aria-hidden="true" />
        <span>{t('next.newChat.creating')}</span>
      </div>
    </div>
  );
};
