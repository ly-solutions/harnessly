// Which layers the screen shows and which one the person is setting up: the chain organization → tenant → team, the
// names of a layer in the forms the board uses («в команде Фронт», «из тенанта Продукт»), the picker's list. Pure.
import type { EnvLayer, EnvPreset, EnvLayerKind, EnvResponse, MeEnvResponse } from '../../../../hub-api/env';
import type { Role } from '../../../org/types';
import { plural } from './format';

/** A layer: its kind and the id of its organization, tenant or team. */
export interface Target {
  layer: EnvLayerKind;
  scopeId: string;
}

export const same = (a: Target, b: Target): boolean => a.layer === b.layer && a.scopeId === b.scopeId;
export const keyOf = (t: Target): string => `${t.layer}:${t.scopeId}`;

export interface LayerMeta {
  kind: EnvLayerKind;
  initial: string;
  /** «Фронт», «Продукт», «Тиксли». */
  short: string;
  /** The picker's and the head's name: «Вся организация», «Тенант Продукт», «Команда Фронт». */
  pick: string;
  /** in the accusative: «в команду Фронт» */
  acc: string;
  /** the genitive: «из команды Фронт» */
  gen: string;
  /** the locative: «в команде Фронт» */
  loc: string;
}

const PREFIX = /^(Организация|Тенант|Команда)\s+/;

export const metaOf = (l: Pick<EnvLayer, 'layer' | 'title'>): LayerMeta => {
  const short = l.title.replace(PREFIX, '').trim() || l.title;
  const initial = short.slice(0, 1).toUpperCase() || '·';
  if (l.layer === 'org')
    return {
      kind: 'org',
      initial,
      short,
      pick: short,
      acc: 'пространство',
      gen: 'пространства',
      loc: 'пространстве',
    };
  if (l.layer === 'tenant')
    return {
      kind: 'tenant',
      initial,
      short,
      pick: short,
      acc: short,
      gen: short,
      loc: short,
    };
  return {
    kind: 'team',
    initial,
    short,
    pick: short,
    acc: `команду ${short}`,
    gen: `команды ${short}`,
    loc: `команде ${short}`,
  };
};

/** The layers a target takes into its environment, from the space root through parent teams down to itself. */
export const chainOf = (layers: readonly EnvLayer[], t: Target): EnvLayer[] => {
  const org = layers.find((l) => l.layer === 'org');
  const me = layers.find((l) => same(l, t));
  if (!me) return org ? [org] : [];
  if (me.layer === 'org') return [me];
  const tenant =
    me.layer === 'tenant' ? me : layers.find((l) => l.layer === 'tenant' && l.scopeId === me.tenantId);
  if (me.layer !== 'team') return [org, tenant].filter((l): l is EnvLayer => l != null);
  const teamChain: EnvLayer[] = [];
  const seen = new Set<string>();
  let cur: EnvLayer | undefined = me;
  for (let hop = 0; hop < 16 && cur; hop++) {
    if (seen.has(cur.scopeId)) break;
    seen.add(cur.scopeId);
    teamChain.push(cur);
    cur = cur.parentTeamId
      ? layers.find((l) => l.layer === 'team' && l.scopeId === cur!.parentTeamId)
      : undefined;
  }
  teamChain.reverse();
  return [org, tenant, ...teamChain].filter((l): l is EnvLayer => l != null);
};

/** The layers the person may change; a member has none. */
export const editableLayers = (layers: readonly EnvLayer[]): EnvLayer[] => layers.filter((l) => !l.locked);

/** Where the screen starts: the organization for an admin, the lead's own team for a lead, the member's team. */
export const firstTarget = (
  layers: readonly EnvLayer[],
  role: Role,
  teamId: string | null,
): Target | null => {
  const mine = editableLayers(layers);
  const own = layers.find((l) => l.layer === 'team' && l.scopeId === teamId);
  if (role === 'admin') {
    const org = layers.find((l) => l.layer === 'org' && !l.locked);
    return org ?? mine[0] ?? null;
  }
  if (own) return own;
  return mine[0] ?? layers.find((l) => l.layer === 'team') ?? layers[0] ?? null;
};

// ── the rows of a layer ───────────────────────────────────────────────────────────────────────────────────────────

/** What a member's own layer adds to the view: whether they may add, and which rows are theirs (and shadowed). */
export interface OwnInfo {
  can: boolean;
  items: ReadonlyMap<string, { shadowed: boolean }>;
}
export const NO_OWN: OwnInfo = { can: false, items: new Map() };
export const ownOf = (me: MeEnvResponse): OwnInfo => ({
  can: me.own === true,
  items: new Map(me.items.filter((i) => i.own).map((i) => [i.itemId, { shadowed: i.shadowed === true }])),
});

/** A preset in the layers of a member: `active` says their choice of groups is the preset's. */
export interface MemberPreset extends EnvPreset {
  active: boolean;
}

/** Layers a member sees: what `/api/me/env` gives, in the shape of the layers (nothing there is theirs to change). */
export const layersOfMe = (me: MeEnvResponse): EnvLayer[] => {
  const out: EnvLayer[] = [];
  for (const it of me.items) {
    let l = out.find((x) => x.layer === it.layer && x.scopeId === it.scopeId);
    if (!l) {
      l = {
        layer: it.layer,
        scopeId: it.scopeId,
        tenantId: it.layer === 'org' ? '' : me.space.id,
        title: it.layerTitle,
        subtitle: '',
        locked: true,
        callsWeek: null,
        counts: { skill: 0, mcp: 0, repo: 0, doc: 0 },
        items: [],
        // The person sees their own choice: `defaultOn` is whether the group is on for them.
        groups: me.groups
          .filter((g) => g.layer === it.layer)
          .map((g, position) => ({
            id: g.id,
            name: g.name,
            hint: g.hint,
            required: g.required,
            defaultOn: g.on,
            position,
            builtIn: g.builtIn,
          })),
        presets: me.presets
          .filter((p) => p.layer === it.layer)
          .map((p, position): MemberPreset => ({
            id: p.id,
            name: p.name,
            hint: p.hint,
            groupIds: p.groupIds,
            position,
            active: p.active,
          })),
      };
      out.push(l);
    }
    l.items.push({
      entryId: it.entryId,
      itemId: it.itemId,
      kind: it.kind,
      name: it.name,
      hint: it.hint,
      audience: { mode: 'tenant', teams: [] },
      pinned: it.pinned,
      locked: true,
      lockedReason: 'no_rights',
      enabled: true,
      callsWeek: null,
      spark14: [],
      lastUsedAt: null,
      unused: null,
      delivery: null,
      groupId: it.groupId,
      position: l.items.length + 1, // a member cannot reorder: the list keeps the order it came in
    });
  }
  const rank: Record<EnvLayerKind, number> = { org: 0, tenant: 1, team: 2, user: 3 };
  return out.sort((a, b) => rank[a.layer] - rank[b.layer]);
};

// ── the picker ────────────────────────────────────────────────────────────────────────────────────────────────────

export interface PickRow {
  head?: string;
  more?: string;
  target?: Target;
  kind?: EnvLayerKind;
  initial?: string;
  name?: string;
  sub?: string;
  depth?: number;
}

const MANY = 6;

/** Flatten team layers in parent -> child tree order so sub-teams appear nested under their parent. */
const orderTeamLayers = (teams: readonly EnvLayer[]): { layer: EnvLayer; depth: number }[] => {
  const byId = new Map(teams.map((t) => [t.scopeId, t]));
  const kids = new Map<string, EnvLayer[]>();
  const roots: EnvLayer[] = [];
  for (const t of teams) {
    if (t.parentTeamId && byId.has(t.parentTeamId)) {
      const list = kids.get(t.parentTeamId) ?? [];
      list.push(t);
      kids.set(t.parentTeamId, list);
    } else {
      roots.push(t);
    }
  }
  const out: { layer: EnvLayer; depth: number }[] = [];
  const seen = new Set<string>();
  const walk = (t: EnvLayer, depth: number) => {
    if (seen.has(t.scopeId) || depth > 16) return;
    seen.add(t.scopeId);
    out.push({ layer: t, depth });
    for (const c of kids.get(t.scopeId) ?? []) walk(c, depth + 1);
  };
  for (const r of roots) walk(r, 0);
  return out;
};

/** The list of «Настраиваете» and «Куда»: an admin sees the space and nested teams; a lead their teams. */
export const pickList = (view: Pick<EnvResponse, 'layers' | 'teams'>, role: Role, q: string): PickRow[] => {
  const needle = q.trim().toLowerCase();
  const match = (n: string): boolean => needle === '' || n.toLowerCase().includes(needle);
  const out: PickRow[] = [];
  const layers = editableLayers(view.layers);
  const item = (l: EnvLayer, sub: string, depth = 0): PickRow => {
    const m = metaOf(l);
    return {
      target: { layer: l.layer, scopeId: l.scopeId },
      kind: m.kind,
      initial: m.initial,
      name: m.short,
      sub,
      depth,
    };
  };
  const tenantName = (id: string): string => {
    const t = view.layers.find((l) => l.layer === 'tenant' && l.scopeId === id);
    return t ? metaOf(t).short : '';
  };
  const orderedTeams = orderTeamLayers(layers.filter((l) => l.layer === 'team'));
  const hits = orderedTeams.filter(({ layer }) => match(metaOf(layer).short));
  const cut = needle === '' && hits.length > MANY ? hits.slice(0, MANY - 1) : hits;
  const rest = hits.length - cut.length;
  const moreText = (n: number): string =>
    `и ещё ${n} ${plural(n, 'команда', 'команды', 'команд')} — начните вводить название`;

  if (role === 'admin') {
    const org = layers.find((l) => l.layer === 'org');
    if (org && (match(metaOf(org).short) || match('Всё пространство')))
      out.push({ head: 'Пространство' }, item(org, 'общее для всех'));
    const tenants = layers.filter((l) => l.layer === 'tenant' && match(metaOf(l).short));
    if (tenants.length) {
      out.push({ head: tenants.length > 1 ? 'Ветки' : 'Базовый слой' });
      for (const t of tenants) {
        const n = view.teams.filter((x) => x.tenantId === t.scopeId).length;
        out.push(item(t, n === 0 ? '' : `${n} ${plural(n, 'команда', 'команды', 'команд')}`));
      }
    }
    if (cut.length) {
      out.push({ head: 'Команды' });
      for (const { layer: t, depth } of cut)
        out.push(item(t, tenants.length > 1 ? tenantName(t.tenantId) : '', depth));
    }
    if (rest > 0) out.push({ more: moreText(rest) });
  } else {
    if (cut.length) out.push({ head: 'Ваши команды' });
    for (const { layer: t, depth } of cut) out.push(item(t, '', depth));
    if (rest > 0) out.push({ more: moreText(rest) });
  }
  if (needle !== '' && !out.some((r) => r.target)) out.push({ more: 'Ничего не нашлось' });
  return out;
};

/** Whether the picker has a search field at all: a lead with a few teams has no need for one. */
export const pickHasSearch = (view: Pick<EnvResponse, 'layers'>, role: Role): boolean =>
  role === 'admin' || editableLayers(view.layers).filter((l) => l.layer === 'team').length > MANY;

/** The layers of the chain in which an item already is, the highest first. */
export const haveItem = (chain: readonly EnvLayer[], itemId: string): EnvLayer | null =>
  chain.find((l) => l.items.some((r) => r.itemId === itemId)) ?? null;
