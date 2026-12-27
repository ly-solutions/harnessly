// The «Окружение» screen — 1-in-1 with hab-harnessly-v2:
// searchable scope picker + breadcrumb + summary, 4 focused category tabs, Own vs Inherited clean rows.
import { useEffect, useMemo, useRef, useState } from 'react';

import type { CatalogKind, EnvEntryRow } from '../../../hub-api/env';
import { useOrg } from '../../org/context';
import { Head } from '../shell';
import { Btn, Icon } from '../ui';
import '../styles/env.css';
import { reposOf, useActions } from './env/actions';
import { AddHome, AddKind, AddLink } from './env/add';
import { ApplyMenu } from './env/apply';
import { Empty, isNotEnabled, LoadFailed, Skeleton } from './env/bits';
import { type SheetCtx, type SheetMode } from './env/ctx';
import { CopyBody } from './env/copy';
import { ItemBody } from './env/item';
import { LogsBody } from './env/logs';
import { ScopePicker } from './env/picker';
import { AgentProposals } from './env/proposals';
import { TestBody } from './env/sandbox';
import { chainOf, firstTarget, metaOf, same, type Target } from './env/scope';
import { Sheet } from './env/sheet';
import { OwnAdd } from './env/own';
import { useCatalog, useEnvData } from './env/state';
import { Toast, useToast } from './env/toast';

type CatId = 'mcp' | 'skill' | 'repo' | 'secret';

interface CatSpec {
  id: CatId;
  label: string;
  icon: string;
  addLabel: string;
  addKind?: CatalogKind;
}

const CATS: readonly CatSpec[] = [
  { id: 'mcp', label: 'Инструменты (MCP)', icon: 'plug', addLabel: 'Подключить MCP', addKind: 'mcp' },
  { id: 'skill', label: 'Скиллы и правила', icon: 'book-open', addLabel: 'Добавить скилл', addKind: 'skill' },
  { id: 'repo', label: 'Репозитории', icon: 'git-branch', addLabel: 'Подключить репо', addKind: 'repo' },
  { id: 'secret', label: 'Секреты', icon: 'key-round', addLabel: 'Добавить секрет', addKind: 'access' },
];

const matchCat = (kind: CatalogKind, cat: CatId): boolean => {
  if (cat === 'mcp') return kind === 'mcp' || kind === 'app';
  if (cat === 'skill')
    return (
      kind === 'skill' ||
      kind === 'doc' ||
      kind === 'plugin' ||
      kind === 'claude-settings' ||
      kind === 'script'
    );
  if (cat === 'repo') return kind === 'repo';
  return kind === 'access' || kind === 'provider';
};

const SHEET_LABEL: Record<SheetMode['mode'], string> = {
  add: 'Добавить в окружение',
  edit: 'Пункт окружения',
  view: 'Пункт окружения',
  copy: 'Скопировать из другой команды',
  test: 'Проверить в песочнице',
  logs: 'Логи',
};

const rowStatus = (it: EnvEntryRow): { cls: string; label: string; icTone: '' | 'bad' | 'warn' } => {
  if (!it.enabled || it.off) return { cls: '', label: 'Выкл', icTone: '' };
  if (it.delivery && it.delivery.error > 0) return { cls: 'bad', label: 'Ошибки', icTone: 'bad' };
  if (it.delivery && it.delivery.pending > 0) return { cls: 'warn', label: 'Обновить', icTone: 'warn' };
  return { cls: 'ok', label: 'Активен', icTone: '' };
};

const Screen = () => {
  const { shell, scope } = useOrg();
  const space = scope.kind === 'tenant' ? scope.tenant.slug : undefined;
  const role = shell.viewer.role;
  const member = role === 'member';
  const data = useEnvData();
  const { layers } = data;
  const [pick, setPick] = useState<Target | null>(() => {
    const teamId = new URLSearchParams(window.location.search).get('team');
    return teamId ? { layer: 'team', scopeId: teamId } : null;
  });
  const [catId, setCatId] = useState<CatId>('skill');
  const [sheet, setSheet] = useState<SheetMode | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);
  // «Добавить подписку или ключ» on «Модели и подписки» lands here with `?add=provider`: open that form once.
  const [wantAdd, setWantAdd] = useState(() => new URLSearchParams(window.location.search).get('add'));
  const toast = useToast();
  const timers = useRef<number[]>([]);
  useEffect(() => {
    const list = timers.current;
    return () => list.forEach((t) => window.clearTimeout(t));
  }, []);

  const target: Target | null = useMemo(() => {
    if (!layers) return null;
    if (pick && layers.some((l) => same(l, pick))) return pick;
    return firstTarget(layers, role, shell.viewer.teamId);
  }, [layers, pick, role, shell.viewer.teamId]);

  const catalog = useCatalog(!member && layers !== null, target);
  const actions = useActions(layers ?? [], data.refresh, catalog.refresh, toast);

  if (data.error != null && layers === null) {
    return (
      <>
        <Head title="Окружение" />
        {isNotEnabled(data.error) ? (
          <Empty>Окружение ещё не включено</Empty>
        ) : (
          <LoadFailed error={data.error} onRetry={data.reload} />
        )}
      </>
    );
  }
  if (!layers || !target) {
    return (
      <>
        <Head title="Окружение" />
        <Skeleton />
      </>
    );
  }

  const chain = chainOf(layers, target);
  const targetLayer = chain.find((l) => same(l, target)) ?? chain[chain.length - 1]!;
  const parentLayers = chain.filter((l) => !same(l, target)).reverse();
  const meta = metaOf(targetLayer);
  const view = { layers, teams: data.view?.teams ?? [] };
  const canEdit = !member && !targetLayer.locked;
  const repos = reposOf(chain);
  const secretNames = [...new Set((catalog.items ?? []).flatMap((c) => c.source.secrets ?? []))].sort();

  const openSheet = (m: SheetMode) => {
    setSheet(m);
    setSheetOpen(true);
  };
  const closeSheet = () => {
    setSheetOpen(false);
    timers.current.push(window.setTimeout(() => setSheet(null), 220));
  };
  if (wantAdd !== null) {
    setWantAdd(null);
    if (wantAdd === 'provider' && canEdit) {
      setSheet({ mode: 'add', step: 'kind', kind: 'provider' });
      setSheetOpen(true);
    }
  }
  const orgAdmin = layers.some((l) => l.layer === 'org' && !l.locked);
  const ctx: SheetCtx = {
    role,
    view,
    layers,
    target,
    setTarget: (t) => setPick(t),
    chain,
    meta,
    catalog: catalog.items,
    repos,
    secretNames,
    orgAdmin,
    actions,
    go: (m) => setSheet(m),
    close: closeSheet,
    canCopy: !member && meta.kind === 'team' && layers.some((l) => l.layer === 'team' && !same(l, target)),
    flash: () => undefined,
  };

  const curCat = CATS.find((c) => c.id === catId) ?? CATS[0]!;
  const allChainItems = chain.flatMap((l) => l.items);
  const countCat = (c: CatId) => allChainItems.filter((it) => matchCat(it.kind, c)).length;

  const ownItems = targetLayer.items.filter((it) => matchCat(it.kind, curCat.id));
  const inheritedEntries = parentLayers.flatMap((l) => {
    const lm = metaOf(l);
    return l.items
      .filter((it) => matchCat(it.kind, curCat.id))
      .map((it) => ({ item: it, layerName: lm.short }));
  });

  // The groups a person switches for themselves (docs/hub/environment.md, «Groups»).
  const optional = chain.flatMap((l) => (l.groups ?? []).filter((g) => !g.required));

  const openAddForCat = () => {
    openSheet({ mode: 'add', step: 'home' });
  };

  const renderRow = (it: EnvEntryRow, inherited: boolean, layerName?: string) => {
    const st = rowStatus(it);
    const disabled = !it.enabled || it.off;
    const openItem = () => {
      if (member) return;
      openSheet({
        mode: !inherited && canEdit && !it.locked ? 'edit' : 'view',
        entryId: it.entryId,
      });
    };
    return (
      <div key={it.entryId} className={`v2-erow${inherited ? ' is-inherited' : ''}`} onClick={openItem}>
        <span className={`v2-erow__ic${st.icTone ? ` v2-erow__ic--${st.icTone}` : ''}`}>
          <Icon i={curCat.icon} size="sm" />
        </span>
        <div className="v2-erow__main">
          <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
            <span
              className="nm"
              style={disabled ? { opacity: 0.5, textDecoration: 'line-through' } : undefined}
            >
              {it.name}
            </span>
            <span className="mut2 sm" style={{ fontFamily: 'var(--hx-font-mono)' }}>
              {it.kind}
            </span>
            {inherited && layerName && <span className="pill">от «{layerName}»</span>}
            {it.pinned && <span className="pill acc">Закреплён</span>}
          </div>
          {it.hint && (
            <div className="mut sm" style={{ marginTop: 2 }}>
              {it.hint}
            </div>
          )}
        </div>
        <div className="v2-erow__meta" onClick={(e) => e.stopPropagation()}>
          <span className={`pill ${st.cls}`}>{st.label}</span>
          {member && data.own.items.has(it.itemId) && (
            <button
              type="button"
              className="v2-rbtn"
              onClick={() => void actions.ownRemove(it.itemId, it.name, space)}
            >
              Убрать
            </button>
          )}
          {!member && (
            <button type="button" className="v2-rbtn" onClick={openItem}>
              {inherited ? 'Открыть' : 'Настроить'}
            </button>
          )}
        </div>
      </div>
    );
  };

  const acts = (
    <>
      {canEdit && (
        <Btn size="sm" variant="primary" icon="plus" onClick={openAddForCat}>
          {curCat.addLabel}
        </Btn>
      )}
      {canEdit && <ApplyMenu onApply={(when) => actions.applyMachines(target, when)} />}
    </>
  );

  return (
    <>
      <Head title="Окружение" acts={acts} />

      {orgAdmin && <AgentProposals onChanged={data.refresh} say={toast.say} fail={toast.fail} />}

      {/* Scalable Searchable Scope Picker + Breadcrumb path + Summary (1-in-1 with hab-harnessly-v2) */}
      <div className="t-card viz-card dash-tile hd-card v2-env-scope">
        <div className="row" style={{ gap: 12, flexWrap: 'wrap' }}>
          <ScopePicker
            view={view}
            role={role}
            target={target}
            onPick={ctx.setTarget}
            variant="page"
            label={member ? 'Команда' : 'Уровень'}
            disabled={member || (role !== 'admin' && view.layers.filter((l) => !l.locked).length <= 1)}
          />
          <div className="v2-crumb">
            {chain.map((l, i) => {
              const title = metaOf(l).short;
              const last = i === chain.length - 1;
              return (
                <span key={`${l.layer}:${l.scopeId}`} style={{ display: 'inline-flex', gap: 6 }}>
                  {last ? <b>{title}</b> : <span>{title}</span>}
                  {!last && <span>/</span>}
                </span>
              );
            })}
          </div>
        </div>
        <div className="v2-env-summary">
          <b>{countCat('mcp')} MCP</b> · <b>{countCat('skill')} скиллов</b> · <b>{countCat('repo')} репо</b> ·{' '}
          <b>{countCat('secret')} секретов</b>
        </div>
      </div>

      {/* 4 Focused Category Tabs */}
      <nav className="hx-set__nav hb-tabs hd-tabs" aria-label="Категории окружения">
        {CATS.map((c) => (
          <button
            key={c.id}
            type="button"
            className="hx-set__nav-item"
            aria-current={curCat.id === c.id}
            onClick={() => setCatId(c.id)}
          >
            <span>{c.label}</span>
            <span className="hd-n">{countCat(c.id)}</span>
          </button>
        ))}
      </nav>

      {/* Own Layer Card */}
      <div className="t-card viz-card dash-tile hd-card flat" style={{ marginBottom: 14 }}>
        <div className="ch">
          <h3>{target.layer === 'org' ? curCat.label : `Настроено для «${meta.short}»`}</h3>
          {canEdit && (
            <Btn size="sm" variant="outline" icon="plus" onClick={openAddForCat}>
              {curCat.addLabel}
            </Btn>
          )}
        </div>
        <div className="v2-list">
          {ownItems.length > 0 ? (
            ownItems.map((it) => renderRow(it, false))
          ) : (
            <div style={{ padding: '18px 20px', color: 'var(--hx-fg-3)' }} className="sm">
              {inheritedEntries.length > 0
                ? 'Своих нет — действуют унаследованные ниже'
                : 'Пока ничего не добавлено'}
            </div>
          )}
        </div>
      </div>

      {/* Inherited from Parent Layers Card */}
      {inheritedEntries.length > 0 && (
        <div className="t-card viz-card dash-tile hd-card flat">
          <div className="ch">
            <h3>Унаследовано сверху</h3>
          </div>
          <div className="v2-list">
            {inheritedEntries.map(({ item, layerName }) => renderRow(item, true, layerName))}
          </div>
        </div>
      )}

      {member && optional.length > 0 && (
        <div className="t-card viz-card dash-tile hd-card flat" style={{ marginBottom: 14 }}>
          <div className="ch">
            <h3>По желанию</h3>
          </div>
          <div className="v2-list">
            {optional.map((g) => (
              <div key={g.id} className="v2-erow">
                <div className="v2-erow__main">
                  <span className="nm">{g.name}</span>
                  {g.hint && <div className="mut sm">{g.hint}</div>}
                </div>
                <div className="v2-erow__meta">
                  <button
                    type="button"
                    className="hx-switch"
                    role="switch"
                    aria-checked={g.defaultOn}
                    aria-label={`Группа «${g.name}»`}
                    onClick={() => void actions.mineGroup(g.id, g.name, !g.defaultOn, space)}
                  >
                    <i />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {member && data.own.can && <OwnAdd onAdd={(req) => actions.ownAdd(req, space)} />}

      {sheet && (
        <Sheet open={sheetOpen} label={SHEET_LABEL[sheet.mode]} onClose={closeSheet}>
          {sheet.mode === 'add' && sheet.step === 'home' && <AddHome ctx={ctx} />}
          {sheet.mode === 'add' && sheet.step === 'link' && <AddLink ctx={ctx} />}
          {sheet.mode === 'add' && sheet.step === 'kind' && (
            <AddKind key={sheet.kind} ctx={ctx} kind={sheet.kind} start={sheet.draft} />
          )}
          {(sheet.mode === 'edit' || sheet.mode === 'view') && (
            <ItemBody key={sheet.entryId} ctx={ctx} entryId={sheet.entryId} edit={sheet.mode === 'edit'} />
          )}
          {sheet.mode === 'copy' && <CopyBody ctx={ctx} />}
          {sheet.mode === 'test' && <TestBody ctx={ctx} />}
          {sheet.mode === 'logs' && <LogsBody ctx={ctx} />}
        </Sheet>
      )}
      <Toast toast={toast.toast} onClose={toast.hide} />
    </>
  );
};

export default Screen;
