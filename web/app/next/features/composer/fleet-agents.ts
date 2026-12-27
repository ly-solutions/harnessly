// Unified model availability across all of the person's online machines.
// A machine is only a runner: Claude Code (strictly one account per VM, never shared) may live on one VM while Codex,
// Antigravity, or API providers live on another. The picker and Settings → Models show every ready model across the
// person's own online machines and route each launch/settings page strictly to the machine that owns that sign-in.
import {
  agentKey,
  choiceAgentKey,
  pickerAgents,
  type IModelChoice,
  type IPickerAgent,
} from '@/next/features/composer/agents';
import { PROVIDERS, type MachineAgent, type MachineId, type Provider } from '@/next/protocol/v2';
import type { MachineView } from '@/next/stores/machines';

/** A machine of the person's own that can answer right now (never unreachable, outdated, or admin-only). */
export const isOwnOnlineMachine = (view: MachineView): boolean =>
  view.machine.mine !== false && view.machine.reach !== 'unreachable' && view.runtime !== 'outdated';

export interface IMergedFleetAgents {
  agents: IPickerAgent[];
  owners: ReadonlyMap<string, MachineId>;
  machineFor: (choice: IModelChoice | null | undefined) => MachineId | null;
}

/**
 * Merges picker agents across `primary` and (when `allowOtherMachines` is true) the rest of the person's own online
 * machines. Primary's ready agents win first; any native provider that is not ready on `primary` (e.g. Claude signed in
 * only on a dedicated VM) is fulfilled from the first own online machine where it is ready, and any configured profile
 * (e.g. Kimi, OpenRouter, Qwen, extra Codex sign-in) from another own online machine is included alongside primary's.
 *
 * Isolation invariant: a provider's owner machine is ONLY ever a machine that itself reports that provider as ready,
 * and NEVER an admin-only (`mine: false`), unreachable, or outdated machine.
 */
export const mergeFleetAgents = (
  primary: MachineId | null,
  views: readonly MachineView[] | null | undefined,
  allowOtherMachines = true,
): IMergedFleetAgents => {
  const list = views ?? [];
  const primaryView =
    (primary ? list.find((v) => v.machine.id === primary) : undefined) ??
    (list.length === 1 && list[0].machine.id === undefined ? list[0] : undefined);
  const primaryAgents = pickerAgents(primaryView?.machine.agents ?? []);
  const owners = new Map<string, MachineId>();

  if (!allowOtherMachines || list.length === 0) {
    if (primary) {
      for (const a of primaryAgents) {
        if (a.available) owners.set(agentKey(a), primary);
      }
    }
    return {
      agents: primaryAgents,
      owners,
      machineFor: (choice) => (choice ? (owners.get(choiceAgentKey(choice)) ?? primary) : primary),
    };
  }

  const others = list.filter((v) => v.machine.id !== primary && isOwnOnlineMachine(v));
  const otherPicked = others.map((v) => ({
    id: v.machine.id,
    agents: pickerAgents(v.machine.agents),
  }));

  const nativeResult: IPickerAgent[] = [];
  const profileResult: IPickerAgent[] = [];
  const seenProfiles = new Set<string>();

  for (const provider of PROVIDERS) {
    const own = primaryAgents.find((a) => a.provider === provider && !a.profile);
    if (own?.available && primary) {
      nativeResult.push(own);
      owners.set(provider, primary);
      continue;
    }
    let borrowed: { id: MachineId; agent: IPickerAgent } | null = null;
    for (const other of otherPicked) {
      const candidate = other.agents.find((a) => a.provider === provider && !a.profile && a.available);
      if (candidate) {
        borrowed = { id: other.id, agent: candidate };
        break;
      }
    }
    if (borrowed) {
      nativeResult.push(borrowed.agent);
      owners.set(provider, borrowed.id);
    } else if (own) {
      nativeResult.push(own);
    }
  }

  for (const a of primaryAgents) {
    if (!a.profile) continue;
    const key = agentKey(a);
    seenProfiles.add(key);
    profileResult.push(a);
    if (a.available && primary) owners.set(key, primary);
  }

  for (const other of otherPicked) {
    for (const a of other.agents) {
      if (!a.profile || !a.available) continue;
      const key = agentKey(a);
      if (seenProfiles.has(key)) continue;
      seenProfiles.add(key);
      profileResult.push(a);
      owners.set(key, other.id);
    }
  }

  const agents = [...nativeResult, ...profileResult];
  return {
    agents,
    owners,
    machineFor: (choice) => (choice ? (owners.get(choiceAgentKey(choice)) ?? primary) : primary),
  };
};

// A machine selected for sign-in must never fall back to another machine's working account.
export const codexMachineOf = (
  id: MachineId,
  views: readonly MachineView[] | null,
): IProviderMachineTarget | null => {
  const view = views?.find((v) => v.machine.id === id && isOwnOnlineMachine(v));
  if (!view) return null;
  return {
    machine: id,
    name: view.machine.name,
    agent: view.machine.agents.find((a) => a.provider === 'codex'),
  };
};

export interface IProviderMachineTarget {
  machine: MachineId;
  name: string;
  agent: MachineAgent | undefined;
}

/**
 * Resolves which machine owns Settings for `provider`: `primary` when `provider` is ready there, else the first of the
 * person's own online machines where `provider` is ready, else `primary`.
 */
export const providerMachineOf = (
  provider: Provider,
  primary: MachineId,
  views: readonly MachineView[] | null | undefined,
): IProviderMachineTarget => {
  const list = views ?? [];
  const primaryView = list.find((v) => v.machine.id === primary);
  const primaryAgent = primaryView?.machine.agents.find((a) => a.provider === provider);
  if (primaryAgent?.status === 'ready') {
    return {
      machine: primary,
      name: primaryView?.machine.name ?? primary,
      agent: primaryAgent,
    };
  }
  for (const v of list) {
    if (v.machine.id === primary || !isOwnOnlineMachine(v)) continue;
    const candidate = v.machine.agents.find((a) => a.provider === provider && a.status === 'ready');
    if (candidate) {
      return {
        machine: v.machine.id,
        name: v.machine.name,
        agent: candidate,
      };
    }
  }
  return {
    machine: primary,
    name: primaryView?.machine.name ?? primary,
    agent: primaryAgent,
  };
};

/**
 * Builds the aggregated agent list for Settings → Models: each built-in provider shows as ready if it is ready on
 * `primary` or any other own online machine, otherwise falls back to `primary`'s own status.
 */
export const mergedSettingsAgents = (
  primary: MachineId,
  views: readonly MachineView[] | null | undefined,
): MachineAgent[] => {
  const out: MachineAgent[] = [];
  for (const provider of PROVIDERS) {
    const target = providerMachineOf(provider, primary, views);
    if (target.agent) out.push(target.agent);
  }
  return out;
};
