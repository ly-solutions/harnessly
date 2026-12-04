import { DotLiveHeading } from './live-time';
import { lazy, Suspense, useEffect, useRef, useState } from 'react';
import { useAgentTerminal } from '@/next/bindings/agent-terminal';
import { hub } from '@/next/core/realtime/hub';
import { chatTarget, openConversation } from '@/next/features/app-views/agents';
import { openAsChat } from '@/next/stores/chat-screen';
import { useConversation } from '@/next/stores/conversations';
import { sendMessage } from '@/next/commands/messages';
import type { MachineId } from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';
import MetisMark, { METIS_RU_NAME } from '@/next/ui/metis-mark';
import { DotResultCard } from '@/next/features/dot/result-card';
import {
  openDotThreadConversation,
  publishDotThreadSummary,
  type IDotMessage,
  type IDotThreadConversation,
  type IDotThreadSummary,
} from '@/next/features/dot/api';

const ChatView = lazy(() => import('@/next/bindings/chat-view'));

const plurals = new Intl.PluralRules('ru');
const countLabel = (count: number) =>
  `${count} ${{ one: 'ответ', few: 'ответа' }[plurals.select(count) as 'one' | 'few'] ?? 'ответов'}`;
const time = new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit' });

export function ThreadLine({
  summary,
  topic,
  active,
  onOpen,
}: {
  summary: IDotThreadSummary;
  topic?: string;
  active: boolean;
  onOpen: () => void;
}) {
  return (
    <button className="hx-dot__thread-line" type="button" aria-expanded={active} onClick={onOpen}>
      <Icon name="message-square" size="sm" />
      <b>
        {topic ? `${topic} · ` : ''}
        {countLabel(summary.count)}
      </b>
      <span className="hx-dot__thread-last">
        {summary.lastByMetis && summary.last ? 'Метис: ' : ''}
        {summary.last}
      </span>
      <Icon name="chevron-right" size="sm" />
    </button>
  );
}

export function DotThreadPanel({
  root,
  topic,
  answer,
  whole,
  entries,
  count,
  onClose,
}: {
  root: IDotMessage;
  topic?: number;
  answer?: string;
  whole?: boolean;
  entries: IDotMessage[];
  count: number;
  onClose: () => void;
}) {
  const [chat, setChat] = useState<IDotThreadConversation | null>(null);
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  const [summary, setSummary] = useState('');
  const answered = useRef(false);
  const conv = chat ? chatTarget(`chat:${chat.conversationId}`) : null;
  const machine = chat?.machineId as MachineId | undefined;
  const terminal = useAgentTerminal(useConversation(conv) ?? null);

  useEffect(() => {
    let active = true;
    let timer: number | undefined;
    const load = async () => {
      try {
        const ready = await openDotThreadConversation(root.id, topic);
        if (!active) return;
        if (!ready.conversationId) {
          timer = window.setTimeout(() => void load(), 1500);
          return;
        }
        const target = chatTarget(`chat:${ready.conversationId}`);
        if (target && answer && !answered.current) {
          answered.current = true;
          sendMessage(ready.machineId as MachineId, { conversationId: target, text: answer });
        }
        setChat(ready);
      } catch {
        if (active) setError(true);
      }
    };
    void load();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [answer, retry, root.id, topic]);

  const section = topic === undefined ? undefined : root.result?.topics?.[topic];
  const all = entries.length ? entries : [root];
  const wholeMorning = !section && (whole || all.length > 1 || (root.result?.topics?.length ?? 0) > 1);
  const label = wholeMorning
    ? 'Всё утро'
    : (section?.title ?? /^([^.!?…\n]{1,28})[.!?…]/u.exec(root.body)?.[1] ?? root.result?.title);
  const context = label || root.attachment?.title || 'Сообщение Метиса';
  const openTab = () => {
    if (!conv) return;
    openAsChat(conv);
    openConversation(conv);
    onClose();
  };
  const publishSummary = async () => {
    try {
      await publishDotThreadSummary(root.id, topic);
      setSummary('Итог в Повестке');
    } catch {
      setSummary('Итог пока недоступен');
    }
  };
  const resultOf = (message: IDotMessage): IDotMessage['result'] =>
    message.result ??
    (message.attachment?.kind === 'doc' && message.attachment.meta?.url
      ? { kind: 'doc' as const, title: message.attachment.title, url: message.attachment.meta.url }
      : undefined);
  const lead = (
    <div className="hx-dot__thread-column hx-dot__thread-lead">
      <div className="hx-dot__thread-context">В контексте: {context}</div>
      <div className="hx-dot__thread-root">
        <span className="hx-dot__author">
          <MetisMark className="hx-dot__author-mark" />
          {METIS_RU_NAME}
        </span>
        {section ? (
          <section>
            <b>{section.title}</b>
            <ul>
              {section.lines.map((line, i) => (
                <li key={i}>{line}</li>
              ))}
            </ul>
          </section>
        ) : (
          all.map((message) => {
            const result = resultOf(message);
            return (
              <div className="hx-dot__thread-entry" key={message.id}>
                {result && (result.meeting || result.relativeAt) && <DotLiveHeading result={result} />}
                {message.body && <p>{message.body}</p>}
                {result && result.kind !== 'watch' && (
                  <DotResultCard
                    result={result}
                    workerChatId={message.workerChatId}
                    workerMachineId={message.workerMachineId}
                  />
                )}
              </div>
            );
          })
        )}
      </div>
      {count > 0 && <div className="hx-dot__time">{countLabel(count)}</div>}
    </div>
  );

  return (
    <aside className="hx-dot__thread" role="dialog" aria-modal="true" aria-label="Тред">
      <header className="hx-dot__thread-head hx-dot__thread-column">
        <button type="button" aria-label="Назад к Метису" className="hx-dot__ib" onClick={onClose}>
          <Icon name="arrow-left" size="sm" />
        </button>
        <b>Тред</b>
        <span>
          · {label ? `${label} · ` : ''}
          {time.format(root.createdAt)}
        </span>
        <button type="button" className="hx-dot__thread-tab" onClick={openTab} disabled={!conv}>
          Во вкладке
          <Icon name="arrow-up-right" size="sm" />
        </button>
      </header>
      {conv && machine ? (
        <Suspense fallback={lead}>
          <ChatView
            conv={conv}
            machine={machine}
            lead={lead}
            dockExtra={{
              quotes: [],
              onRemoveQuote: () => {},
              wrap: (text) => text,
              onSent: () => {},
              placeholder: 'Ответить в треде…',
              tools: (
                <button
                  type="button"
                  className="hx-dot__thread-summary"
                  onClick={() => void publishSummary()}
                >
                  {summary || 'Итог в Повестку'}
                </button>
              ),
            }}
            onOpenTerminal={terminal.reveal}
            onRetryLoad={() => hub.client(machine)?.reconnectNow()}
            onShowBackground={openTab}
          />
          {terminal.header?.open && terminal.panel}
        </Suspense>
      ) : (
        <>
          {lead}
          <div className="hx-dot__thread-column hx-dot__thread-loading" role="status">
            {error ? (
              <>
                Не удалось открыть чат.
                <button
                  type="button"
                  onClick={() => {
                    setError(false);
                    setRetry(retry + 1);
                  }}
                >
                  Повторить
                </button>
              </>
            ) : (
              'Открываю чат…'
            )}
          </div>
        </>
      )}
    </aside>
  );
}
