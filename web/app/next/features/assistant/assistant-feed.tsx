// The assistant's talk as a feed like ChatGPT's: the person's lines on the right in a bubble, the
// assistant's on the left, an event one folded line with an icon, the chat it is about as a chip and its long part
// (`detail`) opened by a click. The live partial line sits at the bottom.
import { useLayoutEffect, useRef, useState } from 'react';
import type { IAssistantLine, TAssistantEvent } from '@/next/features/assistant/api';
import type { ILiveLine } from '@/next/features/assistant/store';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';

const EVENT_ICON: Record<TAssistantEvent, string> = {
  created: 'plus',
  sent: 'send',
  focused: 'crosshair',
  stopped: 'square',
  done: 'circle-check',
  asked: 'circle-help',
  failed: 'triangle-alert',
  note: 'sticky-note',
};

interface IEventProps {
  line: IAssistantLine;
  chatTitle?: string;
  onOpenChat: (conv: string) => void;
}

export const EventLine = ({ line, chatTitle, onOpenChat }: IEventProps) => {
  const [open, setOpen] = useState(false);
  const kind = line.kind ?? 'note';
  return (
    <div className="hx-asst-event" data-kind={kind} data-open={open ? 'true' : undefined}>
      <div className="hx-asst-event__row">
        <button
          type="button"
          className="hx-asst-event__main"
          aria-expanded={line.detail ? open : undefined}
          disabled={!line.detail}
          onClick={() => setOpen((v) => !v)}
        >
          <Icon name={EVENT_ICON[kind] ?? 'sticky-note'} size="sm" />
          <span className="hx-asst-event__text">{line.text}</span>
          {line.detail && <Icon name="chevron-right" size="sm" className="hx-asst-event__chev" />}
        </button>
        {line.chat && (
          <button
            type="button"
            className="hx-asst-event__chip"
            onClick={() => onOpenChat(line.chat as string)}
            aria-label={t('next.assistant.openChat')}
          >
            <Icon name="message-square" size="sm" />
            {chatTitle || t('next.assistant.chatChip')}
          </button>
        )}
      </div>
      {open && line.detail && <pre className="hx-asst-event__detail">{line.detail}</pre>}
    </div>
  );
};

interface IFeedProps {
  lines: readonly IAssistantLine[];
  live: ILiveLine | null;
  titles: Record<string, string>;
  complete: boolean;
  onOpenChat: (conv: string) => void;
  onNeedOlder: () => void;
}

const NEAR_PX = 120;

const Feed = ({ lines, live, titles, complete, onOpenChat, onNeedOlder }: IFeedProps) => {
  const box = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const prevHeight = useRef(0);
  const prevFirst = useRef<string | undefined>(undefined);
  const first = lines[0]?.id;

  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    if (prevFirst.current !== undefined && first !== prevFirst.current && !stick.current) {
      // Older lines came in front: the view stays on the line it was on.
      el.scrollTop += el.scrollHeight - prevHeight.current;
    } else if (stick.current) {
      el.scrollTop = el.scrollHeight;
    }
    prevFirst.current = first;
    prevHeight.current = el.scrollHeight;
  }, [lines, live, first]);

  return (
    <div
      className="hx-asst-feed"
      ref={box}
      role="log"
      aria-live="polite"
      onScroll={(e) => {
        const el = e.currentTarget;
        stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < NEAR_PX;
        prevHeight.current = el.scrollHeight;
        if (el.scrollTop < 40 && !complete) onNeedOlder();
      }}
    >
      <div className="hx-asst-feed__in">
        {lines.map((line) =>
          line.role === 'event' ? (
            <EventLine
              key={line.id}
              line={line}
              chatTitle={line.chat ? titles[line.chat] : undefined}
              onOpenChat={onOpenChat}
            />
          ) : (
            <div key={line.id} className="hx-asst-msg" data-role={line.role}>
              <p className="hx-asst-msg__text">{line.text}</p>
            </div>
          ),
        )}
        {live && (
          <div className="hx-asst-msg" data-role={live.role} data-live="true">
            <p className="hx-asst-msg__text">{live.text}</p>
          </div>
        )}
      </div>
    </div>
  );
};

export default Feed;
