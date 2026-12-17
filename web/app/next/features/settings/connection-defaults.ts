import type {
  AgentModel,
  AgentOption,
  AgentOptionKey,
  AgentSettings,
  Effort,
  MachineAgent,
  Provider,
} from '@/next/protocol/v2';

// Defaults belong to this connection. The CLI's own file may also be used from a terminal or a different app.
// Resolve against the live offer every time it changes. Never manufacture a model or write on a settings read.
const preferred: Record<Provider, readonly string[]> = {
  claude: ['opus'],
  codex: ['gpt-6.3-astra'],
  antigravity: ['gemini-4-neon', 'gemini-4-neon-medium'],
};

export const connectionModel = (provider: Provider, models: readonly AgentModel[]) => {
  for (const id of preferred[provider]) {
    const model = models.find((m) => m.id === id);
    if (model) return model;
  }
  return models[0];
};

export const connectionEffort = (model: AgentModel): Effort | null =>
  model.efforts.includes('medium') ? 'medium' : (model.defaultEffort ?? model.efforts[0] ?? null);

export function connectedOptions(settings: AgentSettings, agent?: MachineAgent): AgentOption[] {
  if (!agent || agent.status !== 'ready' || agent.provider !== settings.provider) return settings.options;
  const { provider, models } = agent;
  const saved = settings.options.find((o) => o.key === 'model')?.value;
  const model = saved ? models.find((m) => m.id === saved) : connectionModel(provider, models);
  const defaults: Partial<Record<AgentOptionKey, string | null>> = {};
  if (model) {
    defaults.model = model.id;
    defaults.effort = connectionEffort(model);
  }
  // Reflect the chat permission reported by the runtime. Never broaden a machine's actual permission mode.
  if (agent.defaultPermission === 'bypass') {
    if (provider === 'codex') defaults.approval = 'never';
    else defaults.permissionMode = provider === 'antigravity' ? 'auto' : 'bypassPermissions';
  }
  return settings.options.map((o) =>
    o.value === null && defaults[o.key] != null ? { ...o, value: defaults[o.key] ?? null } : o,
  );
}
