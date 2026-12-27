import { describe, expect, it } from 'vitest';
import {
  codexMachineOf,
  mergeFleetAgents,
  mergedSettingsAgents,
  providerMachineOf,
} from '@/next/features/composer/fleet-agents';
import type { MachineAgent, MachineId, Provider } from '@/next/protocol/v2';
import type { MachineView } from '@/next/stores/machines';

const model = (id: string, label = id) => ({
  id,
  label,
  hint: '',
  efforts: ['medium' as const],
  defaultEffort: 'medium' as const,
});

const agent = (
  provider: Provider,
  status: MachineAgent['status'],
  models = status === 'ready' ? [model(`${provider}-default`)] : [],
  profiles?: MachineAgent['profiles'],
): MachineAgent => ({
  provider,
  version: null,
  status,
  models: [...models],
  canSwitchModel: true,
  ...(profiles ? { profiles } : {}),
});

const machineView = (
  id: MachineId,
  name: string,
  agents: MachineAgent[],
  opts: Partial<{
    mine: boolean;
    reach: 'online' | 'unreachable' | 'unknown';
    runtime: 'v2' | 'outdated' | 'unknown';
  }> = {},
): MachineView => ({
  machine: {
    id,
    name,
    host: `${name}.local`,
    reach: opts.reach ?? 'online',
    runtime: null,
    lastSeenAt: 1,
    mine: opts.mine ?? true,
    agents,
  },
  runtime: opts.runtime ?? 'v2',
  epoch: 'e1',
  features: [],
  limits: null,
});

describe('mergeFleetAgents (HRN-2236: split fleet & strict Claude isolation)', () => {
  const dev2 = machineView('m-dev2', 'dev-2', [
    agent('claude', 'login-required'),
    agent(
      'codex',
      'ready',
      [model('gpt-6.2-sol', 'GPT-6.2-Sol')],
      [
        {
          id: 'kimi',
          label: 'Kimi Code',
          vendor: 'kimi',
          configured: true,
          models: [model('kimi-k2', 'Kimi K2')],
        },
        {
          id: 'own-api',
          label: 'Own API',
          vendor: 'own',
          configured: true,
          models: [model('or-1', 'Own Model')],
        },
      ],
    ),
    agent('antigravity', 'ready', [model('gemini-neon', 'Gemini Neon')]),
  ]);

  const claudeVm = machineView('m-claude', 'claude-vm', [
    agent('claude', 'ready', [model('claude-opus-5-5', 'Opus'), model('claude-sonnet-5-5', 'Sonnet')]),
    agent('codex', 'missing'),
    agent('antigravity', 'missing'),
  ]);

  it('surfaces ready Claude from claude-vm when dev-2 is primary, and routes each provider to its own VM', () => {
    const merged = mergeFleetAgents('m-dev2', [dev2, claudeVm], true);

    const claude = merged.agents.find((a) => a.provider === 'claude' && !a.profile);
    const codex = merged.agents.find((a) => a.provider === 'codex' && !a.profile);
    const agy = merged.agents.find((a) => a.provider === 'antigravity' && !a.profile);
    const kimi = merged.agents.find((a) => a.profile === 'kimi');

    expect(claude?.available).toBe(true);
    expect(claude?.status).toBe('ready');
    expect(codex?.available).toBe(true);
    expect(agy?.available).toBe(true);
    expect(kimi?.available).toBe(true);

    // Strict routing: Claude ONLY goes to claude-vm; Codex/Antigravity/Kimi go to dev-2.
    expect(
      merged.machineFor({ provider: 'claude', model: 'claude-opus-5-5', effort: 'medium', ultracode: false }),
    ).toBe('m-claude');
    expect(
      merged.machineFor({ provider: 'codex', model: 'gpt-6.2-sol', effort: 'medium', ultracode: false }),
    ).toBe('m-dev2');
    expect(
      merged.machineFor({
        provider: 'antigravity',
        model: 'gemini-neon',
        effort: 'medium',
        ultracode: false,
      }),
    ).toBe('m-dev2');
    expect(
      merged.machineFor({
        provider: 'codex',
        profile: 'kimi',
        model: 'kimi-k2',
        effort: 'medium',
        ultracode: false,
      }),
    ).toBe('m-dev2');
  });

  it('keeps Codex, Antigravity, and API providers available when claude-vm is primary', () => {
    const merged = mergeFleetAgents('m-claude', [claudeVm, dev2], true);

    expect(merged.agents.find((a) => a.provider === 'claude' && !a.profile)?.available).toBe(true);
    expect(merged.agents.find((a) => a.provider === 'codex' && !a.profile)?.available).toBe(true);
    expect(merged.agents.find((a) => a.provider === 'antigravity' && !a.profile)?.available).toBe(true);
    expect(merged.agents.find((a) => a.profile === 'kimi')?.available).toBe(true);
    expect(merged.agents.find((a) => a.profile === 'own-api')?.available).toBe(true);

    expect(
      merged.machineFor({ provider: 'claude', model: 'claude-opus-5-5', effort: 'medium', ultracode: false }),
    ).toBe('m-claude');
    expect(
      merged.machineFor({ provider: 'codex', model: 'gpt-6.2-sol', effort: 'medium', ultracode: false }),
    ).toBe('m-dev2');
  });

  it('enforces strict Claude isolation: never borrows Claude from an admin-only (mine: false) machine', () => {
    const foreignClaude = machineView(
      'm-other-person',
      'colleague-vm',
      [agent('claude', 'ready', [model('claude-opus-5-5', 'Opus')])],
      { mine: false },
    );
    const merged = mergeFleetAgents('m-dev2', [dev2, foreignClaude], true);

    const claude = merged.agents.find((a) => a.provider === 'claude' && !a.profile);
    expect(claude?.available).toBe(false);
    expect(claude?.status).toBe('login-required');
    expect(merged.owners.has('claude')).toBe(false);
  });

  it('never borrows Claude from an unreachable or outdated machine', () => {
    const offlineVm = machineView('m-claude-off', 'claude-vm-off', claudeVm.machine.agents, {
      reach: 'unreachable',
    });
    const outdatedVm = machineView('m-claude-old', 'claude-vm-old', claudeVm.machine.agents, {
      runtime: 'outdated',
    });
    const merged = mergeFleetAgents('m-dev2', [dev2, offlineVm, outdatedVm], true);

    const claude = merged.agents.find((a) => a.provider === 'claude' && !a.profile);
    expect(claude?.available).toBe(false);
    expect(claude?.status).toBe('login-required');
    expect(merged.owners.has('claude')).toBe(false);
  });

  it('stays strictly on primary when allowOtherMachines is false', () => {
    const merged = mergeFleetAgents('m-dev2', [dev2, claudeVm], false);
    const claude = merged.agents.find((a) => a.provider === 'claude' && !a.profile);
    expect(claude?.available).toBe(false);
    expect(claude?.status).toBe('login-required');
  });
});

describe('providerMachineOf & mergedSettingsAgents (Settings → Models)', () => {
  const dev2 = machineView('m-dev2', 'dev-2', [
    agent('claude', 'login-required'),
    agent('codex', 'ready', [model('gpt-6.2-sol')]),
    agent('antigravity', 'ready', [model('gemini-neon')]),
  ]);
  const claudeVm = machineView('m-claude', 'claude-vm', [
    agent('claude', 'ready', [model('claude-opus-5-5'), model('claude-sonnet-5-5')]),
    agent('codex', 'missing'),
  ]);

  it('resolves Claude settings to claude-vm even when dev-2 is active', () => {
    const target = providerMachineOf('claude', 'm-dev2', [dev2, claudeVm]);
    expect(target.machine).toBe('m-claude');
    expect(target.name).toBe('claude-vm');
    expect(target.agent?.status).toBe('ready');
  });

  it('aggregates all ready providers across the user fleet in Settings → Models', () => {
    const agents = mergedSettingsAgents('m-dev2', [dev2, claudeVm]);
    expect(agents.find((a) => a.provider === 'claude')?.status).toBe('ready');
    expect(agents.find((a) => a.provider === 'codex')?.status).toBe('ready');
    expect(agents.find((a) => a.provider === 'antigravity')?.status).toBe('ready');
  });

  it('never resolves Claude settings to a colleague (mine: false) or unreachable machine', () => {
    const foreign = machineView('m-foreign', 'other', [agent('claude', 'ready')], { mine: false });
    const offline = machineView('m-off', 'off', [agent('claude', 'ready')], { reach: 'unreachable' });
    const target = providerMachineOf('claude', 'm-dev2', [dev2, foreign, offline]);
    expect(target.machine).toBe('m-dev2');
    expect(target.agent?.status).toBe('login-required');
  });
});

describe('Codex machine sign-in', () => {
  const other = machineView('other', 'Other', [agent('codex', 'ready')]);
  it('keeps the selected machine even when another account is ready', () => {
    const local = machineView('local', 'Local', [agent('codex', 'login-required')]);
    expect(codexMachineOf('local', [other, local])).toEqual({
      machine: 'local',
      name: 'Local',
      agent: local.machine.agents[0],
    });
  });
  it('never substitutes another account for an unavailable or foreign machine', () => {
    for (const opts of [{ mine: false }, { reach: 'unreachable' }, { runtime: 'outdated' }] as const) {
      expect(codexMachineOf('local', [other, machineView('local', 'Local', [], opts)])).toBeNull();
    }
    expect(codexMachineOf('local', [other])).toBeNull();
    expect(codexMachineOf('local', null)).toBeNull();
  });
});
