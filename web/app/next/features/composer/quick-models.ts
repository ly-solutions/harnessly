// Quick-access model list for the redesigned ModelPicker: synced to Hub PersonSettings (`prefs` key `hx.picker.quick`)
// with instant localStorage cache, and a sensible default built from the machine's available agents.
import { notePrefWrite } from '@/next/core/pref-write';
import { agentKey, type IPickerAgent } from '@/next/features/composer/agents';
import type { AgentModel } from '@/next/protocol/v2';

export const QUICK_MODELS_STORAGE_KEY = 'hx.picker.quick';
const STORAGE_KEY = QUICK_MODELS_STORAGE_KEY;
const DEFAULT_MAX = 6;
const DEFAULT_PER_AGENT = 2;

export interface IQuickEntry {
  key: string;
  agent: IPickerAgent;
  model: AgentModel;
}

/** Stable identifier of one model inside an agent group: `<agentKey>:<modelId>`. */
export const quickModelKey = (agent: Pick<IPickerAgent, 'provider' | 'profile'>, modelId: string): string =>
  `${agentKey(agent)}:${modelId}`;

/** Read the saved list of quick-access model keys; null when the person has never customized it. */
export const loadQuickModels = (): string[] | null => {
  if (typeof localStorage === 'undefined') return null;
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return null;
    return parsed.filter((item): item is string => typeof item === 'string' && item.includes(':'));
  } catch {
    return null;
  }
};

/** Persist a customized quick-access list and sync it to the Hub. */
export const saveQuickModels = (keys: readonly string[]): void => {
  if (typeof localStorage === 'undefined') return;
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(keys));
  } catch {
    // Storage quota or private mode: keep working in memory for this session.
  }
  notePrefWrite(STORAGE_KEY);
};

/** Default quick-access keys: up to two leading models from each available agent (or up to DEFAULT_MAX if one agent). */
export const defaultQuickKeys = (agents: readonly IPickerAgent[], currentKey: string | null): string[] => {
  const available = agents.filter((a) => a.available);
  const perAgent = available.length <= 1 ? DEFAULT_MAX : DEFAULT_PER_AGENT;
  const keys: string[] = [];
  const seen = new Set<string>();
  const add = (key: string) => {
    if (seen.has(key)) return;
    seen.add(key);
    keys.push(key);
  };
  for (const agent of available) {
    let taken = 0;
    for (const model of agent.models) {
      if (keys.length >= DEFAULT_MAX || taken >= perAgent) break;
      add(quickModelKey(agent, model.id));
      taken += 1;
    }
  }
  if (currentKey && !seen.has(currentKey)) {
    const found = findModelEntry(agents, currentKey);
    if (found) keys.unshift(currentKey);
  }
  return keys;
};

/** Lookup an entry by its `<agentKey>:<modelId>` key among the provided agents. */
export const findModelEntry = (agents: readonly IPickerAgent[], key: string): IQuickEntry | null => {
  const sep = key.indexOf(':');
  if (sep <= 0) return null;
  const ak = key.slice(0, sep);
  const mid = key.slice(sep + 1);
  const agent = agents.find((a) => agentKey(a) === ak);
  if (!agent || !agent.available) return null;
  const model = agent.models.find((m) => m.id === mid);
  if (!model) return null;
  return { key, agent, model };
};

/** Never substitute defaults for a personal list. A machine may still be sending its catalog;
 *  the full list and editor remain available when none of the saved models exist here. */
export const resolveQuickEntries = (
  agents: readonly IPickerAgent[],
  saved: readonly string[] | null,
  currentKey: string | null,
): IQuickEntry[] => {
  const source = saved ?? defaultQuickKeys(agents, currentKey);
  const resolved: IQuickEntry[] = [];
  const seen = new Set<string>();
  for (const key of source) {
    if (seen.has(key)) continue;
    const entry = findModelEntry(agents, key);
    if (entry) {
      seen.add(key);
      resolved.push(entry);
    }
  }
  return resolved;
};

/** Split a provider's models into primary and older versions when a provider lists many models. */
export const OLD_MODELS_THRESHOLD = 5;
export const PRIMARY_MODELS_COUNT = 4;

export const splitProviderModels = (
  models: readonly AgentModel[],
  selectedId: string | null,
): { primary: readonly AgentModel[]; older: readonly AgentModel[] } => {
  if (models.length <= OLD_MODELS_THRESHOLD) return { primary: models, older: [] };
  const primary = models.slice(0, PRIMARY_MODELS_COUNT);
  const older = models.slice(PRIMARY_MODELS_COUNT);
  if (selectedId && older.some((m) => m.id === selectedId)) {
    const picked = older.find((m) => m.id === selectedId)!;
    return { primary: [...primary, picked], older: older.filter((m) => m.id !== selectedId) };
  }
  return { primary, older };
};
