import { useId, useState } from 'react';
import Icon from '@/next/ui/icon';
import type { IDotAction, IDotResult, IDotSource } from '@/next/features/dot/api';

export function WatchResult({
  result,
  sources,
  actions,
  onToggle,
  onAccept,
  onAnswer,
}: {
  result: IDotResult;
  sources: IDotSource[];
  actions: IDotAction[];
  onToggle: (id: string, enabled: boolean) => Promise<void>;
  onAccept: (id: string) => Promise<void>;
  onAnswer: (source: string, question: string, answer: string) => Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const [custom, setCustom] = useState<Record<string, string>>({});
  const [selected, setSelected] = useState<Record<string, string>>({});
  const group = useId();
  const completed = new Set(actions.filter((action) => action.done).map((action) => action.id));
  const pending = result.offer?.filter((row) => !completed.has(row.id)) ?? [];
  const run = async (action: () => Promise<void>) => {
    setBusy(true);
    try {
      await action();
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="hx-dot__watch-result">
      {!!result.added?.length && <strong>Начал следить</strong>}
      {result.added?.map((row) => {
        const enabled = sources.find((source) => source.id === row.id)?.enabled ?? true;
        return (
          <div className="hx-dot__watch-row" data-off={!enabled} key={row.id}>
            <Icon name="bell" size="sm" />
            <div>
              <b>{row.name}</b>
              <span>{row.what}</span>
            </div>
            <button type="button" disabled={busy} onClick={() => void run(() => onToggle(row.id, !enabled))}>
              {enabled ? 'Не следить' : 'Вернуть'}
            </button>
          </div>
        );
      })}
      {!!result.offer?.length && <strong>Можно следить</strong>}
      {result.offer?.map((row) => (
        <div className="hx-dot__watch-row" key={row.id}>
          <Icon name="bell" size="sm" />
          <div>
            <b>{row.name}</b>
            <span>{row.what}</span>
          </div>
          {completed.has(row.id) ? (
            <span>✓ Слежу</span>
          ) : (
            <button
              type="button"
              className="hx-dot__watch-offer"
              disabled={busy}
              onClick={() => void run(() => onAccept(row.id))}
            >
              + Следить
            </button>
          )}
        </div>
      ))}
      {!!pending.length && (
        <button
          type="button"
          className="hx-dot__watch-all"
          disabled={busy}
          onClick={() =>
            void run(async () => {
              for (const row of pending) await onAccept(row.id);
            })
          }
        >
          Следить за всем предложенным
        </button>
      )}
      {result.ask?.map(({ name, question, options }) => (
        <div className="hx-dot__watch-row" key={name}>
          <Icon name="database" size="sm" />
          <div>
            <b>{name}</b>
            <span>{question}</span>
            <div className="hx-dot__watch-options" role="radiogroup" aria-label={question}>
              {options.map((option) => (
                <label key={option} className="hx-dot__watch-option">
                  <input
                    type="radio"
                    name={`${group}-${name}`}
                    value={option}
                    checked={selected[name] === option}
                    disabled={busy}
                    onChange={() => {
                      setSelected((prev) => ({ ...prev, [name]: option }));
                      void run(() => onAnswer(name, question, option));
                    }}
                  />
                  {option}
                </label>
              ))}
            </div>
            <form
              className="hx-dot__watch-custom"
              onSubmit={(event) => {
                event.preventDefault();
                const answer = custom[name]?.trim();
                if (!answer || busy) return;
                void run(async () => {
                  await onAnswer(name, question, answer);
                  setCustom((prev) => ({ ...prev, [name]: '' }));
                  setSelected((prev) => ({ ...prev, [name]: '' }));
                });
              }}
            >
              <input
                aria-label={`Свой ответ: ${name}`}
                placeholder="Или напиши своё: что важно, как часто, о чём молчать…"
                value={custom[name] ?? ''}
                onChange={(event) => {
                  const value = event.currentTarget.value;
                  setCustom((prev) => ({ ...prev, [name]: value }));
                }}
              />
              <button
                type="submit"
                aria-label="Отправить свой ответ"
                disabled={busy || !custom[name]?.trim()}
              >
                <Icon name="arrow-up" size="sm" />
              </button>
            </form>
          </div>
        </div>
      ))}
    </div>
  );
}
