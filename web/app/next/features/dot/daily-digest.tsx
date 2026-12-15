import { useEffect, useState } from 'react';
import CopyButton from '@/next/features/chat/copy-button';
import Icon from '@/next/ui/icon';
import { GrowText, WidgetTree, type IWidgetAction } from '@/next/features/widgetkit/widget-tree';
import {
  fetchDigestSettings,
  saveDigestSettings,
  type IDigestSettings,
  type IDotAction,
  type IDotResult,
} from './api';

export interface IDailyDigestInteractiveProps {
  messageId?: string;
  actions?: IDotAction[];
  busyAction?: string | null;
  draftEdits?: Record<string, string>;
  onDraftChange?: (key: string, text: string) => void;
  onDraftReset?: (key: string) => void;
  onSendDraft?: (action: IDotAction, text: string, editKey: string) => void;
  onChoice?: (choice: string) => void;
}

export function DailyDigestSections({
  sections,
  messageId,
  actions,
  busyAction,
  draftEdits,
  onDraftChange,
  onDraftReset,
  onSendDraft,
  onChoice,
}: {
  sections: NonNullable<IDotResult['sections']>;
} & IDailyDigestInteractiveProps) {
  const handleWidgetAction = (action: IWidgetAction) => {
    if (action.action === 'open' && action.url) window.open(action.url, '_blank', 'noopener');
    else if (action.action === 'reply' && action.text) onChoice?.(action.text);
    else if (action.action === 'choose' && action.picked?.length) onChoice?.(action.picked.join(', '));
  };

  return (
    <div className="hx-dot__daily-digest">
      {sections.map((section, sectionIndex) => (
        <section key={section.title} className="hx-dot__digest-section" data-ctx="mid">
          <h3>{section.title}</h3>
          {section.points.map((point, index) => {
            const draft = point.draft;
            const sendAction = draft?.actionId
              ? actions?.find((a) => a.id === draft.actionId && a.kind === 'send_tg')
              : undefined;
            const sent = !!sendAction?.done;
            const editKey = `${messageId ?? 'digest'}:${draft?.actionId ?? `${sectionIndex}:${index}`}`;
            const currentText = draft ? (draftEdits?.[editKey] ?? draft.text) : '';
            const changed =
              !!draft && draftEdits?.[editKey] !== undefined && draftEdits[editKey] !== draft.text;
            const sending =
              !!sendAction &&
              (sendAction.sending || (!!messageId && busyAction === `${messageId}:${sendAction.id}`));
            const editable = !!draft && !sent && !!onDraftChange;
            return (
              <div
                className="hx-dot__digest-point"
                key={index}
                data-ctx={
                  sectionIndex === sections.length - 1 && index === section.points.length - 1 ? 'end' : 'mid'
                }
              >
                <p>
                  <strong>{point.label}</strong> {point.text}
                </p>
                {point.tree && (
                  <WidgetTree
                    node={point.tree}
                    onAction={onChoice ? handleWidgetAction : undefined}
                    readOnly={!onChoice}
                  />
                )}
                {draft && (
                  <div className="hx-dot__object hx-dot__draft" data-live={editable}>
                    <div className="hx-dot__draft-recipient">
                      <b>{draft.recipient}</b>
                      <div className="hx-dot__draft-tools">
                        {editable && changed && onDraftReset && (
                          <span className="hx-dot__draft-changed">
                            изменено ·{' '}
                            <button type="button" onClick={() => onDraftReset(editKey)} disabled={sending}>
                              вернуть
                            </button>
                          </span>
                        )}
                        <CopyButton
                          text={currentText}
                          caption={{
                            className: 'hx-dot__draft-copy',
                            idle: 'Копировать',
                            done: 'Скопировано',
                            duration: 1600,
                          }}
                        />
                      </div>
                    </div>
                    {editable ? (
                      <GrowText
                        className="hx-dot__draft-input"
                        aria-label={`Черновик — ${draft.recipient}`}
                        value={currentText}
                        maxLength={4000}
                        rows={3}
                        disabled={sending}
                        onChange={(event) => onDraftChange(editKey, event.currentTarget.value)}
                        onPointerDown={(event) => event.stopPropagation()}
                        onClick={(event) => event.stopPropagation()}
                        onContextMenu={(event) => event.stopPropagation()}
                      />
                    ) : (
                      <p>{draft.text}</p>
                    )}
                  </div>
                )}
                <div className="hx-dot__digest-actions">
                  {sendAction && !sent && onSendDraft && (
                    <button
                      type="button"
                      className="hx-dot__action"
                      data-main="true"
                      aria-label={`Отправить — ${draft?.recipient ?? ''}`}
                      disabled={sending || !currentText.trim()}
                      onClick={() => onSendDraft(sendAction, currentText, editKey)}
                    >
                      <Icon name="send" size="sm" />
                      {sending ? 'Отправляю…' : 'Отправить в Telegram'}
                    </button>
                  )}
                  {sendAction && sent && (
                    <span className="hx-dot__done">
                      <Icon name="check" size="sm" />
                      {['Отправил в Telegram', draft?.recipient].filter(Boolean).join(' · ')}
                    </span>
                  )}
                  <a className="hx-dot__digest-action" href={point.url} target="_blank" rel="noreferrer">
                    {point.action}
                  </a>
                </div>
                <div className="hx-dot__digest-source">
                  {point.area === 'life' ? 'Жизнь' : 'Работа'} ·{' '}
                  <a href={point.url} target="_blank" rel="noreferrer">
                    {point.source}
                  </a>{' '}
                  ·{' '}
                  <time dateTime={point.at}>
                    {new Intl.DateTimeFormat('ru-RU', {
                      day: 'numeric',
                      month: 'short',
                      hour: '2-digit',
                      minute: '2-digit',
                      timeZone: 'Europe/Moscow',
                    }).format(new Date(point.at))}{' '}
                    МСК
                  </time>
                </div>
              </div>
            );
          })}
        </section>
      ))}
    </div>
  );
}

export function DigestScheduleSettings() {
  const [settings, setSettings] = useState<IDigestSettings[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  useEffect(() => {
    let disposed = false;
    void fetchDigestSettings().then(
      (value) => {
        if (!disposed) setSettings(value);
      },
      () => {
        if (!disposed) setError('Не удалось загрузить расписание сводок');
      },
    );
    return () => {
      disposed = true;
    };
  }, []);
  const save = async (value: IDigestSettings) => {
    setSaving(true);
    setError('');
    try {
      setSettings(await saveDigestSettings(value));
    } catch {
      setError('Не удалось сохранить расписание сводок');
    } finally {
      setSaving(false);
    }
  };
  return (
    <>
      {settings.map((entry) => {
        const label = entry.kind === 'morning' ? 'Утренняя сводка' : 'Вечерняя сводка';
        return (
          <form
            className="hx-dot__sheet-row"
            key={entry.kind}
            onSubmit={(event) => {
              event.preventDefault();
              const time = new FormData(event.currentTarget).get('time');
              if (typeof time === 'string' && time && time !== entry.time) void save({ ...entry, time });
            }}
          >
            <label>
              {label}{' '}
              <input
                key={entry.time}
                type="time"
                defaultValue={entry.time}
                disabled={saving}
                name="time"
                required
              />{' '}
              МСК
            </label>
            <button type="submit" disabled={saving}>
              Сохранить
            </button>
            <button
              type="button"
              className="hx-dot__switch"
              role="switch"
              aria-label={label}
              aria-checked={entry.enabled}
              disabled={saving}
              onClick={() => void save({ ...entry, enabled: !entry.enabled })}
            >
              <i />
            </button>
          </form>
        );
      })}
      {error && <p role="alert">{error}</p>}
    </>
  );
}
