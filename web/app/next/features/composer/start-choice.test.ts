import { describe, expect, it } from 'vitest';
import type { IPickerAgent } from '@/next/features/composer/agents';
import { settingsChoice, startChoice } from '@/next/features/composer/start-choice';
import type { AgentModel } from '@/next/protocol/v2';

const model = (id: string): AgentModel => ({
  id,
  label: id,
  hint: '',
  efforts: ['low', 'medium', 'high'],
  defaultEffort: 'high',
});

const claude: IPickerAgent = {
  provider: 'claude',
  name: 'Claude Code',
  short: 'Claude',
  models: [model('fable'), model('opus'), model('sonnet')],
  canSwitch: true,
  available: true,
  status: 'ready',
};
const codex: IPickerAgent = { ...claude, provider: 'codex', models: [model('gpt-6')] };

const NONE = { claude: null, codex: null };

describe('startChoice', () => {
  it.each([
    ['codex', 'gpt-6.3-astra'],
    ['antigravity', 'gemini-4-neon'],
    ['antigravity', 'gemini-4-neon-medium'],
  ] as const)('starts %s on %s if offered', (provider, id) => {
    const agent = { ...codex, provider, models: [model('first'), model(id)] };
    expect(startChoice({ ready: [agent], picked: null, last: null, settings: NONE })).toMatchObject({
      model: id,
      effort: 'medium',
    });
  });
  it('keeps an explicit depth when the preferred model is unavailable', () => {
    expect(
      startChoice({
        ready: [codex],
        picked: null,
        last: null,
        settings: { codex: [{ key: 'effort', value: 'low' }] },
      }),
    ).toMatchObject({ model: 'gpt-6', effort: 'low' });
  });
  it('does not interpret a relay alias as a native model', () => {
    expect(
      settingsChoice(claude, [{ key: 'model', value: 'openrouter--vendor/claude-sonnet-5' }]),
    ).toBeNull();
  });
  it('keeps another vendor’s own model order and depth', () => {
    const vendor = { ...claude, profile: 'x-custom' };
    expect(startChoice({ ready: [vendor], picked: null, last: null, settings: NONE })).toMatchObject({
      model: 'fable',
      effort: 'high',
    });
  });
  it('keeps a valid choice after moving to a machine with a different catalog', () => {
    expect(
      startChoice({
        ready: [codex],
        picked: { provider: 'codex', model: 'gone', effort: 'high', ultracode: false },
        last: null,
        settings: NONE,
      }),
    ).toMatchObject({ model: 'gpt-6', effort: 'medium' });
  });

  it('restores a supported Codex model and Ultra even after CLI settings load', () => {
    const agent: IPickerAgent = {
      ...codex,
      models: [model('other'), { ...model('astra'), efforts: ['medium', 'ultra'], fast: true }],
    };
    const last = {
      provider: 'codex',
      model: 'astra',
      effort: 'ultra',
      fast: true,
      permission: 'ask',
      ultracode: false,
    } as const;
    const settings = {
      codex: [
        { key: 'model', value: 'other' },
        { key: 'effort', value: 'medium' },
      ],
    } as const;
    expect(startChoice({ ready: [agent], picked: null, last, settings })).toEqual(last);
  });

  it('starts on the settings default, not on the first model', () => {
    const settings = {
      ...NONE,
      claude: [
        { key: 'model', value: 'opus' },
        { key: 'effort', value: 'medium' },
      ] as const,
    };
    expect(startChoice({ ready: [claude], picked: null, last: null, settings })).toEqual({
      provider: 'claude',
      model: 'opus',
      effort: 'medium',
      ultracode: false,
    });
  });

  it('falls back to the last pick when the settings name no model', () => {
    const last = { provider: 'claude', model: 'sonnet', effort: 'low', ultracode: false } as const;
    expect(startChoice({ ready: [claude], picked: null, last, settings: NONE })).toEqual(last);
  });

  it('prefers Opus with medium effort when nothing else is known', () => {
    expect(startChoice({ ready: [claude], picked: null, last: null, settings: NONE })).toMatchObject({
      model: 'opus',
      effort: 'medium',
    });
  });

  it('keeps the pick made on the page', () => {
    const picked = { provider: 'codex', model: 'gpt-6', effort: null, ultracode: false } as const;
    const settings = { ...NONE, claude: [{ key: 'model', value: 'opus' }] as const };
    expect(startChoice({ ready: [claude, codex], picked, last: null, settings })).toEqual(picked);
  });

  it('gives a profile model its own depth when the previous model’s depth does not fit', () => {
    const kimi: IPickerAgent = {
      ...claude,
      profile: 'kimi-code',
      name: 'Kimi Code',
      models: [{ ...model('k3.1-pro'), efforts: ['low', 'high', 'max'], defaultEffort: 'high' }],
    };
    const picked = {
      provider: 'claude',
      profile: 'kimi-code',
      model: 'k3.1-pro',
      effort: 'medium',
      ultracode: false,
    } as const;
    expect(startChoice({ ready: [kimi], picked, last: null, settings: NONE })).toEqual({
      ...picked,
      effort: 'high',
    });
  });

  it('starts on the agent of the last pick', () => {
    const last = { provider: 'codex', model: 'gpt-6', effort: null, ultracode: false } as const;
    expect(startChoice({ ready: [claude, codex], picked: null, last, settings: NONE })?.provider).toBe(
      'codex',
    );
  });
});

describe('settingsChoice', () => {
  it('reads an alias with a context suffix and a full id', () => {
    expect(settingsChoice(claude, [{ key: 'model', value: 'opus[1m]' }])?.model).toBe('opus');
    expect(settingsChoice(claude, [{ key: 'model', value: 'claude-sonnet-5-5' }])?.model).toBe('sonnet');
  });

  it('gives the model its own depth when the settings depth does not fit', () => {
    expect(
      settingsChoice(claude, [
        { key: 'model', value: 'opus' },
        { key: 'effort', value: 'max' },
      ])?.effort,
    ).toBe('high');
  });
});

describe('ultracode of a new chat', () => {
  const ultra: IPickerAgent = { ...claude, models: [{ ...model('opus'), ultracode: true }, model('haiku')] };

  it('is on when the settings say so and the model runs it', () => {
    const on = [
      { key: 'model', value: 'opus' },
      { key: 'ultracode', value: true },
    ] as const;
    expect(settingsChoice(ultra, on)?.ultracode).toBe(true);
    expect(settingsChoice(ultra, [{ key: 'model', value: 'haiku' }, on[1]])?.ultracode).toBe(false);
    expect(settingsChoice(ultra, [on[0]])?.ultracode).toBe(false);
  });

  it('comes back with the last pick only on a model that runs it', () => {
    const last = { provider: 'claude', model: 'opus', effort: 'low', ultracode: true } as const;
    expect(startChoice({ ready: [ultra], picked: null, last, settings: NONE })?.ultracode).toBe(true);
    const haiku = { ...last, model: 'haiku' } as const;
    expect(startChoice({ ready: [ultra], picked: null, last: haiku, settings: NONE })?.ultracode).toBe(false);
  });

  it('starts a Codex chat on the main sign-in in place of the CLI itself, until another is picked', () => {
    const work: IPickerAgent = {
      ...codex,
      profile: 'cx-work',
      name: 'Рабочий',
      short: 'Рабочий',
      preferred: true,
    };
    const home: IPickerAgent = { ...codex, profile: 'cx-home', name: 'Личный', short: 'Личный' };
    const ready = [codex, work, home];
    const onCodex = { provider: 'codex' as const, model: 'gpt-6', effort: 'high' as const, ultracode: false };
    expect(startChoice({ ready, picked: null, last: onCodex, settings: NONE })?.profile).toBeUndefined();
    expect(startChoice({ ready, picked: null, last: null, settings: NONE })?.profile).toBe('cx-work');
    // Another sign-in picked last stays; a pick on this page is the person's word.
    expect(
      startChoice({ ready, picked: null, last: { ...onCodex, profile: 'cx-home' }, settings: NONE })?.profile,
    ).toBe('cx-home');
    expect(startChoice({ ready, picked: onCodex, last: null, settings: NONE })?.profile).toBeUndefined();
    // A main sign-in that cannot run is not stood in.
    const off = [codex, { ...work, available: false }];
    expect(startChoice({ ready: off, picked: null, last: onCodex, settings: NONE })?.profile).toBeUndefined();
  });
});
