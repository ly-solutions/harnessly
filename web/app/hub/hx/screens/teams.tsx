// The «Команды» screen of the board «Хаб» (admin): the tenant's teams with their people, limits and the four tiles.
// Its own chunk: it loads when the person opens the section.
import './teams/teams.css';

import { Fragment, type CSSProperties, useCallback, useEffect, useMemo, useState } from 'react';

import { useNow } from '../../lib/hooks';
import { navigate, Redirect } from '../../lib/router';
import { useOrg } from '../../org/context';
import type { TenantInvite } from '../../org/api/tenant';
import { orgErrorText } from '../../org/api/errors';
import { kRub } from '../../org/format/teams';
import { Btn, Icon, initial } from '../ui';
import { Head } from '../shell';
import { InviteSheet, NewTeamSheet } from './teams/extra';
import { flatOf, kNum, rowOf, seenOf, toneOf } from './teams/model';
import { Empty, LoadFailed, Problem, TeamsSkeleton } from './teams/parts';
import { PersonOrTeamSheet, type Subject } from './teams/sheet';
import { TenantSheet } from './teams/tenant';
import { useTeams } from './teams/use-teams';
import { useUrl } from './teams/url';

const CARDS = ['p', 't', 'dlg'] as const;
type Tab = 'teams' | 'people' | 'invites';
const TABS: Tab[] = ['teams', 'people', 'invites'];

const PALETTE = ['#7b61ff', '#25a897', '#c8830b', '#3b82f6', '#d6409f', '#24ae56', '#e5484d'] as const;
const hueOf = (s: string): string => {
  let h = 0;
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0;
  return PALETTE[h % PALETTE.length]!;
};

const Meter = ({ spent, limit }: { spent: number; limit: number | null }) => {
  const tone = toneOf(spent, limit);
  const w = limit && limit > 0 ? Math.min(100, Math.round((spent / limit) * 100)) : 0;
  return (
    <span
      className="hd-meter"
      data-t={tone === 'risk' ? 'bad' : tone === 'warn' ? 'warn' : undefined}
      style={{ '--w': `${w}%` } as CSSProperties}
    >
      <i />
    </span>
  );
};

/** The invitations of the open tenants; they count in the tab and fill it. */
const useInvites = (tenants: { id: string; name: string }[], tick: number) => {
  const { api } = useOrg();
  const [list, setList] = useState<(TenantInvite & { tenant: string; tenantId: string })[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const ids = tenants.map((t) => t.id).join(',');
  useEffect(() => {
    let alive = true;
    Promise.all(
      tenants.map((t) =>
        api.tenantInvites(t.id).then(
          (l) => ({ ok: true as const, items: l.map((i) => ({ ...i, tenant: t.name, tenantId: t.id })) }),
          (e: unknown) => ({ ok: false as const, error: orgErrorText(e), tenant: t.name }),
        ),
      ),
    ).then((results) => {
      if (!alive) return;
      const items = results.flatMap((r) => (r.ok ? r.items : []));
      const failed = results.filter((r): r is { ok: false; error: string; tenant: string } => !r.ok);
      setList(items);
      setLoadError(
        failed.length === 0
          ? null
          : failed.length === 1
            ? `Не удалось загрузить приглашения (${failed[0]!.tenant}): ${failed[0]!.error}`
            : `Не удалось загрузить приглашения для ${failed.map((f) => f.tenant).join(', ')}`,
      );
    });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, ids, tick]);
  return [list, setList, loadError] as const;
};

const List = () => {
  const { scope, shell, api, base } = useOrg();
  const slug = scope.kind === 'org' ? 'all' : scope.tenant.slug;
  const { view, error, reload, refresh, problem, clearProblem, apply } = useTeams(slug);
  const url = useUrl(CARDS);
  const now = useNow(60_000);
  const [q, setQ] = useState('');
  const [tick, setTick] = useState(0);
  const [inviteError, setInviteError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [newTeamParent, setNewTeamParent] = useState<string | null>(null);

  const raw = url.get('tab');
  const tab: Tab = TABS.find((t) => t === raw) ?? 'teams';

  const pId = url.get('p');
  const tId = url.get('t');
  const dlg = url.get('dlg');
  const subject: Subject | null = pId
    ? { kind: 'person', id: pId }
    : tId && dlg === 'limit'
      ? { kind: 'team', id: tId }
      : null;

  const needle = q.trim();
  const flat = useMemo(() => (view ? flatOf(view, needle) : []), [view, needle]);
  const teamCount = view ? view.teams.filter((t) => t.id !== null).length : 0;
  // Where an invitation or a team goes: the open tenant; in «all» every tenant, and the form asks when there are several.
  const tenants = useMemo(
    () => (scope.kind === 'tenant' ? [scope.tenant] : shell.tenants),
    [scope, shell.tenants],
  );
  const [invites, setInvites, inviteLoadError] = useInvites(tenants, tick);
  const onChanged = useCallback(() => {
    refresh();
    setTick((n) => n + 1);
  }, [refresh]);

  const revoke = (i: TenantInvite & { tenantId: string }) => {
    const before = invites;
    setInvites((l) => l && l.filter((x) => !(x.id === i.id && x.tenantId === i.tenantId)));
    setInviteError(null);
    api.revokeInvite(i.tenantId, i.id).then(refresh, (e: unknown) => {
      setInvites(before);
      setInviteError(orgErrorText(e));
    });
  };

  const people = view ? view.teams.reduce((n, t) => n + t.people.length, 0) : 0;
  const nobody = view !== null && view.total === 0 && teamCount === 0;

  const tabs: [Tab, string][] = [
    ['teams', 'Команды'],
    ['people', `Люди · ${view ? people : ''}`.replace(/ · $/, '')],
    ['invites', `Приглашения · ${invites ? invites.length : (view?.notAccepted ?? 0)}`],
  ];

  const acts = view ? (
    <>
      {scope.kind === 'tenant' && (
        <Btn size="sm" icon="settings" data-variant="outline" onClick={() => url.open({ dlg: 'tenant' })}>
          Настройки
        </Btn>
      )}
      {view.can.createTeam && tenants.length > 0 && (
        <Btn
          size="sm"
          icon="plus"
          data-variant="outline"
          onClick={() => {
            setNewTeamParent(null);
            url.open({ dlg: 'new' });
          }}
        >
          Новая команда
        </Btn>
      )}
      {view.can.invite && tenants.length > 0 && (
        <Btn size="sm" variant="primary" icon="plus" onClick={() => url.open({ dlg: 'invite' })}>
          Пригласить
        </Btn>
      )}
    </>
  ) : undefined;

  const parentOptions = useMemo(() => {
    if (!view) return [];
    const blocks = view.teams.filter((t) => t.id !== null);
    const byId = new Map(blocks.map((b) => [b.id!, b]));
    const kids = new Map<string, (typeof blocks)[number][]>();
    const roots: (typeof blocks)[number][] = [];
    for (const b of blocks) {
      if (b.parentTeamId && byId.has(b.parentTeamId)) {
        const list = kids.get(b.parentTeamId) ?? [];
        list.push(b);
        kids.set(b.parentTeamId, list);
      } else {
        roots.push(b);
      }
    }
    const out: { id: string; name: string; tenantId?: string; depth: number }[] = [];
    const seen = new Set<string>();
    const walk = (b: (typeof blocks)[number], depth: number) => {
      const id = b.id!;
      if (seen.has(id) || depth > 16) return;
      seen.add(id);
      out.push({
        id,
        name: b.name,
        tenantId: b.tenantId ?? (scope.kind === 'tenant' ? scope.tenant.id : undefined),
        depth,
      });
      for (const c of kids.get(id) ?? []) walk(c, depth + 1);
    };
    for (const r of roots) walk(r, 0);
    return out;
  }, [view, scope]);

  const teamsTable = () => {
    if (!view) return null;
    const blocks = view.teams.filter((t) => t.id !== null);
    const noTeam = view.teams.find((t) => t.id === null);
    const allPeople = view.teams.flatMap((t) => t.people);
    const admins = allPeople.filter((p) => p.adminScope != null);
    const byId = new Map(blocks.map((b) => [b.id!, b]));
    const childrenOf = new Map<string, (typeof blocks)[number][]>();
    const rootBlocks: (typeof blocks)[number][] = [];
    for (const b of blocks) {
      if (b.parentTeamId && byId.has(b.parentTeamId)) {
        const list = childrenOf.get(b.parentTeamId) ?? [];
        list.push(b);
        childrenOf.set(b.parentTeamId, list);
      } else {
        rootBlocks.push(b);
      }
    }
    const groups = tenants
      .map((t) => ({
        tenant: t,
        teams: rootBlocks.filter(
          (b) => (b.tenantId ?? (scope.kind === 'tenant' ? scope.tenant.id : undefined)) === t.id,
        ),
      }))
      .filter((g) => g.teams.length > 0 || scope.kind === 'tenant');
    const known = new Set(groups.flatMap((g) => g.teams.map((b) => b.id)));
    const orphans = rootBlocks.filter((b) => !known.has(b.id));
    const showTenants = groups.length > 1;
    const firstTeamId = rootBlocks[0]?.id ?? null;
    const isTeamOpen = (id: string) =>
      expanded[id] !== undefined
        ? expanded[id]!
        : id === firstTeamId || (childrenOf.get(id)?.length ?? 0) > 0;
    const toggleTeam = (id: string) => setExpanded((e) => ({ ...e, [id]: !isTeamOpen(id) }));

    const renderTeamNode = (b: (typeof blocks)[number], depth: number, visited = new Set<string>()) => {
      const id = b.id!;
      if (visited.has(id) || depth > 16) return null;
      const nextVisited = new Set(visited);
      nextVisited.add(id);
      const kids = childrenOf.get(id) ?? [];
      const open = isTeamOpen(id);
      const col = hueOf(b.name);
      const padLeft = 20 + depth * 22;
      const mrs = b.people.reduce((n, p) => n + (p.mrsWeek ?? 0), 0);
      const canAddChild = view.can.createTeam || b.canManage === true;
      return (
        <div key={id} className="v2-tnode">
          <div className="v2-thead" style={{ paddingLeft: padLeft }} onClick={() => toggleTeam(id)}>
            <div className="v2-tname">
              <span className="v2-tchev">
                <Icon i={open ? 'chevron-down' : 'chevron-right'} size="sm" />
              </span>
              <span
                className="v2-tmark"
                style={{
                  background: `color-mix(in srgb, ${col} 15%, transparent)`,
                  color: col,
                }}
              >
                {initial(b.name)}
              </span>
              <div>
                <div className="nm">{b.name}</div>
                <div className="mut2 sm">
                  {b.people.length} чел.
                  {kids.length > 0 ? ` · ${kids.length} подком.` : ''}
                  {b.leadName ? ` · ${b.leadName}` : ''}
                </div>
              </div>
            </div>
            <div className="v2-tbud">
              <div className="row sp" style={{ gap: 6 }}>
                <b className="sm num">{kRub(b.spentRub)}</b>
                {b.limitRub !== null && <span className="mut2 sm num">/ {kNum(b.limitRub)}</span>}
              </div>
              <Meter spent={b.spentRub} limit={b.limitRub} />
            </div>
            <div className="v2-tmr" style={{ textAlign: 'right' }}>
              <span className="pill acc num">{mrs > 0 ? `${mrs} MR` : `${b.people.length} чел.`}</span>
            </div>
            <div
              style={{ display: 'flex', justifyContent: 'flex-end', gap: 4 }}
              onClick={(e) => e.stopPropagation()}
            >
              {canAddChild && (
                <Btn
                  variant="ghost"
                  size="sm"
                  shape="icon"
                  icon="plus"
                  title={`Создать подкоманду в «${b.name}»`}
                  aria-label={`Создать подкоманду в «${b.name}»`}
                  onClick={() => {
                    setNewTeamParent(id);
                    url.open({ dlg: 'new', t: null, p: null });
                  }}
                />
              )}
              {shell.features?.includes('env') && (
                <Btn
                  variant="ghost"
                  size="sm"
                  shape="icon"
                  icon="layers"
                  title={`Окружение «${b.name}»`}
                  aria-label={`Окружение «${b.name}»`}
                  onClick={() => navigate(`${base}/env?team=${encodeURIComponent(id)}`)}
                />
              )}
              <Btn
                variant="ghost"
                size="sm"
                shape="icon"
                icon="sliders-horizontal"
                title={`Настроить «${b.name}»`}
                aria-label={`Настроить «${b.name}»`}
                onClick={() => url.open({ t: id, dlg: 'limit', p: null })}
              />
            </div>
          </div>
          {open && (b.people.length > 0 || kids.length === 0) && (
            <div className="v2-tpeople" style={{ paddingLeft: padLeft + 26 }}>
              {b.people.length === 0 ? (
                <div className="mut2 sm" style={{ padding: '8px 10px' }}>
                  В команде пока никого нет
                </div>
              ) : (
                b.people.map((p) => {
                  const pCol = hueOf(p.name);
                  const limit = p.effective.source === 'tenant' ? null : p.effective.amountRub;
                  return (
                    <div
                      key={`${id}:${p.id}`}
                      className="v2-prow"
                      onClick={() => url.open({ p: p.id, t: null, dlg: null })}
                    >
                      <div className="row" style={{ minWidth: 0 }}>
                        <span className="hx-avatar hd-av sm" style={{ '--c': pCol } as CSSProperties}>
                          {initial(p.name)}
                        </span>
                        <div style={{ minWidth: 0 }}>
                          <div
                            className="nm sm"
                            style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}
                          >
                            {p.name}
                          </div>
                          <div className="mut2 sm">
                            {p.invited ? 'приглашён' : seenOf(p, now).text}
                            {p.machines != null ? ` · ${p.machines} узл.` : ''}
                          </div>
                        </div>
                      </div>
                      <div className="v2-prow__roles">
                        {p.role === 'lead' ? (
                          <span className="pill acc">Лид · {b.name}</span>
                        ) : (
                          <span className="pill">Участник</span>
                        )}
                        {p.invited && <span className="pill warn">Приглашён</span>}
                      </div>
                      <div className="v2-pnum sm num" style={{ textAlign: 'right' }}>
                        <b>{kRub(p.spentRub)}</b>
                        {limit !== null && <span className="mut2"> / {kNum(limit)}</span>}
                      </div>
                      <div
                        style={{ display: 'flex', justifyContent: 'flex-end' }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <button
                          type="button"
                          className="v2-rbtn v2-rbtn--ghost"
                          onClick={() => url.open({ p: p.id, t: null, dlg: null })}
                        >
                          Настроить
                        </button>
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          )}
          {open && kids.map((child) => renderTeamNode(child, depth + 1, nextVisited))}
        </div>
      );
    };

    return (
      <>
        {admins.length > 0 && (
          <div className="t-card viz-card dash-tile hd-card" style={{ marginBottom: 14 }}>
            <div className="ch">
              <h3>Администраторы пространства</h3>
              {view.can.invite && tenants.length > 0 && (
                <Btn size="sm" variant="outline" icon="plus" onClick={() => url.open({ dlg: 'invite' })}>
                  Добавить
                </Btn>
              )}
            </div>
            <div className="row" style={{ flexWrap: 'wrap', gap: 10 }}>
              {admins.map((a) => (
                <button
                  key={a.id}
                  type="button"
                  className="v2-seat"
                  onClick={() => url.open({ p: a.id, t: null, dlg: null })}
                >
                  <div className="row">
                    <span className="hx-avatar hd-av sm" style={{ '--c': hueOf(a.name) } as CSSProperties}>
                      {initial(a.name)}
                    </span>
                    <div style={{ textAlign: 'left' }}>
                      <div className="nm sm">{a.name}</div>
                      <div className="mut2 sm">
                        {a.adminScope === 'org' || a.adminScope === 'instance'
                          ? 'Админ пространства'
                          : 'Админ ветки'}
                      </div>
                    </div>
                  </div>
                  <span className="pill ok">Всё дерево</span>
                </button>
              ))}
            </div>
          </div>
        )}
        <div className="t-card viz-card dash-tile hd-card flat">
          <div className="ch">
            <h3>Структура команд</h3>
          </div>
          <div className="v2-tree">
            {showTenants
              ? groups.map(({ tenant, teams }) => {
                  const spent =
                    scope.kind === 'tenant' ? view.scope.spentRub : teams.reduce((n, b) => n + b.spentRub, 0);
                  const limit =
                    scope.kind === 'tenant' && view.scope.limitRub !== null
                      ? view.scope.limitRub
                      : teams.some((b) => b.limitRub !== null)
                        ? teams.reduce((n, b) => n + (b.limitRub ?? 0), 0)
                        : null;
                  const ppl =
                    scope.kind === 'tenant' ? view.total : teams.reduce((n, b) => n + b.people.length, 0);
                  const col = hueOf(tenant.name);
                  const own = scope.kind === 'tenant';
                  return (
                    <Fragment key={tenant.id}>
                      <div className="v2-tnode">
                        <div
                          className="v2-thead"
                          onClick={own ? () => url.open({ dlg: 'tenant' }) : undefined}
                        >
                          <div className="v2-tname">
                            <span className="v2-tchev">
                              <Icon i="chevron-down" size="sm" />
                            </span>
                            <span
                              className="v2-tmark"
                              style={{
                                background: `color-mix(in srgb, ${col} 15%, transparent)`,
                                color: col,
                              }}
                            >
                              {initial(tenant.name)}
                            </span>
                            <div>
                              <div className="nm">{tenant.name}</div>
                              <div className="mut2 sm">
                                {ppl} чел.{teams.length > 0 ? ` · ${teams.length} команд` : ''}
                              </div>
                            </div>
                          </div>
                          <div className="v2-tbud">
                            <div className="row sp" style={{ gap: 6 }}>
                              <b className="sm num">{kRub(spent)}</b>
                              {limit !== null && <span className="mut2 sm num">/ {kNum(limit)}</span>}
                            </div>
                            <Meter spent={spent} limit={limit} />
                          </div>
                          <div className="v2-tmr" style={{ textAlign: 'right' }}>
                            <span className="pill">{teams.length} внутри</span>
                          </div>
                          <div />
                        </div>
                      </div>
                      {teams.map((b) => renderTeamNode(b, 1))}
                    </Fragment>
                  );
                })
              : groups.flatMap(({ teams }) => teams.map((b) => renderTeamNode(b, 0)))}
            {orphans.map((b) => renderTeamNode(b, 0))}
            {noTeam && noTeam.people.length > 0 && (
              <div className="v2-tnode">
                <div className="v2-thead" onClick={() => toggleTeam('__none__')}>
                  <div className="v2-tname">
                    <span className="v2-tchev">
                      <Icon i={expanded.__none__ ? 'chevron-down' : 'chevron-right'} size="sm" />
                    </span>
                    <span
                      className="v2-tmark"
                      style={{ background: 'var(--hx-bg-hover)', color: 'var(--hx-fg-3)' }}
                    >
                      —
                    </span>
                    <div>
                      <div className="nm">Без команды</div>
                      <div className="mut2 sm">{noTeam.people.length} чел.</div>
                    </div>
                  </div>
                  <div className="v2-tbud">
                    <b className="sm num">{kRub(noTeam.spentRub)}</b>
                  </div>
                  <div />
                  <div />
                </div>
                {expanded.__none__ && (
                  <div className="v2-tpeople" style={{ paddingLeft: 46 }}>
                    {noTeam.people.map((p) => (
                      <div
                        key={p.id}
                        className="v2-prow"
                        onClick={() => url.open({ p: p.id, t: null, dlg: null })}
                      >
                        <div className="row" style={{ minWidth: 0 }}>
                          <span
                            className="hx-avatar hd-av sm"
                            style={{ '--c': hueOf(p.name) } as CSSProperties}
                          >
                            {initial(p.name)}
                          </span>
                          <div className="nm sm">{p.name}</div>
                        </div>
                        <div className="v2-prow__roles">
                          <span className="pill">Участник</span>
                        </div>
                        <div className="v2-pnum sm num" style={{ textAlign: 'right' }}>
                          <b>{kRub(p.spentRub)}</b>
                        </div>
                        <div
                          style={{ display: 'flex', justifyContent: 'flex-end' }}
                          onClick={(e) => e.stopPropagation()}
                        >
                          <button
                            type="button"
                            className="v2-rbtn v2-rbtn--ghost"
                            onClick={() => url.open({ p: p.id, t: null, dlg: null })}
                          >
                            Настроить
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      </>
    );
  };

  const peopleTable = () => (
    <>
      <div className="v2-bar">
        <label className="mo-search">
          <Icon i="search" size="sm" />
          <input
            type="search"
            placeholder="Поиск по имени или команде…"
            aria-label="Поиск по имени или команде"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') setQ('');
            }}
          />
          {q !== '' && (
            <button type="button" className="mo-search__x" aria-label="Очистить" onClick={() => setQ('')}>
              <Icon i="x" size="sm" />
            </button>
          )}
        </label>
      </div>
      <div className="t-card viz-card dash-tile hd-card flat">
        <div className="v2-pdir-head">
          <span>Человек</span>
          <span>Команды и роли</span>
          <span style={{ textAlign: 'right' }}>Расход / лимит</span>
          <span />
        </div>
        <div className="v2-list">
          {flat.length === 0 ? (
            <div className="hd-empty">Никого не нашли</div>
          ) : (
            flat.map(({ person: p, team }) => {
              const r = rowOf(p, now, null);
              const limit = p.effective.source === 'tenant' ? null : p.effective.amountRub;
              return (
                <div key={p.id} className="v2-pdir-row" onClick={() => url.open({ p: p.id })}>
                  <div className="row" style={{ minWidth: 0 }}>
                    <span className="hx-avatar hd-av sm" style={{ '--c': hueOf(p.name) } as CSSProperties}>
                      {r.ini}
                    </span>
                    <div style={{ minWidth: 0 }}>
                      <div
                        className="nm sm"
                        style={{ whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}
                      >
                        {p.name}
                      </div>
                      <div className="mut2 sm">
                        {p.invited ? 'не входил(а)' : seenOf(p, now).text}
                        {p.machines != null ? ` · ${p.machines} узл.` : ''}
                      </div>
                    </div>
                  </div>
                  <div className="v2-prow__roles">
                    {p.adminScope && <span className="pill ok">Админ</span>}
                    {team && team !== '—' && (
                      <span className={`pill${p.role === 'lead' ? ' acc' : ''}`}>
                        {p.role === 'lead' ? `Лид · ${team}` : team}
                      </span>
                    )}
                    {p.invited && <span className="pill warn">Приглашён</span>}
                  </div>
                  <div className="v2-pdir-bud v2-tbud">
                    <div className="row sp" style={{ gap: 6 }}>
                      <b className="sm num">{p.invited ? '—' : kRub(p.spentRub)}</b>
                      {!p.invited && limit !== null && <span className="mut2 sm num">/ {kNum(limit)}</span>}
                    </div>
                    {!p.invited && <Meter spent={p.spentRub} limit={limit} />}
                  </div>
                  <div
                    style={{ display: 'flex', justifyContent: 'flex-end' }}
                    onClick={(e) => e.stopPropagation()}
                  >
                    <button type="button" className="v2-rbtn" onClick={() => url.open({ p: p.id })}>
                      Настроить
                    </button>
                  </div>
                </div>
              );
            })
          )}
        </div>
      </div>
    </>
  );

  const invitesTable = () => (
    <>
      {inviteError && <Problem text={inviteError} onClose={() => setInviteError(null)} />}
      {inviteLoadError && <Problem text={inviteLoadError} onClose={() => setTick((n) => n + 1)} />}
      <div className="t-card viz-card dash-tile hd-card flat">
        <table className="tbl">
          <thead>
            <tr>
              <th>Почта</th>
              <th>Пространство</th>
              <th>Роль</th>
              <th>Действует до</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {(invites ?? []).length === 0 && (
              <tr>
                <td colSpan={5} className="hd-empty">
                  {inviteLoadError
                    ? 'Список приглашений не загружен'
                    : invites
                      ? 'Все приглашённые уже вошли'
                      : 'Загружаем'}
                </td>
              </tr>
            )}
            {(invites ?? []).map((i) => (
              <tr key={`${i.tenantId}/${i.id}`}>
                <td className="nm">{i.email ?? 'Ссылка-приглашение'}</td>
                <td>{i.tenant}</td>
                <td>{i.role === 'owner' ? 'админ' : 'участник'}</td>
                <td className="mut">{new Date(i.expiresAt).toLocaleDateString('ru-RU')}</td>
                <td className="num">
                  <Btn size="sm" data-variant="ghost" onClick={() => revoke(i)}>
                    Отозвать
                  </Btn>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );

  return (
    <>
      <Head title="Команды и люди" acts={acts} />
      <nav className="hx-set__nav hb-tabs hd-tabs">
        {tabs.map(([id, label]) => (
          <button
            key={id}
            type="button"
            className="hx-set__nav-item"
            aria-current={tab === id}
            onClick={() => url.put({ tab: id === 'teams' ? null : id })}
          >
            <span>{label}</span>
          </button>
        ))}
      </nav>

      {error != null ? (
        <LoadFailed error={error} onRetry={reload} />
      ) : !view ? (
        <TeamsSkeleton />
      ) : (
        <div>
          {problem && <Problem text={problem} onClose={clearProblem} />}
          {tab === 'teams' &&
            (nobody ? (
              <Empty>Здесь пока никого нет. Пригласите коллег или создайте команду</Empty>
            ) : (
              teamsTable()
            ))}
          {tab === 'people' && peopleTable()}
          {tab === 'invites' && invitesTable()}
        </div>
      )}

      {view && (
        <>
          <PersonOrTeamSheet
            subject={subject}
            view={view}
            apply={apply}
            problem={problem}
            onClose={() => url.close()}
          />
          <NewTeamSheet
            open={
              dlg === 'new' &&
              (view.can.createTeam || view.teams.some((t) => t.canManage && t.id === newTeamParent))
            }
            onClose={() => {
              setNewTeamParent(null);
              url.close();
            }}
            apply={apply}
            problem={problem}
            taken={view.teams.map((t) => t.name)}
            tenants={tenants}
            parentId={newTeamParent}
            allowRoot={view.can.createTeam}
            parents={
              view.can.createTeam
                ? parentOptions
                : parentOptions.filter((p) => view.teams.some((t) => t.id === p.id && t.canManage))
            }
          />
          {scope.kind === 'tenant' && (
            <TenantSheet
              open={dlg === 'tenant'}
              tenant={scope.tenant}
              view={view}
              apply={apply}
              problem={problem}
              onClose={() => url.close()}
            />
          )}
          {view.can.invite && tenants.length > 0 && (
            <InviteSheet
              open={dlg === 'invite'}
              presetTeam={dlg === 'invite' ? tId : null}
              tenants={tenants}
              teams={view.teams.flatMap((t) =>
                t.id === null
                  ? []
                  : [
                      {
                        id: t.id,
                        name: t.name,
                        tenantId: t.tenantId ?? (scope.kind === 'tenant' ? scope.tenant.id : undefined),
                      },
                    ],
              )}
              onClose={() => url.close()}
              onChanged={onChanged}
            />
          )}
        </>
      )}
    </>
  );
};

const Screen = () => {
  const { shell, base } = useOrg();
  // A lead has one team, and the section for it is «Команда».
  if (shell.viewer.role !== 'admin') return <Redirect to={`${base}/team`} />;
  return <List />;
};

export default Screen;
