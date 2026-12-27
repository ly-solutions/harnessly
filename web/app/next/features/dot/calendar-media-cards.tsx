import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import Icon from '@/next/ui/icon';
import type { IDotAgendaEntry, IDotFile, IDotMedia, IDotMeeting } from './api';

import { meetingPhase, minutesUntil } from './live-time';

import './calendar-media-cards.css';
import { relativeTime, useWidgetClock } from '@/next/features/widgetkit/clock';

const clock = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit' });

const artifactIcons = {
  doc: ['Документ', 'file-text'],
  board: ['Доска', 'palette'],
  draft: ['Текст', 'text-quote'],
} as const;

export function MeetingCard({
  title,
  meeting,
  onChoice,
}: {
  title?: string;
  meeting: IDotMeeting;
  onChoice?: (value: string) => void;
}) {
  const [allArtifacts, setAllArtifacts] = useState(false);
  const now = useWidgetClock();
  const phase = meetingPhase(meeting, now);
  const past = phase === 'past';
  const joinUrl = meeting.joinUrl;
  const place = meeting.location ?? (meeting.locationUrl ? 'Место встречи' : undefined);
  const people = meeting.participants ?? [];
  const confirmed = people.filter((p) => p.confirmed).length;
  return (
    <section className="hx-dot-meeting" data-past={past} data-live={phase === 'live'}>
      <div className="hx-dot-meeting__when">
        <b>{clock.format(meeting.startsAt)}</b>
        {meeting.endsAt && <span>– {clock.format(meeting.endsAt)}</span>}
        <small>
          {phase === 'live' && (
            <span>
              <i aria-hidden="true" />
              идёт
            </span>
          )}
          {phase === 'soon' && relativeTime(meeting.startsAt, now)}
          {phase === 'live' && meeting.endsAt && `ещё ${minutesUntil(meeting.endsAt, now)} мин`}
          {phase === 'past' && 'закончилась'}
          {phase === 'started' && 'началась'}
        </small>
      </div>
      <div className="hx-dot-meeting__body">
        <b>{title}</b>
        {place && (
          <div className="hx-dot-meeting__place">
            <Icon name={joinUrl ? 'camera' : 'map-pin'} />
            {meeting.locationUrl ? (
              <a href={meeting.locationUrl} target="_blank" rel="noreferrer">
                {place}
              </a>
            ) : (
              place
            )}
          </div>
        )}
        {!!people.length && (
          <ul className="hx-dot-meeting__people" aria-label="Участники">
            {people.map((p, index) => (
              <li
                key={index}
                data-confirmed={!!p.confirmed}
                title={`${p.name} · ${p.confirmed ? 'Подтверждено' : 'Без подтверждения'}`}
              >
                {p.avatarUrl ? (
                  <img src={p.avatarUrl} alt={p.name} loading="lazy" referrerPolicy="no-referrer" />
                ) : (
                  <span aria-label={p.name}>
                    {p.name
                      .split(/\s+/)
                      .slice(0, 2)
                      .map((part) => Array.from(part)[0])
                      .join('')
                      .toUpperCase()}
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
        {(meeting.status || !!people.length) && (
          <small>{meeting.status ?? `Подтвердили ${confirmed} из ${people.length}`}</small>
        )}
        {!!meeting.prep?.length && (
          <div className="hx-dot-meeting__prep">
            <span>Обсудить</span>
            <ol>
              {meeting.prep.map((point, index) => (
                <li key={index}>{point}</li>
              ))}
            </ol>
          </div>
        )}
        {!!meeting.artifacts?.length && (
          <section className="hx-dot-meeting__prepared" aria-label="Подготовил к встрече">
            <span>Подготовил к встрече</span>
            <div className="hx-dot-meeting__artifacts">
              {meeting.artifacts.slice(0, allArtifacts ? undefined : 3).map((artifact, index) => {
                const [label, icon] = artifactIcons[artifact.kind];
                return (
                  <a key={index} href={artifact.url} target="_blank" rel="noreferrer">
                    <Icon name={icon} />
                    <span>
                      <b>{artifact.title}</b>
                      <small>{[label, artifact.details].filter(Boolean).join(' · ')}</small>
                    </span>
                    <Icon name="chevron-right" size="sm" />
                  </a>
                );
              })}
            </div>
            {meeting.artifacts.length > 3 && (
              <button
                type="button"
                className="hx-dot-meeting__more"
                aria-expanded={allArtifacts}
                onClick={() => setAllArtifacts(!allArtifacts)}
              >
                {allArtifacts ? 'Свернуть' : `Ещё ${meeting.artifacts.length - 3}`}
              </button>
            )}
          </section>
        )}
        {!past && (joinUrl || onChoice) && (
          <div className="hx-dot-meeting__actions">
            {joinUrl && (
              <a href={joinUrl} target="_blank" rel="noreferrer">
                Подключиться
              </a>
            )}
            {onChoice && (
              <button type="button" onClick={() => onChoice('Опоздаю на 10 минут')}>
                Опоздаю на 10 минут
              </button>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

export function AgendaCard({ entries }: { entries: IDotAgendaEntry[] }) {
  const now = useWidgetClock();
  return (
    <ol className="hx-dot-day" aria-label="Повестка дня">
      {entries.map((row, index) => (
        <li key={index} data-past={(row.endsAt ?? row.startsAt) < now} data-tone={row.tone}>
          <time dateTime={new Date(row.startsAt).toISOString()}>{clock.format(row.startsAt)}</time>
          <i aria-hidden="true" />
          <div>
            {row.title}
            {row.subtitle && <small>{row.subtitle}</small>}
          </div>
        </li>
      ))}
    </ol>
  );
}

export function FilesCard({ files }: { files: IDotFile[] }) {
  return (
    <ul className="hx-dot-files" aria-label="Вложения">
      {files.map((file, index) => {
        const extension = (file.type || file.name.match(/\.([a-z0-9]+)$/i)?.[1] || 'Файл').toUpperCase();
        const sheet = /^(XLSX?|CSV|ODS)$/.test(extension);
        const info = [file.size, file.details].filter(Boolean).join(' · ');
        return (
          <li key={index}>
            <span
              className="hx-dot-files__type"
              data-tone={sheet ? 'sheet' : extension === 'PDF' ? 'pdf' : undefined}
            >
              <Icon name={sheet ? 'file-spreadsheet' : 'file-text'} />
              {extension}
            </span>
            <span className="hx-dot-files__name">
              <b title={file.name}>{file.name}</b>
              {info && <small>{info}</small>}
            </span>
            <a
              href={file.url}
              target="_blank"
              rel="noreferrer"
              download={file.name}
              aria-label={`Скачать ${file.name}`}
            >
              <Icon name="download" />
            </a>
          </li>
        );
      })}
    </ul>
  );
}

export function MediaCard({ media }: { media: IDotMedia[] }) {
  const [selected, setSelected] = useState<IDotMedia>();
  const dialog = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    if (selected && !dialog.current?.open) dialog.current?.showModal();
  }, [selected]);

  return (
    <div className="hx-dot-media">
      {media.map((item, index) => (
        <button
          key={index}
          type="button"
          data-kind={item.kind}
          aria-label={item.title || (item.kind === 'video' ? 'Смотреть клип' : 'Открыть изображение')}
          onClick={() => setSelected(item)}
        >
          {(item.previewUrl || item.kind === 'image') && (
            <img src={item.previewUrl || item.url} alt="" loading="lazy" referrerPolicy="no-referrer" />
          )}
          {item.kind === 'video' && (
            <span className="hx-dot-media__play">
              <span>
                <Icon name="play" />
              </span>
            </span>
          )}
        </button>
      ))}
      {selected &&
        createPortal(
          <dialog
            ref={dialog}
            className="hx-dot-media__viewer"
            aria-label={selected?.title ?? 'Просмотр медиа'}
            onClose={() => setSelected(undefined)}
            onKeyDown={(event) => {
              if (event.key === 'Escape') event.stopPropagation();
            }}
            onPointerDown={(event) => event.stopPropagation()}
            onContextMenu={(event) => event.stopPropagation()}
            onClick={(event) => {
              event.stopPropagation();
              if (event.target === event.currentTarget) dialog.current?.close();
            }}
          >
            <div>
              <button type="button" aria-label="Закрыть просмотр" onClick={() => dialog.current?.close()}>
                <Icon name="x" />
              </button>
              {selected.kind === 'image' ? (
                <img src={selected.url} alt={selected.title ?? ''} referrerPolicy="no-referrer" />
              ) : (
                <video src={selected.url} poster={selected.previewUrl} controls playsInline />
              )}
            </div>
          </dialog>,
          document.body,
        )}
    </div>
  );
}
