import { DailyDigestSections, type IDailyDigestInteractiveProps } from './daily-digest';
import '@/next/features/dot/catalog.css';
import { AgendaCard, FilesCard, MediaCard, MeetingCard } from '@/next/features/dot/calendar-media-cards';
import Icon from '@/next/ui/icon';
import CopyButton from '@/next/features/chat/copy-button';
import { AppViewHost } from '@/next/features/app-views/host';
import ChatWidget from '@/next/features/app-views/chat-widget';
import { chatTarget } from '@/next/features/app-views/agents';
import type { MachineId } from '@/next/protocol/v2';
import { ProcessCard } from '@/next/features/dot/process-card';
import { MetricCard } from '@/next/features/dot/metric-card';
import type { IDotResult } from '@/next/features/dot/api';
import { GrowText, WidgetTree, type IWidgetAction } from '@/next/features/widgetkit/widget-tree';

function Sparkline({ points }: { points: number[] }) {
  if (points.length < 2) return null;
  const min = Math.min(...points);
  const max = Math.max(...points);
  const path = points
    .map((point, index) => {
      const x = (index * 240) / (points.length - 1);
      const y = 33 - ((point - min) * 28) / (max - min || 1);
      return `${index === 0 ? 'M' : 'L'} ${x} ${y}`;
    })
    .join(' ');
  return (
    <svg viewBox="0 0 240 36" aria-label="Динамика показателя" role="img">
      <path d={path} fill="none" stroke="currentColor" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

export function DotResultCard({
  result,
  inlineDraft,
  digestProps,
  onChoice,
  onTake,
  onStop,
  workerChatId,
  workerMachineId,
}: {
  result: IDotResult;
  inlineDraft?: {
    text: string;
    changed: boolean;
    disabled: boolean;
    onChange: (text: string) => void;
    onReset: () => void;
  };
  digestProps?: Omit<IDailyDigestInteractiveProps, 'onChoice'>;
  onChoice?: (choice: string) => void;
  onTake?: () => void;
  onStop?: () => void;
  workerChatId?: string;
  workerMachineId?: string;
}) {
  const title = result.title;
  const url = result.url?.startsWith('https://') ? result.url : undefined;

  if (result.kind === 'daily_digest')
    return result.sections?.length ? (
      <DailyDigestSections sections={result.sections} {...digestProps} onChoice={onChoice} />
    ) : null;
  if (result.kind === 'text') return null;
  // A message is the feed's own draft: what the person edits here is what «Отправить» sends. The hub's tree of it
  // would keep the edits to itself.
  if (result.tree && result.kind !== 'message') {
    // A widget of primitives: reply and choose go to the thread as the person's answer, open opens the link.
    const act = (action: IWidgetAction) => {
      if (action.action === 'open' && action.url) window.open(action.url, '_blank', 'noopener');
      // The process card's «Остановить» stops the run itself, as its own card did.
      else if (result.kind === 'process' && onStop && action.text?.startsWith('Остановить процесс')) onStop();
      else if (action.action === 'reply' && action.text) onChoice?.(action.text);
      else if (action.action === 'choose' && action.picked?.length) onChoice?.(action.picked.join(', '));
    };
    return <WidgetTree node={result.tree} onAction={act} readOnly={!onChoice && !onStop} />;
  }
  if (result.kind === 'meeting')
    return result.meeting ? <MeetingCard title={title} meeting={result.meeting} onChoice={onChoice} /> : null;
  if (result.kind === 'agenda') return result.agenda?.length ? <AgendaCard entries={result.agenda} /> : null;
  if (result.kind === 'files') return result.files?.length ? <FilesCard files={result.files} /> : null;
  if (result.kind === 'media') return result.media?.length ? <MediaCard media={result.media} /> : null;

  if (result.kind === 'doc') {
    const points = result.points?.filter((point) => typeof point !== 'number') ?? [];
    const plurals = new Intl.PluralRules('ru');
    const info = [
      result.storyCount &&
        `${result.storyCount} ${{ one: 'история', few: 'истории' }[plurals.select(result.storyCount) as 'one' | 'few'] ?? 'историй'}`,
      result.readingMinutes &&
        `${result.readingMinutes} ${{ one: 'минута', few: 'минуты' }[plurals.select(result.readingMinutes) as 'one' | 'few'] ?? 'минут'} чтения`,
    ]
      .filter(Boolean)
      .join(' · ');
    return (
      <div className="hx-dot__object hx-dot__doc">
        <div className="hx-dot__doc-meta">
          <Icon name="file-text" size="sm" />
          <span>{result.period ? `Документ · ${result.period}` : 'Документ'}</span>
        </div>
        <strong className="hx-dot__doc-title">{title || 'Документ'}</strong>
        {points.length > 0 && (
          <ol className="hx-dot__doc-points">
            {points.map(({ title, meaning }, i) => (
              <li key={i}>
                <b>{title}</b>
                <span>{meaning}</span>
              </li>
            ))}
          </ol>
        )}
        {(info || url) && (
          <div className="hx-dot__doc-footer">
            {info && <span>{info}</span>}
            {url && (
              <a href={url} target="_blank" rel="noreferrer">
                Открыть документ →
              </a>
            )}
          </div>
        )}
      </div>
    );
  }
  if (result.kind === 'digest') {
    return (
      <div className="hx-dot__digest">
        {result.topics?.map(({ title, lines }, index) => (
          <section aria-label={title} data-dot-topic={index} key={index}>
            <strong>{title}</strong>
            <ul>
              {lines.map((text, i) => (
                <li key={i}>{text}</li>
              ))}
            </ul>
          </section>
        ))}
        {url && (
          <a href={url} target="_blank" rel="noreferrer">
            Открыть документ
          </a>
        )}
      </div>
    );
  }
  if (result.kind === 'choice') {
    if (!onChoice) return null;
    return (
      <div className="hx-dot__choices">
        {result.choices?.map((choice, index) => (
          <button
            type="button"
            className="hx-dot__action"
            data-main={index === 0}
            key={choice}
            onClick={() => onChoice(choice)}
          >
            {choice}
          </button>
        ))}
      </div>
    );
  }
  if (result.kind === 'ticket') {
    return (
      <div className="hx-dot__object hx-dot__ticket">
        <div className="hx-dot__ticket-main">
          <b>{title}</b>
          <div className="hx-dot__route">
            <div>
              <strong>{result.from}</strong>
              <span>{result.departure}</span>
            </div>
            <div className="hx-dot__route-line">
              <span>{result.duration}</span>
              <span className="hx-dot__route-track">
                <Icon name="plane" size="sm" />
              </span>
            </div>
            <div>
              <strong>{result.to}</strong>
              <span>{result.arrival}</span>
            </div>
          </div>
          {result.text && <span>{result.text}</span>}
        </div>
        {(result.value || result.subtitle || url || onTake) && (
          <div className="hx-dot__ticket-stub">
            <strong>{result.value}</strong>
            <span>{result.subtitle}</span>
            {onTake ? (
              <button type="button" className="hx-dot__action" data-main="true" onClick={onTake}>
                Взять
              </button>
            ) : (
              url && (
                <a href={url} target="_blank" rel="noreferrer">
                  Открыть рейс
                </a>
              )
            )}
          </div>
        )}
      </div>
    );
  }
  if (result.kind === 'deal') {
    return (
      <div className="hx-dot__object hx-dot__deal">
        <div className="hx-dot__object-head">
          <span className="hx-dot__object-icon" aria-hidden="true">
            {(title ?? 'С').slice(0, 1)}
          </span>
          <div>
            <b>{title}</b>
            <span>{result.subtitle}</span>
          </div>
          <strong>{result.value}</strong>
        </div>
        {!!result.stages?.length && (
          <ol className="hx-dot__stages">
            {result.stages.map((stage, i) => (
              <li
                key={stage}
                aria-current={i === result.stage ? 'step' : undefined}
                data-past={i < (result.stage ?? 0)}
              >
                {stage}
              </li>
            ))}
          </ol>
        )}
        {url && (
          <a href={url} target="_blank" rel="noreferrer">
            Открыть сделку
          </a>
        )}
      </div>
    );
  }
  if (result.kind === 'process')
    return result.process ? <ProcessCard title={title} process={result.process} onStop={onStop} /> : null;
  if (result.kind === 'metric' || result.kind === 'alert') {
    if (result.metric?.series.length) return <MetricCard title={title} metric={result.metric} />;
    return (
      <div className="hx-dot__object hx-dot__metric">
        <div>
          <b>{title}</b>
          <strong>{result.value}</strong>
          <span>{result.subtitle || result.text}</span>
        </div>
        <Sparkline points={result.points?.filter((point) => typeof point === 'number') ?? []} />
        {result.kind === 'alert' && url && (
          <a href={url} target="_blank" rel="noreferrer">
            Открыть алерт
          </a>
        )}
      </div>
    );
  }
  if (result.kind === 'message') {
    return (
      <div className="hx-dot__object hx-dot__draft" data-live={!!inlineDraft}>
        <div className="hx-dot__draft-recipient">
          <b>{result.recipient || title}</b>
          <div className="hx-dot__draft-tools">
            {inlineDraft?.changed && (
              <span className="hx-dot__draft-changed">
                изменено ·{' '}
                <button type="button" onClick={inlineDraft.onReset} disabled={inlineDraft.disabled}>
                  вернуть
                </button>
              </span>
            )}
            <CopyButton
              text={inlineDraft?.text ?? result.text ?? ''}
              caption={{
                className: 'hx-dot__draft-copy',
                idle: 'Копировать',
                done: 'Скопировано',
                duration: 1600,
              }}
            />
          </div>
        </div>
        {inlineDraft ? (
          <GrowText
            className="hx-dot__draft-input"
            aria-label="Текст черновика"
            value={inlineDraft.text}
            maxLength={4000}
            rows={2}
            disabled={inlineDraft.disabled}
            onChange={(event) => inlineDraft.onChange(event.currentTarget.value)}
            onPointerDown={(event) => event.stopPropagation()}
            onClick={(event) => event.stopPropagation()}
            onContextMenu={(event) => event.stopPropagation()}
          />
        ) : (
          <p>{result.text}</p>
        )}
      </div>
    );
  }
  if (result.kind === 'image') {
    if (!url) return null;
    return (
      <figure className="hx-dot__object hx-dot__image" data-tone={result.tone}>
        <img src={url} alt={result.text || title || ''} loading="lazy" />
        {title && <figcaption>{title}</figcaption>}
      </figure>
    );
  }
  if (result.kind === 'widget') {
    const conversation = chatTarget(`chat:${workerChatId ?? ''}`);
    if (!conversation || !workerMachineId || !result.widgetId) return null;
    return (
      <div className="hx-dot__object hx-dot__widget">
        <AppViewHost.Provider value={{ machine: workerMachineId as MachineId, conversation }}>
          <ChatWidget id={result.widgetId} readOnly />
        </AppViewHost.Provider>
      </div>
    );
  }
  const description = (
    <>
      <span className="hx-dot__object-icon">
        <Icon
          name={
            result.kind === 'mr'
              ? 'git-pull-request'
              : result.kind === 'issue'
                ? 'square-check-big'
                : 'file-text'
          }
          size="sm"
        />
      </span>
      <span>
        <b>{title || (result.kind === 'file' ? 'Файл' : 'Документ')}</b>
        <span>{result.subtitle || result.text}</span>
      </span>
      {result.status && <span>{result.status}</span>}
    </>
  );
  const style = 'hx-dot__object hx-dot__object-head';
  return url ? (
    <a className={style} data-tone={result.tone} href={url} target="_blank" rel="noreferrer">
      {description}
    </a>
  ) : (
    <div className={style} data-tone={result.tone}>
      {description}
    </div>
  );
}
