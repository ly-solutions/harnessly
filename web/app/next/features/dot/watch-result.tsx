import { useState } from 'react';
import Icon from '@/next/ui/icon';
import type {
  IDotAction,
  IDotResult,
  IDotSource,
  IDotWatchChoice,
  IDotWatchSelection,
} from '@/next/features/dot/api';

export function WatchResult({
  result,
  sources,
  actions,
  onToggle,
  onAccept,
  onChoice,
}: {
  result: IDotResult;
  sources: IDotSource[];
  actions: IDotAction[];
  onToggle: (id: string, enabled: boolean) => Promise<void>;
  onAccept: (id: string) => Promise<void>;
  onChoice: (choice: IDotWatchChoice) => Promise<boolean>;
}) {
  const [busy, setBusy] = useState(false);
  const [custom, setCustom] = useState<Record<string, string>>({});
  const [optimistic, setOptimistic] = useState<IDotWatchChoice | null>(null);
  const choose = async (choice: IDotWatchChoice) => {
    setOptimistic(choice);
    try {
      return await onChoice(choice);
    } finally {
      setOptimistic(null);
    }
  };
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
      {result.ask?.map(({ name, question, options, selections = [] }, index) => {
        const pending = optimistic?.question === index ? optimistic : null;
        const byLabel = new Map(selections.map((item) => [item.label, item]));
        const rows: IDotWatchSelection[] = options
          .filter((label) => label !== 'Ни за чем' && label !== 'Укажу таблицу или метрику')
          .map((label) => byLabel.get(label) ?? { id: label, label, enabled: false });
        rows.push(...selections.filter((item) => item.custom && !item.removed));
        if (pending?.custom && !rows.some((item) => item.label === pending.label)) {
          rows.push({ id: pending.label, label: pending.label, enabled: pending.enabled, custom: true });
        }
        return (
          <div className="hx-dot__watch-row" key={name}>
            <Icon name="database" size="sm" />
            <div>
              <b>{name}</b>
              <span>{question}</span>
              <div className="hx-dot__watch-options" role="group" aria-label={question}>
                {rows
                  .filter((item) => !pending?.remove || pending.label !== item.label)
                  .map((item) => {
                    const enabled =
                      pending?.label === item.label
                        ? pending.enabled
                        : (sources.find((source) => source.id === item.sourceId)?.enabled ?? item.enabled);
                    return (
                      <div className="hx-dot__watch-option-row" key={item.id}>
                        <label className="hx-dot__watch-option">
                          <input
                            type="checkbox"
                            checked={enabled}
                            disabled={!!optimistic}
                            onChange={(event) =>
                              void choose({
                                question: index,
                                label: item.label,
                                enabled: event.currentTarget.checked,
                              })
                            }
                          />
                          <span className="hx-dot__watch-check" aria-hidden="true">
                            <Icon name="check" size="sm" />
                          </span>
                          <span>{item.label}</span>
                          {item.custom && <small>своё</small>}
                        </label>
                        {item.custom && (
                          <button
                            className="hx-dot__watch-remove"
                            type="button"
                            aria-label={`Убрать: ${item.label}`}
                            disabled={!!optimistic}
                            onClick={() =>
                              void choose({
                                question: index,
                                label: item.label,
                                enabled: false,
                                remove: true,
                              })
                            }
                          >
                            ×
                          </button>
                        )}
                        {item.error ? (
                          <span className="hx-dot__watch-choice-state">{item.error}</span>
                        ) : (
                          enabled &&
                          item.runId && <span className="hx-dot__watch-choice-state">Настраиваю…</span>
                        )}
                      </div>
                    );
                  })}
              </div>
              <form
                className="hx-dot__watch-custom"
                onSubmit={(event) => {
                  event.preventDefault();
                  const label = custom[name]?.trim();
                  if (!label || optimistic) return;
                  void choose({ question: index, label, enabled: true, custom: true }).then((ok) => {
                    if (ok) setCustom((prev) => ({ ...prev, [name]: '' }));
                  });
                }}
              >
                <input
                  aria-label={`Свой пункт: ${name}`}
                  placeholder="Добавить своё…"
                  maxLength={240}
                  value={custom[name] ?? ''}
                  onChange={(event) => {
                    const value = event.currentTarget.value;
                    setCustom((prev) => ({ ...prev, [name]: value }));
                  }}
                />
                <button
                  type="submit"
                  aria-label="Добавить свой пункт"
                  disabled={!!optimistic || !custom[name]?.trim()}
                >
                  <Icon name="arrow-up" size="sm" />
                </button>
              </form>
            </div>
          </div>
        );
      })}
    </div>
  );
}
