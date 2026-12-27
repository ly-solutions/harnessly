// «Кто может запускать чаты» of the machine card: clean segmented mode picker + searchable people checklist.
import { useMemo, useState } from 'react';

import type { AccessChange, AccessLevel, AccessMode, MachineDetail } from '../../../org/api/machines';
import { Btn, Icon, initial } from '../../ui';
import { peopleWord } from './calc';

export const accessSummary = (d: MachineDetail): string => {
  const { machine: m, access, audience } = d;
  if (access.mode === 'pick') {
    const watch = access.people.filter((p) => p.level === 'view').length;
    return `Выбранные люди · ${access.people.length}${watch > 0 ? ` · смотрят ${watch}` : ''}`;
  }
  if (access.mode === 'team')
    return `Команда ${d.teamLabel ?? m.teamName ?? ''} · ${peopleWord(audience.team ?? 0)}${
      access.teamLevel === 'view' ? ' · только смотреть' : ''
    }`.replace('  ', ' ');
  if (access.mode === 'tenant') return `Все в пространстве · ${peopleWord(audience.tenant)}`;
  return 'Только владелец';
};

interface ModeOption {
  id: AccessMode;
  label: string;
}

const modeOptions = (d: MachineDetail): ModeOption[] => {
  const { machine: m } = d;
  const team = d.teamLabel ?? m.teamName ?? 'Команда';
  const all: Record<AccessMode, ModeOption> = {
    owner: { id: 'owner', label: 'Только владелец' },
    pick: { id: 'pick', label: 'Выбранные' },
    team: { id: 'team', label: team },
    tenant: { id: 'tenant', label: 'Все' },
  };
  const order: AccessMode[] = m.kind === 'shared' ? ['pick', 'team', 'tenant'] : ['owner', 'pick', 'team'];
  const ids = order.filter((id) =>
    id === 'owner' ? m.ownerName != null : id === 'team' ? m.teamName != null || d.teamLabel != null : true,
  );
  if (!ids.includes(d.access.mode)) ids.push(d.access.mode);
  return ids.map((id) => all[id]);
};

const LEVELS: [AccessLevel, string][] = [
  ['tasks', 'Задачи'],
  ['view', 'Просмотр'],
];

const LevelSeg = ({
  label,
  value,
  onChange,
}: {
  label: string;
  value: AccessLevel;
  onChange: (v: AccessLevel) => void;
}) => (
  <div className="hx-set__seg" role="radiogroup" aria-label={label} onClick={(e) => e.stopPropagation()}>
    {LEVELS.map(([v, text]) => (
      <button
        key={v}
        type="button"
        className="hx-set__seg-item"
        role="radio"
        aria-checked={value === v}
        onClick={() => onChange(v)}
      >
        {text}
      </button>
    ))}
  </div>
);

const sameList = (a: readonly string[], b: readonly string[]): boolean =>
  a.length === b.length && a.every((x) => b.includes(x));

const Editor = ({
  d,
  readOnly,
  onCancel,
  onSave,
}: {
  d: MachineDetail;
  readOnly: boolean;
  onCancel?: () => void;
  onSave: (change: AccessChange) => Promise<boolean>;
}) => {
  const [mode, setMode] = useState<AccessMode>(d.access.mode);
  const [picked, setPicked] = useState<string[]>(d.access.people.map((p) => p.id));
  const [levels, setLevels] = useState<Record<string, AccessLevel>>(() =>
    Object.fromEntries(d.access.people.filter((p) => p.level === 'view').map((p) => [p.id, 'view' as const])),
  );
  const [teamLevel, setTeamLevel] = useState<AccessLevel>(d.access.teamLevel ?? 'tasks');
  const [q, setQ] = useState('');
  const [saving, setSaving] = useState(false);

  const levelsOn =
    !!d.machine.accessLevels ||
    d.access.teamLevel === 'view' ||
    d.access.people.some((p) => p.level === 'view');

  const options = modeOptions(d);
  const empty = mode === 'pick' && picked.length === 0;

  const origPicked = d.access.people.map((p) => p.id);
  const origLevels = Object.fromEntries(
    d.access.people.filter((p) => p.level === 'view').map((p) => [p.id, 'view' as const]),
  );
  const dirty =
    mode !== d.access.mode ||
    (mode === 'team' && teamLevel !== (d.access.teamLevel ?? 'tasks')) ||
    (mode === 'pick' &&
      (!sameList(picked, origPicked) ||
        picked.some((id) => (levels[id] ?? 'tasks') !== (origLevels[id] ?? 'tasks'))));

  const visiblePeople = useMemo(() => {
    const needle = q.trim().toLowerCase();
    const list = needle ? d.candidates.filter((p) => p.name.toLowerCase().includes(needle)) : d.candidates;
    return [...list].sort((a, b) => {
      const aOn = picked.includes(a.id) ? 0 : 1;
      const bOn = picked.includes(b.id) ? 0 : 1;
      return aOn - bOn || a.name.localeCompare(b.name, 'ru');
    });
  }, [d.candidates, q, picked]);

  const toggle = (id: string) => {
    if (readOnly) return;
    setPicked((p) => (p.includes(id) ? p.filter((x) => x !== id) : [...p, id]));
  };

  const save = async () => {
    if (saving || empty || !dirty || readOnly) return;
    setSaving(true);
    try {
      const personIds = mode === 'pick' ? picked : [];
      await onSave({
        mode,
        personIds,
        levels: Object.fromEntries(
          personIds.filter((id) => levels[id] === 'view').map((id) => [id, 'view' as const]),
        ),
        ...(mode === 'team' && teamLevel === 'view' ? { teamLevel } : {}),
      });
    } finally {
      setSaving(false);
    }
  };

  const reset = () => {
    setMode(d.access.mode);
    setPicked(origPicked);
    setLevels(origLevels);
    setTeamLevel(d.access.teamLevel ?? 'tasks');
    onCancel?.();
  };

  return (
    <div className="md-edit" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      <div
        className="hx-set__seg"
        role="radiogroup"
        aria-label="Кто может запускать чаты"
        style={{ width: '100%' }}
      >
        {options.map((o) => (
          <button
            key={o.id}
            type="button"
            className="hx-set__seg-item"
            role="radio"
            aria-checked={mode === o.id}
            disabled={readOnly}
            style={{ flex: 1 }}
            onClick={() => setMode(o.id)}
          >
            {o.label}
          </button>
        ))}
      </div>

      {mode === 'owner' && (
        <div className="hx-set__card">
          <div className="hx-set__row">
            <div className="hx-set__row-text">
              <div className="hx-set__row-label">{d.machine.ownerName ?? 'Владелец'}</div>
              <div className="hx-set__row-desc">Личная машина — доступ только у владельца</div>
            </div>
            <span className="pill ok">Владелец</span>
          </div>
        </div>
      )}

      {mode === 'tenant' && (
        <div className="hx-set__card">
          <div className="hx-set__row">
            <div className="hx-set__row-text">
              <div className="hx-set__row-label">Все участники пространства</div>
              <div className="hx-set__row-desc">{peopleWord(d.audience.tenant)}</div>
            </div>
            <span className="pill ok">Открыто</span>
          </div>
        </div>
      )}

      {mode === 'team' && (
        <div className="hx-set__card">
          <div className="hx-set__row">
            <div className="hx-set__row-text">
              <div className="hx-set__row-label">{d.teamLabel ?? d.machine.teamName ?? 'Команда'}</div>
              <div className="hx-set__row-desc">{peopleWord(d.audience.team ?? 0)}</div>
            </div>
            {levelsOn && !readOnly ? (
              <LevelSeg
                label={`Что может команда ${d.teamLabel ?? d.machine.teamName ?? ''}`}
                value={teamLevel}
                onChange={setTeamLevel}
              />
            ) : (
              <span className="pill">{teamLevel === 'view' ? 'Просмотр' : 'Задачи'}</span>
            )}
          </div>
        </div>
      )}

      {mode === 'pick' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {d.candidates.length > 4 && (
            <label className="mo-search" style={{ width: '100%' }}>
              <Icon i="search" size="sm" />
              <input
                type="search"
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="Найти человека…"
                aria-label="Найти человека"
              />
              {q !== '' && (
                <button type="button" className="mo-search__x" aria-label="Очистить" onClick={() => setQ('')}>
                  <Icon i="x" size="sm" />
                </button>
              )}
            </label>
          )}
          <div
            className="hx-set__card"
            style={{ maxHeight: 320, overflowY: 'auto' }}
            role="list"
            aria-label="Участники с доступом"
          >
            {visiblePeople.length === 0 ? (
              <div className="mut2 sm" style={{ padding: '14px 16px' }}>
                Никого не нашлось
              </div>
            ) : (
              visiblePeople.map((p) => {
                const on = picked.includes(p.id);
                return (
                  <div
                    key={p.id}
                    className="hx-set__row"
                    role="listitem"
                    style={{ cursor: readOnly ? 'default' : 'pointer', gap: 10 }}
                    onClick={() => toggle(p.id)}
                  >
                    <div className="row" style={{ minWidth: 0, flex: 1, gap: 10 }}>
                      <input
                        type="checkbox"
                        checked={on}
                        disabled={readOnly}
                        aria-label={p.name}
                        onChange={() => toggle(p.id)}
                        onClick={(e) => e.stopPropagation()}
                      />
                      <span className="hx-avatar md-av">{initial(p.name)}</span>
                      <span
                        className="nm sm"
                        style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}
                      >
                        {p.name}
                      </span>
                    </div>
                    {on && levelsOn && !readOnly && (
                      <LevelSeg
                        label={`Что может ${p.name}`}
                        value={levels[p.id] ?? 'tasks'}
                        onChange={(v) => setLevels((l) => ({ ...l, [p.id]: v }))}
                      />
                    )}
                    {on && (!levelsOn || readOnly) && (
                      <span className="pill ok">{levels[p.id] === 'view' ? 'Просмотр' : 'Доступ'}</span>
                    )}
                  </div>
                );
              })
            )}
          </div>
          {empty && <span className="mut2 sm">Выберите хотя бы одного человека</span>}
        </div>
      )}

      {!readOnly && dirty && (
        <div className="md-edit__foot" style={{ marginTop: 4 }}>
          <Btn variant="ghost" size="sm" onClick={reset}>
            Сбросить
          </Btn>
          <button
            type="button"
            className="hx-btn md-save"
            data-variant="primary"
            data-size="sm"
            data-busy={saving ? '1' : '0'}
            aria-disabled={empty}
            onClick={() => void save()}
          >
            <span className="md-spin" aria-hidden="true" />
            {saving ? 'Сохраняем' : 'Сохранить'}
          </button>
        </div>
      )}
    </div>
  );
};

export const AccessSection = ({
  d,
  locked,
  onCancel,
  onSave,
}: {
  d: MachineDetail;
  editing?: boolean;
  locked: boolean;
  onEdit?: () => void;
  onCancel?: () => void;
  onSave: (change: AccessChange) => Promise<boolean>;
}) => {
  const m = d.machine;
  const may = (m.canShare ?? m.canManage) && !locked;
  return (
    <div className="sec" style={{ marginTop: 4 }}>
      <div className="row sp" style={{ marginBottom: 8 }}>
        <h4 style={{ margin: 0 }}>Кто может запускать чаты</h4>
        <span className="mut2 sm">{accessSummary(d)}</span>
      </div>
      <Editor
        key={`${m.id}:${d.access.mode}:${d.access.people.length}`}
        d={d}
        readOnly={!may}
        onCancel={onCancel}
        onSave={onSave}
      />
    </div>
  );
};
