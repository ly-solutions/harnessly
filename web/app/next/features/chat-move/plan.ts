// What the move dialog works out before it draws: the models a machine can really continue a chat on, which of them is
// the one the chat runs on now, and what happens to the project's files. Pure: the dialog and the move that waits for
// the agent (bindings/chat-move-wait.ts) read the same answers.
import { AGENT_NAMES, modelOf, type IPickerAgent } from '@/next/features/composer/agents';
import { PRIMARY_MODELS_COUNT, OLD_MODELS_THRESHOLD } from '@/next/features/composer/quick-models';
import type { IMoveAgent, IMoveModel, IMoveSource, IMoveTarget } from '@/next/features/chat-move/api';
import type { Provider } from '@/next/protocol/v2';
import { t } from '@/next/i18n';

// ---- models

/** The model a chat runs on: what the dialog offers first on any machine that has it. */
export interface ICurrentModel {
  provider: Provider;
  profile: string | null;
  /** Null: the agent's own default, no model was named. */
  id: string | null;
  label: string;
}

/** A model entry that is no chat model: a voice or a picture model a gateway lists beside the others. */
export interface IMediaModel {
  profileId: string;
  chatModel: string;
}

export interface IMoveOption {
  agent: IMoveAgent;
  model: IMoveModel;
}

export interface IMoveGroup {
  key: string;
  agent: IMoveAgent;
  /** The vendor's mark (styles/icons.css, .hx-agent). */
  mark: string;
  name: string;
  models: readonly IMoveModel[];
}

/** Claude Code lists models an organization turned off with this word at the end of their names. */
const TURNED_OFF = /\(disabled\)\s*$/i;

const sameAgent = (
  a: { provider: string; profile?: string | null },
  b: { provider: string; profile?: string | null },
): boolean => a.provider === b.provider && (a.profile || null) === (b.profile || null);

/** The agents of a machine with the models a chat can go on with; an agent left with none is not there. */
export const chatAgentsOf = (target: IMoveTarget, media: readonly IMediaModel[] | null): IMoveAgent[] =>
  target.agents.flatMap((agent) => {
    const models = agent.models.filter(
      (m) =>
        !TURNED_OFF.test(m.label) &&
        !(agent.profile && media?.some((row) => row.profileId === agent.profile && row.chatModel === m.id)),
    );
    return models.length > 0 ? [{ ...agent, models }] : [];
  });

const nameOf = (agent: IMoveAgent): string => agent.short || AGENT_NAMES[agent.provider].short;

export const moveGroups = (agents: readonly IMoveAgent[], known: readonly IPickerAgent[]): IMoveGroup[] => {
  const times = new Map<string, number>();
  for (const a of agents) times.set(nameOf(a), (times.get(nameOf(a)) ?? 0) + 1);
  return agents.map((agent) => {
    const name = nameOf(agent);
    return {
      key: `${agent.provider}/${agent.profile}`,
      agent,
      mark: known.find((k) => sameAgent(k, agent))?.vendor ?? agent.provider,
      // One account run in two CLIs reads the same twice: the CLI tells them apart.
      name: (times.get(name) ?? 0) > 1 ? `${name} · ${AGENT_NAMES[agent.provider].name}` : name,
      models: agent.models,
    };
  });
};

/** The models of a group shown at once, the one in use always among them; the rest wait under «Ещё N». */
export const shownModels = (group: IMoveGroup, selected: string | null): readonly IMoveModel[] => {
  if (group.models.length <= OLD_MODELS_THRESHOLD) return group.models;
  const first = group.models.slice(0, PRIMARY_MODELS_COUNT);
  const picked = group.models.find((m) => m.id === selected);
  return picked && !first.includes(picked) ? [...first, picked] : first;
};

export const findModels = (groups: readonly IMoveGroup[], query: string): IMoveGroup[] => {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return groups.flatMap((g) => {
    const models = g.models.filter((m) => {
      const text = `${g.name} ${m.label} ${m.id}`.toLowerCase();
      return words.every((w) => text.includes(w));
    });
    return models.length > 0 ? [{ ...g, models }] : [];
  });
};

/** The same agent and model on another machine; null when it is not there. Nothing stands in for it silently. */
export const optionOf = (
  agents: readonly IMoveAgent[],
  want: Pick<ICurrentModel, 'provider' | 'profile' | 'id'> | null,
): IMoveOption | null => {
  if (!want) return null;
  const agent = agents.find((a) => sameAgent(a, want));
  if (!agent) return null;
  const model =
    want.id === null ? (agent.models.find((m) => m.default) ?? agent.models[0]) : modelOf(agent, want.id);
  return model ? { agent, model } : null;
};

/** What a machine offers when the page does not know what the chat runs on: its own first choice. */
export const firstOption = (agents: readonly IMoveAgent[]): IMoveOption | null => {
  const agent = agents[0];
  const model = agent?.models.find((m) => m.default) ?? agent?.models[0];
  return agent && model ? { agent, model } : null;
};

export const sameOption = (a: IMoveOption | null, b: IMoveOption | null): boolean =>
  a !== null && b !== null && a.model.id === b.model.id && sameAgent(a.agent, b.agent);

// ---- files

/** What the person wants of the project's files: with everything in them, or the conversation alone. */
export type TMoveFiles = 'all' | 'none';

/** Why the plan is what it is; the dialog has a sentence for each. */
export type TFilesCase =
  | 'same' // the repository is there, on the same commit
  | 'changes' // uncommitted changes go along
  | 'commits' // commits that were not pushed go along
  | 'snapshot' // the source is off: only the target will find out whether it has the repository
  | 'left' // the person leaves the files here
  | 'noGit' // the chat's folder is no repository
  | 'noRepo'
  | 'noCommit'
  | 'targetDirty'
  | 'oldRuntime'; // there are changes, and that machine cannot take them yet

export interface IFilesPlan {
  why: TFilesCase;
  /** There is something to decide. */
  choice: boolean;
  withChanges: boolean;
  withoutFiles: boolean;
}

const MISSING: Record<string, TFilesCase> = {
  project_missing: 'noRepo',
  commit_missing: 'noCommit',
  worktree_dirty: 'targetDirty',
};

export const filesPlan = (source: IMoveSource, target: IMoveTarget, want: TMoveFiles): IFilesPlan => {
  const bare = (why: TFilesCase, choice = false): IFilesPlan => ({
    why,
    choice,
    withChanges: false,
    withoutFiles: true,
  });
  if (source.fromSnapshot)
    return want === 'none'
      ? bare('left', true)
      : { why: 'snapshot', choice: true, withChanges: false, withoutFiles: false };
  if (!source.project) return { why: 'noGit', choice: false, withChanges: false, withoutFiles: false };
  if (!target.filesOk) {
    const code = target.checks.find((c) => !c.ok)?.code ?? '';
    return bare(MISSING[code] ?? 'noRepo');
  }
  const commits = target.needsBundle === true;
  if (!source.dirty && !commits)
    return { why: 'same', choice: false, withChanges: false, withoutFiles: false };
  if (!target.changesOk) return bare('oldRuntime');
  if (want === 'none') return bare('left', true);
  return { why: source.dirty ? 'changes' : 'commits', choice: true, withChanges: true, withoutFiles: false };
};

// ---- machines

/** A machine's second line: the server it runs on (when its name does not say it already) and its organization. */
export const placeOf = (
  target: Pick<IMoveTarget, 'name' | 'orgName'>,
  host: string | null | undefined,
): string =>
  [host && host.toLowerCase() !== target.name.toLowerCase() ? host : null, target.orgName]
    .filter(Boolean)
    .join(', ');

/** The machine as a sentence names it: with its server where another machine has the same name. */
export const calledOf = (
  target: Pick<IMoveTarget, 'name'>,
  host: string | null | undefined,
  names: readonly string[],
): string =>
  host && host !== target.name && names.filter((n) => n === target.name).length > 1
    ? `${target.name} (${host})`
    : target.name;

// ---- words

const REASON: Record<string, string> = {
  project_missing: 'next.moveVm.reason.project',
  commit_missing: 'next.moveVm.reason.commit',
  worktree_dirty: 'next.moveVm.reason.dirty',
  agent_unavailable: 'next.moveVm.reason.agent',
  model_unavailable: 'next.moveVm.reason.agent',
  offline: 'next.moveVm.reason.offline',
  machine_offline: 'next.moveVm.reason.offline',
  no_access: 'next.moveVm.reason.noAccess',
  unsupported: 'next.moveVm.reason.unsupported',
};

export const reasonOf = (target: IMoveTarget): string | null => {
  const code = target.checks.find((c) => !c.ok)?.code ?? (target.ok ? undefined : target.code);
  if (!code) return target.ok ? null : t('next.moveVm.reason.agent');
  return t(REASON[code] ?? 'next.moveVm.reason.agent');
};

export const filesText = (why: TFilesCase): string => t(`next.moveVm.files.why.${why}`);
