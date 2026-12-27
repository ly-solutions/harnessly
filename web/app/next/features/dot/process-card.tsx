import { useState } from 'react';
import { minutesUntil } from './live-time';
import Icon from '@/next/ui/icon';
import type { IDotProcess } from '@/next/features/dot/api';
import { useWidgetClock } from '@/next/features/widgetkit/clock';

const metaIcons = { machine: 'cpu', cost: 'coins', time: 'clock', commits: 'git-commit-horizontal' } as const;

export function ProcessCard({
  title,
  process,
  onStop,
}: {
  title?: string;
  process: IDotProcess;
  onStop?: () => void;
}) {
  const current = useWidgetClock();
  const remaining = process.etaAt ? minutesUntil(process.etaAt, current) : undefined;
  const [failedFrame, setFailedFrame] = useState<string | null>(null);
  const stages = process.stages ?? [];
  const active = stages.findIndex((stage) => stage.progress < 100);
  const running = active >= 0 || stages.length === 0;
  const preview = process.preview;
  const frame =
    preview?.kind === 'frame' && preview.url?.startsWith('https://') && failedFrame !== preview.url;
  const logs = preview?.kind === 'log' && preview.lines?.length ? preview.lines : null;
  return (
    <section className="hx-dot__process" aria-label={title || 'Ход процесса'}>
      {frame && (
        <figure>
          <img
            src={preview.url}
            alt={preview.label || 'Кадр процесса'}
            referrerPolicy="no-referrer"
            onError={() => setFailedFrame(preview.url ?? null)}
          />
          {preview.label && <figcaption>{preview.label}</figcaption>}
        </figure>
      )}
      {logs && <pre className="hx-dot__process-log">{logs.join('\n')}</pre>}
      {!frame && !logs && (
        <div className="hx-dot__process-preview-empty">
          <Icon name="eye-off" size="sm" />
          Превью недоступно, пришлю в конце
        </div>
      )}
      <div className="hx-dot__process-now">
        {running && <i aria-hidden="true" />}
        {(stages[active]?.label || title) && <b>{stages[active]?.label || title}</b>}
        {process.now && <span>{process.now}</span>}
        {running && remaining !== undefined && (
          <span className="hx-dot__process-eta">
            {remaining > 0 ? `Ещё ≈ ${remaining} мин` : 'Оценка истекла'}
          </span>
        )}
      </div>
      {!!stages.length && (
        <ol className="hx-dot__process-stages">
          {stages.map(({ label, progress, weight }, index) => (
            <li
              key={index}
              style={{ flexGrow: weight }}
              data-stage={progress >= 100 ? 'done' : index === active ? 'current' : 'next'}
              aria-current={index === active ? 'step' : undefined}
            >
              <span className="hx-dot__process-track">
                <i style={{ width: `${progress}%` }} />
              </span>
              <span title={label}>{label}</span>
            </li>
          ))}
        </ol>
      )}
      {(process.meta?.length || process.startedAt || (running && onStop)) && (
        <div className="hx-dot__process-footer">
          <div className="hx-dot__process-meta">
            {running && process.startedAt && current >= process.startedAt && (
              <span>
                <Icon name="clock" size="sm" />
                Идёт {Math.floor((current - process.startedAt) / 60_000)} мин
              </span>
            )}
            {process.meta
              ?.filter(({ kind }) => kind !== 'time' || !process.startedAt)
              .map(({ kind, text }, index) => (
                <span key={index} title={text}>
                  <Icon name={metaIcons[kind]} size="sm" />
                  {text}
                </span>
              ))}
          </div>
          {running && onStop && (
            <button type="button" className="hx-dot__action" onClick={onStop}>
              <Icon name="square" size="sm" />
              Остановить
            </button>
          )}
        </div>
      )}
    </section>
  );
}
