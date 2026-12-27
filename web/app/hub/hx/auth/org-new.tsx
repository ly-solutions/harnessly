// /org/new on the new hub's kit: a name, the spaces to move in and, with none moved, the first tenant's name.
// Pessimistic like the old step: the button spins until the hub answers.
import { useEffect, useMemo, useState } from 'react';

import { navigate, Link } from '../../lib/router';
import { useSession } from '../../lib/session';
import { createOrgApi } from '../../org/api';
import { orgErrorText } from '../../org/api/errors';
import type { LooseSpace } from '../../org/api/onboarding';
import { dataMode, mockRole } from '../../org/mode';
import { Btn } from '../ui';
import { AuthFrame, Note } from './frame';

const NAME_MAX = 60;

export const HxOrgNew = () => {
  const { config, me } = useSession();
  const isCloud = (config as { edition?: string }).edition === 'cloud';
  const api = useMemo(() => createOrgApi(dataMode(), mockRole()), []);
  const [spaces, setSpaces] = useState<LooseSpace[] | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [useCase, setUseCase] = useState<'solo' | 'team'>('team');
  const [name, setName] = useState('');
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set());
  const [tenantName, setTenantName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let alive = true;
    api.looseSpaces().then(
      (list) => {
        if (!alive) return;
        setLoadError(null);
        setSpaces(list);
        setPicked(new Set(list.filter((s) => s.owner).map((s) => s.id)));
      },
      (e: unknown) => alive && setLoadError(e),
    );
    return () => {
      alive = false;
    };
  }, [api, attempt]);

  const clean = name.trim();
  const tenantClean = tenantName.trim();
  const tooLong = `Не длиннее ${NAME_MAX} знаков`;
  const nameError = clean.length > NAME_MAX ? tooLong : null;
  const tenantError = tenantClean.length > NAME_MAX ? tooLong : null;
  const needsTenant = spaces !== null && picked.size === 0;
  // Before the list came nothing is known of what to move: a create then would move nothing and say nothing.
  const canCreate =
    spaces !== null && clean !== '' && nameError === null && (!needsTenant || tenantError === null) && !busy;

  const toggle = (id: string) =>
    setPicked((cur) => {
      const next = new Set(cur);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  const create = async () => {
    setBusy(true);
    setError(null);
    try {
      const { slug } = await api.createOrg({
        name: clean,
        spaceIds: [...picked],
        ...(picked.size === 0 ? { tenantName: tenantClean } : {}),
      });
      // A new organization has no machine yet: the first step is to connect one.
      navigate(picked.size === 0 ? `/o/${slug}/all/machines?add=machine` : `/o/${slug}/all/overview`);
    } catch (e) {
      setError(orgErrorText(e));
      setBusy(false);
    }
  };

  return (
    <AuthFrame title="Новое пространство" tag={isCloud ? 'cloud' : 'хаб'} wide>
      {(me?.user.isAdmin || me?.spaces.some((s) => s.role === 'owner')) && (
        <Link className="hx-btn" data-variant="outline" to="/hub/notifications">
          Уведомления
        </Link>
      )}
      <form
        className="hxa__stack"
        onSubmit={(e) => {
          e.preventDefault();
          if (canCreate) void create();
        }}
      >
        <div className="hxa__pick" role="radiogroup" aria-label="Как вы планируете работать">
          <button
            type="button"
            className="hxa__pick-card"
            role="radio"
            aria-checked={useCase === 'solo'}
            data-on={useCase === 'solo' ? 'true' : undefined}
            onClick={() => setUseCase('solo')}
          >
            <div className="hxa__pick-head">
              <b>Для себя</b>
              <span className="hxa__pill" data-tone="ok">
                Личное
              </span>
            </div>
            <span className="hxa__pick-desc">Без команд и лишних настроек.</span>
          </button>
          <button
            type="button"
            className="hxa__pick-card"
            role="radio"
            aria-checked={useCase === 'team'}
            data-on={useCase === 'team' ? 'true' : undefined}
            onClick={() => setUseCase('team')}
          >
            <div className="hxa__pick-head">
              <b>С командой</b>
              <span className="hxa__pill">От 2 чел.</span>
            </div>
            <span className="hxa__pick-desc">Общие машины, окружение слоями, бюджеты и аналитика.</span>
          </button>
        </div>

        <label className="hxa__field">
          <span className="hxa__label">
            {useCase === 'solo' ? 'Название пространства' : 'Название компании или команды'}
          </span>
          <input
            className="hx-set__input"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={useCase === 'solo' ? 'Личное' : 'Например, Акме'}
            aria-invalid={nameError ? true : undefined}
            autoFocus
          />
          {nameError && <span className="hxa__err">{nameError}</span>}
        </label>

        {loadError != null && spaces === null && (
          <Note tone="danger">
            {orgErrorText(loadError)}{' '}
            <button
              type="button"
              className="hx-btn"
              data-variant="outline"
              onClick={() => setAttempt((n) => n + 1)}
            >
              Повторить
            </button>
          </Note>
        )}

        {spaces && spaces.length > 0 && (
          <fieldset className="hxa__checks">
            <legend className="hxa__label">Перенести существующие пространства</legend>
            {spaces.map((s) => (
              <label key={s.id} className="hxa__check" data-off={!s.owner || undefined}>
                <input
                  type="checkbox"
                  checked={picked.has(s.id)}
                  disabled={!s.owner || busy}
                  onChange={() => toggle(s.id)}
                />
                <span>{s.name}</span>
                {!s.owner && <small>переносит владелец</small>}
              </label>
            ))}
          </fieldset>
        )}

        {needsTenant && useCase === 'team' && (
          <label className="hxa__field">
            <span className="hxa__label">Первая команда</span>
            <input
              className="hx-set__input"
              value={tenantName}
              onChange={(e) => setTenantName(e.target.value)}
              placeholder="Основная"
              aria-invalid={tenantError ? true : undefined}
            />
            {tenantError && <span className="hxa__err">{tenantError}</span>}
          </label>
        )}

        {error && <Note tone="danger">{error}</Note>}
        <div className="hxa__actions">
          <Btn type="submit" variant="primary" size="lg" busy={busy} disabled={!canCreate}>
            Создать пространство
          </Btn>
        </div>
      </form>
    </AuthFrame>
  );
};
