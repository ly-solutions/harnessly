// The model a new chat starts on, with the pill to change it (features/composer/start-choice.ts says the order): the
// start page's field and a design's first message take it the same way.
import { useEffect, useMemo, useState } from 'react';
import { PREF_WRITE_EVENT } from '@/next/core/pref-write';
import { signInNeeded, type IModelChoice, type IPickerAgent } from '@/next/features/composer/agents';
import { mergeFleetAgents } from '@/next/features/composer/fleet-agents';
import { useTourStep } from '@/next/features/tour/use-tour-step';
import { tourFact } from '@/next/stores/tour';
import { LAST_KEY, readLastChoice, rememberChoice, startChoice } from '@/next/features/composer/start-choice';
import { useAgentSettings } from '@/next/bindings/settings-data';
import { loadCodexLogins } from '@/next/features/settings/codex-logins-api';
import { isRefused } from '@/next/features/settings/platform-answer';
import { noteCodexMain, useCodexMain } from '@/next/stores/codex-main';
import type { MachineId } from '@/next/protocol/v2';
import { useMachine, useMachines } from '@/next/stores/machines';

/** The quickest and cheapest model the machine has (Haiku, a mini), for a lesson's request; null when none is ready. */
export const cheapestChoice = (ready: readonly IPickerAgent[]): IModelChoice | null => {
  const tiers = [/haiku/i, /mini|nano|flash|lite/i];
  for (const tier of tiers) {
    for (const agent of ready) {
      const model = agent.models.find((m) => tier.test(m.id) || tier.test(m.label));
      if (!model) continue;
      return {
        provider: agent.provider,
        profile: agent.profile ?? null,
        model: model.id,
        effort: model.efforts.includes('low') ? 'low' : null,
        ultracode: false,
      };
    }
  }
  return null;
};

/** The profiles of the other sign-ins of Codex start so (cmd/runtime/codex_logins.go). */
const CODEX_LOGIN = 'cx-';

/** The main sign-in of Codex on the machine, read once when the machine has other sign-ins at all. */
const useCodexMainOf = (machine: MachineId | null, agents: readonly IPickerAgent[]): string | null => {
  const main = useCodexMain(machine);
  const asks =
    machine !== null && main === undefined && agents.some((a) => a.profile?.startsWith(CODEX_LOGIN));
  useEffect(() => {
    if (!asks || machine === null) return;
    void loadCodexLogins(machine).then((res) => {
      if (!('ok' in res) || isRefused(res.value)) return;
      noteCodexMain(machine, res.value.logins.find((l) => l.main)?.profile ?? null);
    });
  }, [asks, machine]);
  return main ?? null;
};

export const useStartChoice = (machine: MachineId | null, allowOtherMachines = true) => {
  const machineView = useMachine(machine);
  const allMachines = useMachines();
  const fleet = useMemo(
    () => mergeFleetAgents(machine, allMachines ?? (machineView ? [machineView] : []), allowOtherMachines),
    [machine, allMachines, machineView, allowOtherMachines],
  );
  const codexMachine = fleet.owners.get('codex') ?? machine;
  const main = useCodexMainOf(codexMachine, fleet.agents);
  const agents = fleet.agents.map((a) =>
    main !== null && a.profile === main ? { ...a, preferred: true } : a,
  );
  const [picked, setPicked] = useState<IModelChoice | null>(null);
  const [last, setLast] = useState(readLastChoice);
  // Hub preferences can arrive after the home page mounts. A local pick still takes precedence.
  useEffect(() => {
    const update = (event: StorageEvent) => {
      if (event.key === LAST_KEY || event.key === null) setLast(readLastChoice());
    };
    // The browser only sends a storage event to other windows. A picker kept
    // mounted in this window also needs a switch made in a different chat.
    const local = (event: Event) => {
      if ((event as CustomEvent<string>).detail === LAST_KEY) setLast(readLastChoice());
    };
    window.addEventListener('storage', update);
    window.addEventListener(PREF_WRITE_EVENT, local);
    return () => {
      window.removeEventListener('storage', update);
      window.removeEventListener(PREF_WRITE_EVENT, local);
    };
  }, []);
  const ready = agents.filter((a) => a.available);
  const ownerOf = (provider: IModelChoice['provider']): MachineId | null =>
    fleet.owners.get(provider) ?? machine;
  const readsSettings = (provider: IModelChoice['provider']) =>
    ownerOf(provider) !== null && ready.some((a) => a.provider === provider && !a.profile);
  const claudeSettings = useAgentSettings(ownerOf('claude') ?? '', 'claude', readsSettings('claude'));
  const codexSettings = useAgentSettings(ownerOf('codex') ?? '', 'codex', readsSettings('codex'));
  const antigravitySettings = useAgentSettings(
    ownerOf('antigravity') ?? '',
    'antigravity',
    readsSettings('antigravity'),
  );
  const choice = startChoice({
    ready,
    picked,
    last,
    settings: {
      antigravity: antigravitySettings.state.k === 'ready' ? antigravitySettings.state.value.options : null,
      claude: claudeSettings.state.k === 'ready' ? claudeSettings.state.value.options : null,
      codex: codexSettings.state.k === 'ready' ? codexSettings.state.value.options : null,
    },
  });
  // A lesson's request goes on the cheapest model unless the person picked one; with no agent at all the lesson passes
  // over the request (tourFact `agent:none`).
  const cheap = useTourStep()?.cheap === true;
  const known = machineView?.machine.agents !== undefined;
  const none = known && ready.length === 0;
  useEffect(() => {
    if (known) tourFact('agent:none', none);
  }, [known, none]);
  const lesson = cheap && picked === null ? cheapestChoice(ready) : null;
  const activeChoice = lesson ?? choice;
  const targetMachine = fleet.machineFor(activeChoice) ?? machine;
  const onPick = (next: IModelChoice) => {
    setPicked(next);
    rememberChoice(next);
  };
  return {
    choice: activeChoice,
    agents,
    onPick,
    signIn: known && signInNeeded(agents),
    targetMachine,
    machineFor: fleet.machineFor,
  };
};
