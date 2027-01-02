// The second step of the move dialog: the models of the picked machine, by the account they run on, with what is left
// of it. A short list first; the rest under «Ещё N» or by the search. Voice and picture models are not here at all
// (plan.ts): a chat cannot go on with them.
import { useEffect, useRef, useState, type KeyboardEvent } from 'react';
import {
  findModels,
  sameOption,
  shownModels,
  type IMoveGroup,
  type IMoveOption,
} from '@/next/features/chat-move/plan';
import type { IMoveAgent } from '@/next/features/chat-move/api';
import { LEVEL, levelOf } from '@/next/features/limits/model';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';

export interface IMoveModelsProps {
  /** The machine as the sentences call it. */
  machine: string;
  groups: readonly IMoveGroup[];
  picked: IMoveOption | null;
  /** The chat's own model on that machine, when it has it. */
  own: IMoveOption | null;
  left: (agent: IMoveAgent, model: string) => number | null;
  onPick: (option: IMoveOption) => void;
}

const MoveModels = ({ machine, groups, picked, own, left, onPick }: IMoveModelsProps) => {
  const [query, setQuery] = useState('');
  const [opened, setOpened] = useState<ReadonlySet<string>>(new Set());
  const field = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const searching = query.trim() !== '';
  const found = searching ? findModels(groups, query) : groups;

  // A phone would bring its keyboard over the list before the person asked for the search.
  useEffect(() => {
    if (window.matchMedia?.('(pointer: fine)').matches) field.current?.focus();
  }, []);

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
    const rows = [...(list.current?.querySelectorAll<HTMLElement>('button') ?? [])];
    if (rows.length === 0) return;
    event.preventDefault();
    const at = rows.indexOf(document.activeElement as HTMLElement);
    const next = event.key === 'ArrowDown' ? at + 1 : at - 1;
    if (next < 0) field.current?.focus();
    else rows[Math.min(next, rows.length - 1)].focus();
  };

  return (
    <div className="hx-move__pane" onKeyDown={onKeyDown}>
      <label className="hx-move__find">
        <Icon name="search" size="sm" />
        <input
          ref={field}
          type="text"
          value={query}
          placeholder={t('next.moveVm.models.find')}
          aria-label={t('next.moveVm.models.find')}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key !== 'Enter') return;
            event.preventDefault();
            const first = searching ? found[0] : undefined;
            if (first) onPick({ agent: first.agent, model: first.models[0] });
          }}
        />
      </label>
      <div className="hx-move__models" ref={list}>
        {found.map((group) => {
          const mine = picked && sameOption(picked, { agent: group.agent, model: picked.model });
          const models =
            searching || opened.has(group.key)
              ? group.models
              : shownModels(group, mine ? picked.model.id : null);
          const rest = group.models.length - models.length;
          const remains = left(group.agent, group.models[0].id);
          return (
            <section key={group.key} className="hx-move__group">
              <h3 className="hx-move__gh">
                <span>{group.name}</span>
                {remains !== null && (
                  <span data-low={levelOf(remains) !== LEVEL.ok || undefined}>
                    {t('next.limits.left', { left: remains })}
                  </span>
                )}
              </h3>
              <div role="listbox" aria-label={group.name}>
                {models.map((model) => {
                  const option = { agent: group.agent, model };
                  const on = sameOption(picked, option);
                  return (
                    <button
                      key={model.id}
                      type="button"
                      role="option"
                      aria-selected={on}
                      className="hx-pk__row"
                      onClick={() => onPick(option)}
                    >
                      <span className="hx-pk__logo">
                        <i className="hx-agent" data-agent={group.mark} aria-hidden="true" />
                      </span>
                      <span className="hx-pk__nm">{model.label}</span>
                      {sameOption(own, option) && (
                        <span className="hx-pk__side">{t('next.moveVm.model.same')}</span>
                      )}
                      {on && <Icon name="check" size="sm" className="hx-pk__ck" />}
                    </button>
                  );
                })}
              </div>
              {rest > 0 && (
                <button
                  type="button"
                  className="hx-pk__row hx-move__more"
                  onClick={() => setOpened((now) => new Set(now).add(group.key))}
                >
                  <span className="hx-pk__logo">
                    <Icon name="chevron-down" size="sm" />
                  </span>
                  <span className="hx-pk__nm">{t('next.moveVm.models.more', { count: rest })}</span>
                </button>
              )}
            </section>
          );
        })}
        {found.length === 0 && (
          <p className="hx-move__nothing" role="status">
            {t('next.moveVm.models.none', { machine })}
          </p>
        )}
      </div>
    </div>
  );
};

export default MoveModels;
