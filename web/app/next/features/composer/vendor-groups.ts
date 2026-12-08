// A key's provider that serves many vendors' models (OpenRouter and the like) lists hundreds of them. Past
// VENDOR_GROUPS_MIN models the picker shows them by vendor: the person stars the vendors they care about, the
// starred ones come first, then the ones they pick most, then the rest by name. Stars and picks are this browser's
// convenience, kept per provider in localStorage.
import type { AgentModel } from '@/next/protocol/v2';

/** More models than this and the provider's pane groups them by vendor. */
export const VENDOR_GROUPS_MIN = 10;

export interface IVendorGroup {
  key: string;
  name: string;
  models: readonly AgentModel[];
  starred: boolean;
  uses: number;
}

export interface IVendorPrefs {
  stars: readonly string[];
  uses: Readonly<Record<string, number>>;
}

const EMPTY: IVendorPrefs = { stars: [], uses: {} };
const storeKey = (provider: string) => `hx-picker-vendors:${provider}`;

/** The vendor of a model: «anthropic» of «anthropic/claude-…», else what its label says before «: ». */
export const vendorOf = (m: AgentModel): { key: string; name: string } => {
  const colon = m.label.indexOf(': ');
  const labelName = colon > 0 ? m.label.slice(0, colon).trim() : '';
  const slash = m.id.indexOf('/');
  const idKey = slash > 0 ? m.id.slice(0, slash).toLowerCase() : '';
  const key = idKey || labelName.toLowerCase();
  if (!key) return { key: '', name: '' };
  return { key, name: labelName || idKey };
};

/** The model's label without its vendor's «Vendor: » prefix, since the group header already says it. */
export const shortLabel = (m: AgentModel) => {
  const colon = m.label.indexOf(': ');
  return colon > 0 ? m.label.slice(colon + 2) : m.label;
};

export const readVendorPrefs = (provider: string): IVendorPrefs => {
  try {
    const raw = localStorage.getItem(storeKey(provider));
    if (!raw) return EMPTY;
    const v = JSON.parse(raw) as Partial<IVendorPrefs>;
    const stars = Array.isArray(v.stars) ? v.stars.filter((s): s is string => typeof s === 'string') : [];
    const uses: Record<string, number> = {};
    if (v.uses && typeof v.uses === 'object')
      for (const [k, n] of Object.entries(v.uses)) if (typeof n === 'number' && n > 0) uses[k] = n;
    return { stars, uses };
  } catch {
    return EMPTY;
  }
};

export const writeVendorPrefs = (provider: string, prefs: IVendorPrefs) => {
  try {
    localStorage.setItem(storeKey(provider), JSON.stringify(prefs));
  } catch {
    // A private window or blocked storage: the stars last as long as the page.
  }
};

export const toggleStar = (prefs: IVendorPrefs, vendor: string): IVendorPrefs => ({
  ...prefs,
  stars: prefs.stars.includes(vendor) ? prefs.stars.filter((s) => s !== vendor) : [...prefs.stars, vendor],
});

export const countUse = (prefs: IVendorPrefs, vendor: string): IVendorPrefs => ({
  ...prefs,
  uses: { ...prefs.uses, [vendor]: (prefs.uses[vendor] ?? 0) + 1 },
});

/**
 * The models by vendor, starred first, then most picked, then by name; null when grouping would not help (few
 * models, or one vendor only). Models with no vendor go last, under an empty name.
 */
export const vendorGroups = (models: readonly AgentModel[], prefs: IVendorPrefs): IVendorGroup[] | null => {
  if (models.length <= VENDOR_GROUPS_MIN) return null;
  const byKey = new Map<string, { name: string; models: AgentModel[] }>();
  for (const m of models) {
    const v = vendorOf(m);
    const g = byKey.get(v.key);
    if (g) g.models.push(m);
    else byKey.set(v.key, { name: v.name, models: [m] });
  }
  if (byKey.size < 2) return null;
  const groups: IVendorGroup[] = [...byKey.entries()].map(([key, g]) => ({
    key,
    name: g.name,
    models: g.models,
    starred: key !== '' && prefs.stars.includes(key),
    uses: prefs.uses[key] ?? 0,
  }));
  return groups.sort((a, b) => {
    if (!a.key !== !b.key) return a.key ? -1 : 1;
    if (a.starred !== b.starred) return a.starred ? -1 : 1;
    if (a.uses !== b.uses) return b.uses - a.uses;
    return a.name.localeCompare(b.name);
  });
};

const money = (v: number) => {
  if (v >= 10) return `$${Math.round(v)}`;
  if (v >= 0.1) return `$${Number(v.toFixed(2))}`;
  return `$${Number(v.toPrecision(2))}`;
};

/** «$3 / $15»: dollars per million input / output tokens; null when the provider gave no price. */
export const priceLine = (m: Pick<AgentModel, 'inPrice' | 'outPrice'>): string | null => {
  const inP = m.inPrice ?? 0;
  const outP = m.outPrice ?? 0;
  if (inP <= 0 && outP <= 0) return null;
  return `${money(inP)} / ${money(outP)}`;
};
