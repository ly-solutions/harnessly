// Hub provider accounts registry (GET /api/v2/provider-accounts) + selected account persistence in Hub
// PersonSettings.providerAccounts. Falls back to the live machines store when standalone or offline.
import { useCallback, useEffect, useMemo } from 'react';
import { createStore, useStore } from '@/next/core/store';
import { clusterApi } from '@/next/core/net/machine';
import { getPage } from '@/next/core/net/http';
import { patchSettings, useMe } from '@/next/stores/me';
import { useMachines } from '@/next/stores/machines';
import { machineLabel } from '@/next/bindings/shell-model';
import type { MachineId } from '@/next/protocol/v2';
import type {
  IPickerAccounts,
  IProviderAccount,
  IProviderAccountWindow,
} from '@/next/features/composer/model-picker';

export type { IPickerAccounts, IProviderAccount, IProviderAccountWindow };

const REFRESH_MS = 60_000;

const accountsStore = createStore<readonly IProviderAccount[] | null>(null);
let lastFetchAt = 0;
let inflight: Promise<void> | null = null;

const isObj = (v: unknown): v is Record<string, unknown> =>
  typeof v === 'object' && v !== null && !Array.isArray(v);

const readWindow = (v: unknown): IProviderAccountWindow | null => {
  if (!isObj(v)) return null;
  if (typeof v.kind !== 'string' || typeof v.usedPct !== 'number' || typeof v.resetsAt !== 'number') {
    return null;
  }
  return { kind: v.kind, usedPct: v.usedPct, resetsAt: v.resetsAt };
};

const readAccount = (v: unknown): IProviderAccount | null => {
  if (!isObj(v)) return null;
  if (
    typeof v.id !== 'string' ||
    typeof v.provider !== 'string' ||
    typeof v.machineId !== 'string' ||
    typeof v.machineName !== 'string' ||
    typeof v.name !== 'string'
  ) {
    return null;
  }
  const windows = Array.isArray(v.windows)
    ? v.windows.map(readWindow).filter((w): w is IProviderAccountWindow => w !== null)
    : undefined;
  return {
    id: v.id,
    provider: v.provider,
    ...(typeof v.profile === 'string' && v.profile ? { profile: v.profile } : {}),
    machineId: v.machineId,
    machineName: v.machineName,
    online: v.online === true,
    name: v.name,
    ...(typeof v.plan === 'string' && v.plan ? { plan: v.plan } : {}),
    ...(typeof v.leftPct === 'number' && Number.isFinite(v.leftPct) ? { leftPct: v.leftPct } : {}),
    ...(typeof v.resetsAt === 'number' && Number.isFinite(v.resetsAt) ? { resetsAt: v.resetsAt } : {}),
    ...(windows && windows.length > 0 ? { windows } : {}),
  };
};

export const readProviderAccounts = (raw: unknown): readonly IProviderAccount[] => {
  if (!isObj(raw) || !Array.isArray(raw.accounts)) return [];
  return raw.accounts.map(readAccount).filter((a): a is IProviderAccount => a !== null);
};

export const refreshProviderAccounts = async (force = false): Promise<void> => {
  const now = Date.now();
  if (!force && lastFetchAt > 0 && now - lastFetchAt < REFRESH_MS) return;
  if (inflight) return inflight;
  lastFetchAt = now;
  inflight = getPage(clusterApi('/provider-accounts'), readProviderAccounts, 10_000)
    .then((res) => {
      if ('ok' in res) accountsStore.set(res.value);
    })
    .catch(() => {
      // Standalone or offline: fallback from machinesStore handles display.
    })
    .finally(() => {
      inflight = null;
    });
  return inflight;
};

export const accountProviderKey = (a: Pick<IProviderAccount, 'provider' | 'profile'>): string =>
  a.profile || a.provider;

/** Picks the best online account when "auto" is chosen (highest remaining limit %), else the chosen account. */
export const resolveProviderAccount = (
  list: readonly IProviderAccount[],
  selectedId: string,
): IProviderAccount | null => {
  if (list.length === 0) return null;
  if (selectedId === 'auto') {
    const online = list.filter((a) => a.online);
    const pool = online.length > 0 ? online : list;
    const sorted = [...pool].sort((a, b) => (b.leftPct ?? 50) - (a.leftPct ?? 50));
    return sorted[0] ?? list[0];
  }
  return list.find((a) => a.id === selectedId) ?? list.find((a) => a.machineId === selectedId) ?? list[0];
};

export function useProviderAccounts(opts: {
  provider: string | null;
  profile?: string | null;
  machine: MachineId | null;
  onSwitchMachine?: (machineId: string) => void;
}): IPickerAccounts | null {
  const { provider, profile = null, machine, onSwitchMachine } = opts;
  const hubAccounts = useStore(accountsStore);
  const machines = useMachines();
  const me = useMe();

  useEffect(() => {
    void refreshProviderAccounts();
  }, []);

  const allAccounts = useMemo<readonly IProviderAccount[]>(() => {
    // Machines of several organizations are named with theirs: two of one name are told apart by nothing else.
    const orgsSeveral = new Set((machines ?? []).map((v) => v.machine.orgName ?? '')).size > 1;
    if (hubAccounts && hubAccounts.length > 0) {
      if (!orgsSeveral) return hubAccounts;
      const orgOf = new Map((machines ?? []).map((v) => [v.machine.id as string, v.machine.orgName]));
      return hubAccounts.map((a) => {
        const org = orgOf.get(a.machineId);
        if (!org) return a;
        const machineName = `${a.machineName} · ${org}`;
        // An account the hub knows no name of is called by its machine.
        return { ...a, machineName, name: a.name === a.machineName ? machineName : a.name };
      });
    }
    if (!machines || machines.length === 0) return [];
    const fallback: IProviderAccount[] = [];
    for (const view of machines) {
      const m = view.machine;
      const online = m.reach === 'online' && !view.hangs;
      const label = machineLabel(m, orgsSeveral);
      for (const a of m.agents) {
        if (a.status !== 'ready') continue;
        fallback.push({
          id: m.id,
          provider: a.provider,
          machineId: m.id,
          machineName: label,
          online,
          name: label,
        });
      }
    }
    return fallback;
  }, [hubAccounts, machines]);

  const saved = useMemo(() => (me.k === 'ready' ? me.me.settings.providerAccounts : {}), [me]);

  const key = profile || provider || '';
  const list = useMemo(
    () => (key ? allAccounts.filter((a) => accountProviderKey(a) === key) : []),
    [allAccounts, key],
  );

  const selectedId = useMemo(() => {
    if (list.length === 0) return 'auto';
    const pref = key ? saved[key] : undefined;
    if (pref === 'auto') return 'auto';
    if (pref && list.some((a) => a.id === pref || a.machineId === pref)) {
      return list.find((a) => a.id === pref)?.id ?? list.find((a) => a.machineId === pref)?.id ?? 'auto';
    }
    if (machine) {
      const onMachine = list.find((a) => a.machineId === machine);
      if (onMachine) return onMachine.id;
    }
    return 'auto';
  }, [list, key, saved, machine]);

  const active = useMemo(() => resolveProviderAccount(list, selectedId), [list, selectedId]);

  const labelByKey = useMemo<Readonly<Record<string, string>>>(() => {
    const grouped = new Map<string, IProviderAccount[]>();
    for (const a of allAccounts) {
      const k = accountProviderKey(a);
      const arr = grouped.get(k);
      if (arr) arr.push(a);
      else grouped.set(k, [a]);
    }
    const labels: Record<string, string> = {};
    for (const [k, items] of grouped) {
      if (items.length <= 1) continue;
      const pref = saved[k];
      if (pref === 'auto') {
        labels[k] = 'auto';
      } else {
        const picked = resolveProviderAccount(items, pref ?? machine ?? 'auto');
        if (picked) labels[k] = picked.name;
      }
    }
    return labels;
  }, [allAccounts, saved, machine]);

  const onPick = useCallback(
    (id: string) => {
      if (!key) return;
      const nextMap = { ...saved, [key]: id };
      void patchSettings({ providerAccounts: nextMap });
      const resolved = resolveProviderAccount(list, id);
      if (resolved && onSwitchMachine && resolved.machineId !== machine) {
        onSwitchMachine(resolved.machineId);
      }
    },
    [key, saved, list, onSwitchMachine, machine],
  );

  if (list.length === 0) return null;
  return {
    list,
    selectedId,
    active,
    isAuto: selectedId === 'auto',
    onPick,
    labelByKey,
  };
}
