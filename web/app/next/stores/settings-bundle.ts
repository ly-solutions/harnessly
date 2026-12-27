// Hub-first cached settings bundle per machine:
// Fetches GET /api/v2/settings/bundle?machine=<id> in one round-trip, mirrors parsed slices
// into memory + IndexedDB (keptRead), and lets every Settings hook initialize synchronously
// with zero skeletons and zero sidebar pop-in. Writes patch the bundle immediately so navigating
// between Settings tabs stays instant.
import { useEffect, useSyncExternalStore } from 'react';
import { loadRuntimeSettings } from '@/next/features/settings/api';
import { machineApi } from '@/next/core/net/machine';
import type { IDesignEngine } from '@/next/features/designly/api';
import { readExtRegistry, type IExtRegistry } from '@/next/features/settings/ext-providers-api';
import { readChecks, type IMachineCheck } from '@/next/features/settings/machine-checks';
import { isRefused } from '@/next/features/settings/platform-answer';
import { readSmartView, type ISmartView } from '@/next/features/settings/smart-api';
import { readUpdateAnswer, type TUpdateInfo } from '@/next/features/update/machine-update';
import {
  parsePage,
  type AgentSettings,
  type MachineId,
  type Provider,
  type RuntimeSettings,
} from '@/next/protocol/v2';
import {
  keepRead,
  keptRead,
  onReadsRestored,
  onReadsForgotten,
  readGeneration,
} from '@/next/stores/kept-reads';

export interface ISettingsBundle {
  machineId: MachineId;
  updatedAt: number;
  agents: Partial<Record<Provider, AgentSettings>>;
  runtimeSettings: RuntimeSettings | null;
  extProviders: IExtRegistry | null;
  smart: ISmartView | null;
  checks: readonly IMachineCheck[] | null;
  update: TUpdateInfo | null;
  designEngine: IDesignEngine | null;
}

const EMPTY = (machineId: MachineId): ISettingsBundle => ({
  machineId,
  updatedAt: 0,
  agents: {},
  runtimeSettings: null,
  extProviders: null,
  smart: null,
  checks: null,
  update: null,
  designEngine: null,
});

const STALE_MS = 20_000;
const keyOf = (machine: MachineId) => `settings-bundle:${machine}`;

const bundles = new Map<MachineId, ISettingsBundle>();
const fetchedAt = new Map<MachineId, number>();
const inflight = new Map<MachineId, Promise<ISettingsBundle | null>>();
const listeners = new Set<() => void>();

const emit = () => {
  for (const l of [...listeners]) l();
};

const safeTry = <T>(fn: () => T): T | null => {
  try {
    return fn();
  } catch {
    return null;
  }
};

const readDesignEngine = (v: unknown): IDesignEngine | null => {
  if (typeof v !== 'object' || v === null) return null;
  const o = v as Record<string, unknown>;
  if (o.source !== 'own' && o.source !== 'vendor' && o.source !== 'file') return null;
  return {
    source: o.source,
    release: typeof o.release === 'string' ? o.release : null,
    chrome: o.chrome === true,
    ffmpeg: o.ffmpeg === true,
    fetch: typeof o.fetch === 'string' ? o.fetch : '',
  };
};

export function parseSettingsBundle(machineId: MachineId, raw: unknown): ISettingsBundle | null {
  if (typeof raw !== 'object' || raw === null) return null;
  const o = raw as Record<string, unknown>;
  const out = EMPTY(machineId);
  if (typeof o.updatedAt === 'number') out.updatedAt = o.updatedAt;

  if (typeof o.agents === 'object' && o.agents !== null) {
    const rawAgents = o.agents as Record<string, unknown>;
    for (const p of ['claude', 'codex', 'antigravity'] as const) {
      if (rawAgents[p] !== undefined && rawAgents[p] !== null) {
        const parsed = safeTry(() => parsePage.agentSettings(rawAgents[p]));
        if (parsed) out.agents[p] = parsed;
      }
    }
  }
  if (o.runtimeSettings !== undefined && o.runtimeSettings !== null) {
    out.runtimeSettings = safeTry(() => parsePage.runtimeSettings(o.runtimeSettings));
  }
  if (o.extProviders !== undefined && o.extProviders !== null) {
    const parsed = safeTry(() => readExtRegistry(o.extProviders));
    if (parsed && !isRefused(parsed)) out.extProviders = parsed;
  }
  if (o.smart !== undefined && o.smart !== null) {
    const parsed = safeTry(() => readSmartView(o.smart));
    if (parsed && !isRefused(parsed)) out.smart = parsed;
  }
  if (o.checks !== undefined && o.checks !== null) {
    out.checks = readChecks(o.checks);
  }
  if (o.update !== undefined && o.update !== null) {
    out.update = readUpdateAnswer(o.update);
  }
  if (o.designEngine !== undefined && o.designEngine !== null) {
    out.designEngine = readDesignEngine(o.designEngine);
  }
  return out;
}

const isKeptBundle = (v: unknown): v is ISettingsBundle =>
  typeof v === 'object' && v !== null && typeof (v as ISettingsBundle).machineId === 'string';

const mergeBundle = (prev: ISettingsBundle | undefined, next: ISettingsBundle): ISettingsBundle => {
  if (!prev) return next;
  return {
    machineId: next.machineId,
    updatedAt: Math.max(prev.updatedAt, next.updatedAt),
    agents: { ...prev.agents, ...next.agents },
    runtimeSettings: next.runtimeSettings
      ? {
          ...next.runtimeSettings,
          nextPrompt: next.runtimeSettings.nextPrompt ?? prev.runtimeSettings?.nextPrompt,
        }
      : prev.runtimeSettings,
    extProviders: next.extProviders ?? prev.extProviders,
    smart: next.smart ?? prev.smart,
    checks: next.checks ?? prev.checks,
    update: next.update ?? prev.update,
    designEngine: next.designEngine ?? prev.designEngine,
  };
};

/** Synchronous snapshot for a machine (memory first, then IndexedDB keptRead); null if never cached. */
export function getSettingsBundle(machine: MachineId): ISettingsBundle | null {
  const mem = bundles.get(machine);
  if (mem) return mem;
  const restored = keptRead<unknown>(keyOf(machine));
  if (isKeptBundle(restored)) {
    bundles.set(machine, restored);
    return restored;
  }
  return null;
}

function storeBundle(machine: MachineId, next: ISettingsBundle): void {
  bundles.set(machine, next);
  keepRead(keyOf(machine), next);
  emit();
}

/** Which write put a slice here, by number: an answer asked for before it must not put the old value back. */
const patchedAt = new Map<string, number>();
let writes = 0;
const sliceKey = (machine: MachineId, slice: string) => `${machine}:${slice}`;

type TBundlePatch = Partial<Omit<ISettingsBundle, 'machineId' | 'updatedAt' | 'agents'>>;

const write = (machine: MachineId, slices: string[], patch: Partial<ISettingsBundle>): void => {
  writes += 1;
  for (const slice of slices) patchedAt.set(sliceKey(machine, slice), writes);
  storeBundle(machine, {
    ...(getSettingsBundle(machine) ?? EMPTY(machine)),
    ...patch,
    updatedAt: Date.now(),
  });
};

export const patchBundle = (machine: MachineId, patch: TBundlePatch): void =>
  write(machine, Object.keys(patch), patch);

export const patchBundleAgent = (machine: MachineId, provider: Provider, value: AgentSettings): void =>
  write(machine, [provider], { agents: { ...getSettingsBundle(machine)?.agents, [provider]: value } });

/** The answer without the slices written here since it was asked for. */
const withoutPatched = (next: ISettingsBundle, askedAt: number): ISettingsBundle => {
  const stale = (slice: string) => (patchedAt.get(sliceKey(next.machineId, slice)) ?? 0) > askedAt;
  const agents = Object.fromEntries(Object.entries(next.agents).filter(([provider]) => !stale(provider)));
  const slices = Object.entries(next).map(([slice, value]) => [slice, stale(slice) ? null : value]);
  return { ...(Object.fromEntries(slices) as ISettingsBundle), agents };
};

/** Fetches GET /api/v2/settings/bundle?machine=<id> once and merges into memory + IndexedDB. */
export function prefetchSettingsBundle(
  machine: MachineId,
  opts: { force?: boolean } = {},
): Promise<ISettingsBundle | null> {
  if (!machine) return Promise.resolve(null);
  const existing = inflight.get(machine);
  if (existing) return existing;
  const last = fetchedAt.get(machine) ?? 0;
  if (!opts.force && Date.now() - last < STALE_MS && getSettingsBundle(machine)) {
    return Promise.resolve(getSettingsBundle(machine));
  }

  const askedAt = writes;
  const version = readGeneration();
  const req: Promise<ISettingsBundle | null> = fetch(machineApi(machine).http('/settings/bundle'), {
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  })
    .then(async (res) => {
      if (!res.ok) return null;
      const body: unknown = await res.json().catch(() => null);
      const parsed = parseSettingsBundle(machine, body);
      if (!parsed || version !== readGeneration() || inflight.get(machine) !== req) return null;
      fetchedAt.set(machine, Date.now());
      const merged = mergeBundle(getSettingsBundle(machine) ?? undefined, withoutPatched(parsed, askedAt));
      storeBundle(machine, merged);
      return merged;
    })
    .catch(() => null)
    .finally(() => {
      if (inflight.get(machine) === req) inflight.delete(machine);
    });

  inflight.set(machine, req);
  return req;
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

onReadsRestored(() => emit());

/** Subscribe to the shared cache. A caller that loads a single slice can opt out of refreshing the whole bundle. */
export function useSettingsBundle(machine: MachineId | null, refresh = true): ISettingsBundle | null {
  const snap = useSyncExternalStore(
    subscribe,
    () => (machine ? getSettingsBundle(machine) : null),
    () => null,
  );
  useEffect(() => {
    if (refresh && machine) void prefetchSettingsBundle(machine);
  }, [machine, refresh]);
  return snap;
}

// Only the mode is needed in a composer. Avoid fetching the entire settings
// bundle (including machine diagnostics), and ask with the nextprompt cap even
// on hubs whose cached bundle predates it. A concurrent settings save wins.
const readingMode = new Set<MachineId>();

export function usePromptMode(machine: MachineId | null, needed = true) {
  const mode = useSyncExternalStore(
    subscribe,
    () => (machine ? getSettingsBundle(machine)?.runtimeSettings?.nextPrompt : undefined),
    () => undefined,
  );
  useEffect(() => {
    if (!machine || !needed || mode || readingMode.has(machine)) return;
    const version = readGeneration();
    readingMode.add(machine);
    void loadRuntimeSettings(machine)
      .then((res) => {
        if (
          version === readGeneration() &&
          'ok' in res &&
          res.value.nextPrompt &&
          !getSettingsBundle(machine)?.runtimeSettings?.nextPrompt
        )
          patchBundle(machine, { runtimeSettings: res.value });
      })
      .finally(() => {
        if (version === readGeneration()) readingMode.delete(machine);
      });
  }, [machine, needed, mode]);
  return mode;
}

function resetSettingsBundles(): void {
  readingMode.clear();
  bundles.clear();
  fetchedAt.clear();
  inflight.clear();
  patchedAt.clear();
}

onReadsForgotten(() => {
  resetSettingsBundles();
  emit();
});
export const resetSettingsBundlesForTest = resetSettingsBundles;
