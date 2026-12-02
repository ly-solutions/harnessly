// The bottom of the assistant's screen: a text field and, beside it, the slot of the voice button (the
// voice layer puts its own there). Typed text goes to the handler the voice registered (store.ts).
import { useState, type ReactNode } from 'react';
import { sendAssistantText, useAssistantVoiceSlot } from '@/next/features/assistant/store';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';

interface IComposerProps {
  /** The voice button; empty by default. */
  voice?: ReactNode;
}

export const AssistantComposer = ({ voice: own = null }: IComposerProps) => {
  const registered = useAssistantVoiceSlot();
  const voice = own ?? registered;
  const [text, setText] = useState('');
  const submit = () => {
    const value = text.trim();
    if (!value) return;
    setText('');
    void sendAssistantText(value);
  };
  return (
    <form
      className="hx-asst-composer"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      {voice && <span className="hx-asst-composer__voice">{voice}</span>}
      <input
        className="hx-asst-composer__field"
        value={text}
        placeholder={t('next.assistant.placeholder')}
        aria-label={t('next.assistant.placeholder')}
        enterKeyHint="send"
        autoComplete="off"
        onChange={(e) => setText(e.target.value)}
      />
      <button
        type="submit"
        className="hx-asst-composer__send"
        disabled={!text.trim()}
        aria-label={t('next.assistant.send')}
      >
        <Icon name="arrow-up" />
      </button>
    </form>
  );
};

export default AssistantComposer;
