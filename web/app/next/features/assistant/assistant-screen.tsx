// The voice assistant's screen (/assistant, HRN-1867, docs/voice-assistant.md), put together from the chat's own parts
// as the ChatGPT screen is: the bar at the top, the chat's feed and its field at the bottom (the voice button in the
// field's tools), and beside them the chats the assistant runs — a column on a wide screen, a strip on a narrow one.
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { createConversation, interrupt } from '@/next/commands';
import { startFolder } from '@/next/bindings/home-composer';
import { followChat, setFocus, unfollowChat } from '@/next/features/assistant/api';
import ChatsBar from '@/next/features/assistant/assistant-chats';
import Feed from '@/next/features/assistant/assistant-feed';
import {
  loadAssistantTalk,
  loadOlderLines,
  sendAssistantText,
  setAssistantMachine,
  useAssistantTalk,
  useAssistantVoiceSlot,
  useLiveLine,
} from '@/next/features/assistant/store';
import Composer from '@/next/features/composer/composer';
import { saveVoiceSettings, settingsOf } from '@/next/features/voice-live/api';
import { useVoiceState } from '@/next/features/voice-live/use-voice-state';
import { t } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';
import { goTo, ROUTE } from '@/next/routes/routes';
import { conversationsByActivity } from '@/next/stores/conversations';
import Icon from '@/next/ui/icon';
import '@/next/styles/assistant.css';
import { toast } from '@/next/ui/toast';

interface IScreenProps {
  machine: MachineId;
  onOpenDrawer: () => void;
  /** The voice button of the voice layer; empty by default. */
  voice?: ReactNode;
}

const SUGGESTIONS = [
  { key: 'status', icon: 'message-square', fill: false },
  { key: 'yesterday', icon: 'book-open', fill: false },
  { key: 'focus', icon: 'pin', fill: false },
  { key: 'new', icon: 'plus', fill: true },
];

const MAX_TEXT = 20_000;
const nothing = () => undefined;
const voiceLabel = (v: string) => v.charAt(0).toUpperCase() + v.slice(1);

const AssistantScreen = ({ machine, onOpenDrawer, voice: own = null }: IScreenProps) => {
  const talk = useAssistantTalk(machine);
  const live = useLiveLine();
  const registered = useAssistantVoiceSlot();
  const voice = own ?? registered;
  const [voiceState] = useVoiceState(machine);
  const [voiceBusy, setVoiceBusy] = useState(false);
  const [busy, setBusy] = useState(false);
  const [text, setText] = useState('');
  const dock = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setAssistantMachine(machine);
    return () => setAssistantMachine(null);
  }, [machine]);

  const titles = useMemo(() => Object.fromEntries(talk.chats.map((c) => [c.conv, c.title])), [talk.chats]);
  const openChat = (conv: string) => goTo({ kind: ROUTE.chat, id: conv });
  const quiet = (p: Promise<unknown>) => p.catch(() => undefined);

  const [unsent, setUnsent] = useState(false);
  /** Words that did not go come back to the field, unless the person has already begun new ones. */
  const say = (words: string) => {
    setUnsent(false);
    void Promise.resolve(sendAssistantText(words))
      .catch(() => false)
      .then((sent) => {
        if (sent !== false) return;
        setUnsent(true);
        setText((now) => now || words);
      });
  };
  /** A draft put into the field is for the person to finish: the caret goes to its end. */
  const draft = (words: string) => {
    setText(words);
    requestAnimationFrame(() => {
      const field = dock.current?.querySelector('textarea');
      if (!field) return;
      field.focus({ preventScroll: true });
      field.setSelectionRange(field.value.length, field.value.length);
    });
  };
  const submit = () => {
    const value = text.trim();
    if (!value) return;
    setText('');
    say(value);
  };

  const newChat = async () => {
    setBusy(true);
    try {
      const folder = startFolder([...conversationsByActivity()], machine) ?? '';
      const handle = createConversation(machine, { where: { cwd: folder }, provider: 'claude', model: null });
      const conv = await handle.conversation;
      if (!conv) throw new Error('no chat');
      await followChat(machine, conv, t('next.assistant.untitled'));
      await setFocus(machine, conv);
    } catch {
      toast(t('next.assistant.newChatFailed'), { tone: 'error' });
    } finally {
      setBusy(false);
    }
  };

  const trouble = unsent
    ? t('next.assistant.unsent')
    : talk.failed
      ? t(talk.loaded ? 'next.assistant.offline' : 'next.assistant.loadFailed')
      : null;
  const empty = talk.loaded && talk.lines.length === 0 && !live;
  const hello = empty && (
    <div className="hx-hello hx-asst__hello">
      <div className="hx-hello__title">{t('next.assistant.greeting')}</div>
      <div className="hx-hello__sub">{t('next.assistant.hint')}</div>
      <div className="hx-asst-suggest" role="group" aria-label={t('next.assistant.suggestions')}>
        {SUGGESTIONS.map((s) => (
          <button
            key={s.key}
            type="button"
            className="hx-asst-suggest__btn"
            onClick={() =>
              s.fill ? draft(t('next.assistant.newChatDraft')) : say(t(`next.assistant.suggest.${s.key}`))
            }
          >
            <Icon name={s.icon} size="sm" />
            {t(`next.assistant.suggest.${s.key}`)}
          </button>
        ))}
      </div>
    </div>
  );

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
        <h1 className="hx-asst__title">{t('next.assistant.title')}</h1>
        {voiceState?.ready && voiceState.voices.length > 1 && (
          <label className="hx-asst__voice">
            <Icon name="audio-lines" size="sm" />
            <select
              className="hx-asst__voice-sel"
              aria-label={t('next.chatgpt.voice.voice')}
              value={voiceState.voice}
              disabled={voiceBusy}
              onChange={(e) => {
                const next = e.target.value;
                if (!next || next === voiceState.voice) return;
                setVoiceBusy(true);
                void saveVoiceSettings(machine, { ...settingsOf(voiceState), voice: next }).finally(() =>
                  setVoiceBusy(false),
                );
              }}
            >
              {voiceState.voices.map((v) => (
                <option key={v} value={v}>
                  {voiceLabel(v)}
                </option>
              ))}
            </select>
          </label>
        )}
      </header>
      <div className="hx-asst__body">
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
        <div className="hx-chat hx-asst__chat">
          <Feed
            lines={talk.lines}
            live={live}
            titles={titles}
            complete={talk.complete}
            hello={hello || null}
            onOpenChat={openChat}
            onNeedOlder={() => void quiet(loadOlderLines(machine))}
          />
          {trouble && (
            <p className="hx-asst__trouble" role="alert">
              {trouble}
              {!unsent && (
                <button type="button" onClick={() => void quiet(loadAssistantTalk(machine))}>
                  {t('next.assistant.retry')}
                </button>
              )}
            </p>
          )}
          <div className="hx-dock" data-screen data-kind="talk" ref={dock}>
            <Composer
              value={text}
              onChange={setText}
              onSubmit={submit}
              mode={empty ? 'new' : 'idle'}
              placeholder={t('next.assistant.placeholder')}
              onStop={() => Promise.resolve()}
              picker={null}
              plain
              tools={voice}
              attachments={[]}
              onFiles={nothing}
              onRemoveAttachment={nothing}
              onRetryAttachment={nothing}
              recording={null}
              onCancelRecording={nothing}
              onFinishRecording={nothing}
              maxText={MAX_TEXT}
            />
          </div>
        </div>
      </div>
    </div>
  );
};

export default AssistantScreen;
