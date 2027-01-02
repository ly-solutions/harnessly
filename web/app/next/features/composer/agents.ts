// What each agent can be asked to run, as the machine reports it (machine.agents[].models): the picker over the field
// shows these models and, per model, the depths of thinking it takes. A model's id is what the CLI takes in --model.
import { connectionModel, connectionEffort } from '@/next/features/settings/connection-defaults';
import {
  PROVIDERS,
  type AgentInstallStatus,
  type AgentModel,
  type Effort,
  type MachineAgent,
  type ModelCatalog,
  type Model,
  type PermissionMode,
  type Provider,
} from '@/next/protocol/v2';
import type { Vendor } from '@/next/features/providers/model';
import { locale, t } from '@/next/i18n';

export interface IPickerAgent {
  provider: Provider;
  /** The profile this group runs: null for Claude and Codex themselves. */
  profile?: string | null;
  /** The vendor of a profile group, for its mark; absent for Claude and Codex. */
  vendor?: Vendor | null;
  /** The group a new chat of the agent starts on in place of the agent itself (its main sign-in). */
  preferred?: boolean;
  name: string;
  short: string;
  /** How a profile group's models run, said after the model («Codex через Claude Code»); absent for Claude and Codex. */
  via?: string;
  models: readonly AgentModel[];
  /** A running chat of this agent takes a new model. */
  canSwitch: boolean;
  /** The permission mode a chat of it starts in when it names none (the machine's setting); absent: ask. */
  defaultPermission?: PermissionMode;
  /** Where the model list came from on the machine (live cache or the built-in fallback); absent: not said. */
  catalog?: ModelCatalog;
  /** Ready to run with known models; else its segment says why (not installed, not signed in). */
  available: boolean;
  status: AgentInstallStatus;
}

export const AGY_MAIN_MODES = ['boost', 'workflow', 'goal'] as const;
export const AGY_ADVANCED_MODES = ['swarm', 'teamwork', 'grill'] as const;
export const AGY_MODES = [...AGY_MAIN_MODES, ...AGY_ADVANCED_MODES] as const;
export type AgyMode = (typeof AGY_MODES)[number];

export const isAgyMode = (value: unknown): value is AgyMode =>
  typeof value === 'string' && (AGY_MODES as readonly string[]).includes(value);

export const AGY_MODE_SLASH: Record<AgyMode, string> = {
  boost: '/boost',
  workflow: '/run-workflow',
  goal: '/goal',
  swarm: '/swarm',
  teamwork: '/teamwork',
  grill: '/grill-me',
};

export const AGY_MODE_ICON: Record<AgyMode, string> = {
  boost: 'zap',
  workflow: 'workflow',
  goal: 'sparkles',
  swarm: 'layers',
  teamwork: 'users',
  grill: 'message-circle',
};

export const applyAgyMode = (
  text: string,
  choice?: { provider?: Provider | null; agyMode?: AgyMode | null } | null,
): string => {
  if (!choice || choice.provider !== 'antigravity' || !choice.agyMode) return text;
  const trimmed = text.trim();
  if (!trimmed || trimmed.startsWith('/')) return text;
  return `${AGY_MODE_SLASH[choice.agyMode]} ${trimmed}`;
};

export interface IModelChoice {
  provider: Provider;
  /** The profile of the group the model is from; null or absent on Claude and Codex themselves. */
  profile?: string | null;
  model: string | null;
  /** Null: the model's own default depth, or one the agent has not said. */
  effort: Effort | null;
  /** Claude Code's ultracode: a mode beside the depth (dynamic workflows with subagents on every task), not a level. */
  ultracode: boolean;
  /** The CLI's fast mode, on a model that runs it; absent is off. */
  fast?: boolean;
  /** Antigravity's slash-command execution mode (Boost, Dynamic Workflows, Goal, Swarm, Teamwork, Grill-me). */
  agyMode?: AgyMode | null;
  /** How the agent asks before it acts; null or absent: the machine's default, for a chat that never chose. */
  permission?: PermissionMode | null;
}

/** One line on where the machine's model list came from: its CLI's cache (and when), or the built-in fallback and why.
 *  Null where the machine does not say, and for Claude Code's own aliases, which have no cache to be stale. */
export const catalogNote = (agent: Pick<IPickerAgent, 'provider' | 'profile' | 'catalog'>): string | null => {
  const c = agent.catalog;
  if (!c || agent.profile) return null;
  if (c.source === 'models-cache') {
    const at = c.fetchedAt ? new Date(c.fetchedAt) : null;
    return at && !Number.isNaN(at.getTime())
      ? t('next.picker.catalog.cached', { when: at.toLocaleDateString(locale()) })
      : t('next.picker.catalog.cachedUnknown');
  }
  if (agent.provider !== 'codex' && c.warnings.length === 0) return null;
  return [t('next.picker.catalog.fallback'), ...c.warnings].join(' ');
};

export const effortLabel = (effort: Effort): string => t(`next.picker.effort.${effort}`);
export const effortHint = (effort: Effort): string => t(`next.picker.effortHint.${effort}`);

export const AGENT_NAMES: Record<Provider, { name: string; short: string }> = {
  claude: { name: 'Claude Code', short: 'Claude' },
  codex: { name: 'Codex', short: 'Codex' },
  antigravity: { name: 'Antigravity', short: 'Antigravity' },
};

/** The profile a choice carries: nothing at all on Claude and Codex themselves. */
const profileOf = (agent: IPickerAgent): { profile?: string } =>
  agent.profile ? { profile: agent.profile } : {};

/** The key of a group in the picker: its profile, else the agent. */
export const agentKey = (a: { provider: Provider; profile?: string | null }): string =>
  a.profile ?? a.provider;
export const choiceAgentKey = (c: Pick<IModelChoice, 'provider' | 'profile'>): string => agentKey(c);

const pickerAgent = (agent: MachineAgent): IPickerAgent => ({
  provider: agent.provider,
  ...AGENT_NAMES[agent.provider],
  ...(agent.provider === 'antigravity' ? { short: `Antigravity · ${t('next.agents.experimental')}` } : {}),
  models:
    agent.provider === 'antigravity'
      ? agent.models.map((model) => ({ ...model, fast: false, ultracode: false }))
      : agent.models,
  // Antigravity says it can switch only when its chats run beside their ACP bridge.
  canSwitch: agent.canSwitchModel,
  ...(agent.defaultPermission ? { defaultPermission: agent.defaultPermission } : {}),
  ...(agent.modelCatalog ? { catalog: agent.modelCatalog } : {}),
  available: agent.status === 'ready' && agent.models.length > 0,
  status: agent.status,
});

/** Every agent the machine reports, in the protocol's order: the picker's segments; one not ready says why. */
export const pickerAgents = (agents: readonly MachineAgent[]): IPickerAgent[] => {
  const own = PROVIDERS.flatMap((provider) => agents.filter((a) => a.provider === provider));
  return [...own.map(pickerAgent), ...shortNames(own.flatMap((a) => profileAgents(a)))];
};

/** The CLI a profile group runs in, for telling apart two groups of one account. */
const CLI_NAME: Partial<Record<Provider, string>> = { claude: 'Claude Code', codex: 'Codex' };

/** The name of a profile group as its tab says it: the vendor alone («GPT» of «GPT · подписка ChatGPT»), unless two
 *  groups would read the same, which keep their whole names. One account run in two CLIs (a local model is both a
 *  Claude Code and a Codex profile) is told by the CLI: «Ollama · Claude Code», «Ollama · Codex». */
const shortNames = (groups: IPickerAgent[]): IPickerAgent[] => {
  const head = (name: string) => name.split(' · ')[0].trim() || name;
  const tail = (name: string) => name.split(' · ').slice(1).join(' · ').trim() || name;
  const count = new Map<string, number>();
  const whole = new Map<string, number>();
  for (const g of groups) {
    count.set(head(g.name), (count.get(head(g.name)) ?? 0) + 1);
    whole.set(g.name, (whole.get(g.name) ?? 0) + 1);
  }
  return groups.map((g) => {
    if (count.get(head(g.name)) === 1) return { ...g, short: head(g.name) };
    const cli = CLI_NAME[g.provider];
    return (whole.get(g.name) ?? 0) > 1 && cli ? { ...g, short: `${tail(g.name)} · ${cli}` } : g;
  });
};

/** How a profile's models run: GPT on the ChatGPT plan goes through Codex into Claude Code, the rest through the CLI
 *  that runs them. */
const viaOf = (provider: Provider, vendor: Vendor | null | undefined): string => {
  if (provider === 'claude' && vendor === 'gpt') return t('next.picker.via.codexInClaude');
  return provider === 'claude' ? t('next.picker.via.claude') : t('next.picker.via.codex');
};

/** The model as the picker names it in full: «GPT-6.1 Sol · Codex через Claude Code», «Opus» for Claude's own. */
export const modelLine = (agent: IPickerAgent, model: string | null): string => {
  const name = modelName(agent, model);
  return agent.via ? `${name} · ${agent.via}` : name;
};

/** The groups of the agent's profiles that have a key and models, after Claude and Codex. */
const profileAgents = (agent: MachineAgent): IPickerAgent[] =>
  (agent.provider === 'antigravity' ? [] : (agent.profiles ?? []))
    .filter((p) => p.configured && p.models.length > 0)
    .map((p) => ({
      provider: agent.provider,
      profile: p.id,
      vendor: p.vendor,
      name: p.label,
      short: p.label,
      via: viaOf(agent.provider, p.vendor),
      models: p.models,
      // A running chat takes a model of its own profile only; the runtime says so by the agent's flag.
      canSwitch: agent.canSwitchModel,
      ...(agent.defaultPermission ? { defaultPermission: agent.defaultPermission } : {}),
      // A configured profile has its own credentials; only the CLI installation is shared with the native agent.
      available: agent.status !== 'missing',
      status: agent.status === 'missing' ? 'missing' : 'ready',
    }));

/** The label of the profile a chat runs on when its key was removed (the profile is listed, but without a key); else null. */
export const removedKeyOf = (
  agents: readonly MachineAgent[],
  provider: Provider,
  profile: string | null | undefined,
): string | null => {
  if (!profile) return null;
  const found = agents.find((a) => a.provider === provider)?.profiles?.find((p) => p.id === profile);
  return found && !found.configured ? found.label : null;
};

/** What signs an agent in on the machine, typed in a terminal there. */
export const LOGIN_COMMANDS = {
  claude: 'claude auth login',
  codex: 'codex login',
  antigravity: 'agy acp --login',
} as const satisfies Record<Provider, string>;

/** No agent of the machine can start a chat, and at least one is installed but signed out: the person has to sign in
 *  (a chat started now would wait for an agent that never answers). */
export const signInNeeded = (agents: readonly IPickerAgent[]): boolean =>
  !agents.some((a) => a.available) && agents.some((a) => a.status === 'login-required');

/** Why an agent cannot start a chat, in its segment. */
export const unavailableNote = (agent: IPickerAgent): string =>
  agent.status === 'login-required'
    ? t('next.picker.loginRequired', { agent: agent.name, command: LOGIN_COMMANDS[agent.provider] })
    : t('next.picker.notInstalled', { agent: agent.name });

/** One agent of the machine, for a chat that already runs it; null when the machine does not report it. */
export const pickerAgentOf = (
  agents: readonly MachineAgent[],
  provider: Provider,
  profile: string | null = null,
): IPickerAgent | null => {
  if (profile !== null)
    return provider === 'antigravity'
      ? null
      : (pickerAgents(agents).find((a) => a.provider === provider && a.profile === profile) ?? null);
  const agent = agents.find((a) => a.provider === provider);
  return agent ? pickerAgent(agent) : null;
};

/** Keep the reported identity visible while the machine catalogue is missing or out of date. */
export const chatAgent = (
  agents: readonly MachineAgent[],
  provider: Provider,
  profile?: string,
): IPickerAgent =>
  pickerAgentOf(agents, provider, profile) ?? {
    provider,
    profile,
    name: profile ?? AGENT_NAMES[provider].name,
    short: profile ?? AGENT_NAMES[provider].short,
    models: [],
    canSwitch: false,
    available: false,
    status: 'missing',
  };

export const supportedEffort = (model: AgentModel | null, effort: Effort | null): Effort | null =>
  effort && model?.efforts.includes(effort) ? effort : null;

// A full id as Claude's transcript names it: claude-opus-5-5, claude-sonnet-5-5-20261001, the [1m] suffix.
const FULL_ID = /^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?(\[1m\])?$/;

/** The listed model the id is: by its id, or a full id by its family's alias (claude-opus-5-5 is «opus»). */
export const modelOf = <M extends { id: string }>(
  agent: { provider: Provider; profile?: string | null; models: readonly M[] },
  model: string | null,
): M | null => {
  const exact = agent.models.find((m) => m.id === model);
  if (exact || !model || agent.provider !== 'claude' || agent.profile) return exact ?? null;
  const family = FULL_ID.exec(model)?.[1];
  return agent.models.find((m) => m.id === family) ?? null;
};

/** A full id as people say it: claude-opus-5-5 is «Opus 5.5»; "" when it is not one. */
const spokenId = (model: string): string => {
  const parts = FULL_ID.exec(model);
  if (!parts) return '';
  const [, family, major, minor] = parts;
  return `${family[0].toUpperCase()}${family.slice(1)} ${minor ? `${major}.${minor}` : major}`;
};

/** A model of a subagent as a row names it: a full id as people say it («Sonnet 5.5»), an alias with a capital. */
export const shortModelName = (model: string): string =>
  spokenId(model) || `${model[0].toUpperCase()}${model.slice(1)}`;

/** The model as the pill names it: its label, a full id as people say it, or the id as the agent reported it. */
export const modelName = (agent: IPickerAgent, model: string | null): string => {
  const exact = agent.models.find((m) => m.id === model);
  if (exact) return exact.label;
  if (!model) return agent.name;
  return spokenId(model) || model;
};

// A vendor profile behind a CLI has its own model order and effort defaults.
export const firstChoice = (agent: IPickerAgent): IModelChoice => {
  const native = !agent.profile || (agent.provider === 'codex' && agent.profile.startsWith('cx-'));
  const model = native ? connectionModel(agent.provider, agent.models) : agent.models[0];
  return {
    provider: agent.provider,
    ...profileOf(agent),
    model: model.id,
    effort: supportedEffort(model, native ? connectionEffort(model) : model.defaultEffort),
    ultracode: false,
  };
};

/** The modes a change that still waits for the agent asks for; null or absent: none waits. */
export interface IAskedModes {
  ultracodeAsked?: boolean | null;
  fastAsked?: boolean | null;
  permissionAsked?: PermissionMode | null;
}

/** The choice a further change starts from: `value` with the modes that wait already in it. The server keeps only the
 *  latest ask, so a change made from the modes the agent runs in now would silently take the waiting ones back. */
export const waitingChoice = (value: IModelChoice, asked: IAskedModes): IModelChoice => ({
  ...value,
  ultracode: asked.ultracodeAsked ?? value.ultracode,
  ...(asked.fastAsked != null && asked.fastAsked !== (value.fast === true) ? { fast: asked.fastAsked } : {}),
  ...(asked.permissionAsked ? { permission: asked.permissionAsked } : {}),
});

/** A model change keeps the depth when the new model takes it, else takes the new model's default; ultracode stays
 *  on only on a model that runs it. */
export const withModel = (choice: IModelChoice, agent: IPickerAgent, model: AgentModel): IModelChoice => ({
  provider: agent.provider,
  ...profileOf(agent),
  model: model.id,
  effort: supportedEffort(model, choice.effort) ?? supportedEffort(model, model.defaultEffort),
  ultracode: choice.ultracode && model.ultracode === true,
  ...modesOf(choice, model),
});

/** The fast and permission modes of a choice on a model: fast only where the model runs it; none that are off or
 *  not chosen, so a choice without them stays as it was. */
export const modesOf = (
  choice: Pick<IModelChoice, 'fast' | 'permission'>,
  model: AgentModel | undefined,
): Pick<IModelChoice, 'fast' | 'permission'> => ({
  ...(choice.fast && model?.fast === true ? { fast: true } : {}),
  ...(choice.permission ? { permission: choice.permission } : {}),
});

/** The model a new chat is created with: the depth, ultracode and the fast and permission modes of the choice; modes
 *  that are off or not chosen are left out. */
export const launchModel = (choice: IModelChoice & { model: string }): Model => ({
  id: choice.model,
  effort: choice.effort,
  ...(choice.ultracode ? { ultracode: true } : {}),
  ...(choice.fast ? { fast: true } : {}),
  ...(choice.permission ? { permission: choice.permission } : {}),
});
