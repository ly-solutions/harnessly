// The voice assistant's screen (/assistant, HRN-1867, docs/voice-assistant.md): its pinned talk as a feed, the bar of
// the chats it runs, and at the bottom a text field with the slot of the voice button.
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { createConversation, interrupt } from '@/next/commands';
import { startFolder } from '@/next/bindings/home-composer';
import { followChat, setFocus, unfollowChat } from '@/next/features/assistant/api';
import AssistantComposer from '@/next/features/assistant/assistant-composer';
import ChatsBar from '@/next/features/assistant/assistant-chats';
import Feed from '@/next/features/assistant/assistant-feed';
import {
  loadOlderLines,
  setAssistantMachine,
  useAssistantTalk,
  useLiveLine,
} from '@/next/features/assistant/store';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';
import { conversationsByActivity } from '@/next/stores/conversations';
import Icon from '@/next/ui/icon';
import '@/next/styles/assistant.css';

interface IScreenProps {
  machine: MachineId;
  onOpenDrawer: () => void;
  /** The voice button of the voice layer; empty by default. */
  voice?: ReactNode;
}

const AssistantScreen = ({ machine, onOpenDrawer, voice = null }: IScreenProps) => {
  const talk = useAssistantTalk(machine);
  const live = useLiveLine();
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setAssistantMachine(machine);
    return () => setAssistantMachine(null);
  }, [machine]);

  const titles = useMemo(() => Object.fromEntries(talk.chats.map((c) => [c.conv, c.title])), [talk.chats]);
  const openChat = (conv: string) => goTo({ kind: ROUTE.chat, id: conv });
  const quiet = (p: Promise<unknown>) => p.catch(() => undefined);

  const newChat = async () => {
    setBusy(true);
    try {
      const folder = startFolder([...conversationsByActivity()], machine) ?? '';
      const handle = createConversation(machine, { where: { cwd: folder }, provider: 'claude', model: null });
      const conv = await handle.conversation;
      if (!conv) return;
      await followChat(machine, conv, t('next.assistant.untitled'));
      await setFocus(machine, conv);
    } catch {
      /* the bar stays as it was; the person can try again */
    } finally {
      setBusy(false);
    }
  };

  const empty = talk.loaded && talk.lines.length === 0 && !live;

  return (
    <div className="hx-asst">
      <header className="hx-asst__bar">
        <button
          type="button"
          className="hx-head-btn hx-asst__menu"
          aria-label={t('next.header.openMenu')}
          onClick={onOpenDrawer}
        >
          <Icon name="menu" />
        </button>
        <Icon name="mic" />
        <h1 className="hx-asst__title">{t('next.assistant.title')}</h1>
      </header>
      <ChatsBar
        chats={talk.chats}
        focus={talk.focus}
        busy={busy}
        onOpen={(conv: ConvId) => openChat(conv)}
        onFocus={(conv) => void quiet(setFocus(machine, conv))}
        onStop={(conv) => void quiet(interrupt(machine, conv).done)}
        onLetGo={(conv) => void quiet(unfollowChat(machine, conv))}
        onNew={() => void newChat()}
      />
      {empty ? (
        <div className="hx-asst-empty">
          <Icon name="mic" />
          <p>{t('next.assistant.empty')}</p>
        </div>
      ) : (
        <Feed
          lines={talk.lines}
          live={live}
          titles={titles}
          complete={talk.complete}
          onOpenChat={openChat}
          onNeedOlder={() => void quiet(loadOlderLines(machine))}
        />
      )}
      <AssistantComposer voice={voice} />
    </div>
  );
};

export default AssistantScreen;
