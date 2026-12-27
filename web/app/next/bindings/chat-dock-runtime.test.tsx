// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import ChatDock from '@/next/bindings/chat-dock';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { t } from '@/next/i18n';
import type { Conversation, MachineAgent, PendingModel } from '@/next/protocol/v2';
import { conversationsStore } from '@/next/stores/conversations';
import { pickerAgentOf, withModel, firstChoice } from '@/next/features/composer/agents';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));

const codex: MachineAgent = {
  provider: 'codex',
  version: null,
  status: 'ready',
  canSwitchModel: true,
  models: [
    { id: 'gpt-6.3-astra', label: 'Astra', hint: '', efforts: ['medium', 'high'], defaultEffort: 'medium' },
  ],
  profiles: [
    {
      id: 'xai',
      label: 'Grok',
      vendor: 'grok',
      configured: true,
      models: [{ id: 'grok-build-0.1', label: 'Grok Build', hint: '', efforts: [], defaultEffort: null }],
    },
  ],
};
const id = 'tab-k3Jx9QmZ';
const pill = () => document.querySelector('.hx-model__name')?.textContent;
const effort = () => document.querySelector('.hx-model__effort')?.textContent;
const status = () => document.querySelector('.hx-dockstat')?.textContent;
const field = () => screen.getByRole('textbox', { name: t('next.composer.label') }) as HTMLTextAreaElement;
const request: PendingModel = {
  provider: 'codex',
  profile: 'xai',
  id: 'grok-build-0.1',
  effort: null,
  since: 20,
  applying: false,
};
let rt: FakeRuntime;
let base: Conversation;
let rev = 5000;
const put = async (change: Partial<Conversation>) =>
  act(async () => {
    rt.emit('convs', { type: 'conversation_upsert', conv: { ...base, ...change, rev: ++rev } });
    await settle();
  });

beforeEach(async () => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  useFakeTime();
  rt = new FakeRuntime();
  rt.machine = {
    ...rt.machine,
    agents: [
      ...(rt.machine.agents ?? []).filter((a) => a.provider !== 'codex' && a.provider !== 'antigravity'),
      codex,
      {
        provider: 'antigravity',
        version: null,
        status: 'ready',
        canSwitchModel: false,
        models: [
          {
            id: 'gemini-4-neon',
            label: 'Gemini Neon',
            hint: '',
            efforts: [],
            defaultEffort: null,
            fast: true,
          },
        ],
      },
    ],
  };
  rt.welcome = { ...rt.welcome, machine: rt.machine };
  await bootFake({ rt });
  base = rt.conversations.find((c) => c.id === id)!;
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.useRealTimers();
});

describe('runtime changes on the conversation stream', () => {
  it('keeps the active model until confirmed, including a profile change back to native, without replacing the field', async () => {
    render(<ChatDock conv={id} machine={rt.machineId} />);
    const input = field();
    fireEvent.change(input, { target: { value: 'keep this draft' } });
    const old = pill();
    expect(old).toBe('Opus 5.5');
    await put({ pendingModel: request });
    expect(status()).toContain('Grok Build');
    expect(status()).toContain('Codex');
    expect(pill()).toBe(old);
    await put({ pendingModel: { ...request, applying: true } });
    expect(status()).toContain('Applying');
    expect(pill()).toBe(old);
    const model = { id: request.id, effort: null, profile: 'xai' };
    await put({
      provider: 'codex',
      model,
      modelLog: [{ at: 21, from: base.model, to: model, toProvider: 'codex' }],
    });
    expect(pill()).toBe('Grok Build · Grok');
    expect(effort()).toBeUndefined();
    await put({
      provider: 'codex',
      model,
      pendingModel: { provider: 'codex', id: 'gpt-6.3-astra', effort: 'medium', since: 22, applying: false },
    });
    expect(status()).toContain('Astra');
    expect(status()).not.toContain('Grok');
    expect(pill()).toBe('Grok Build · Grok');
    await put({ provider: 'codex', model: { id: 'gpt-6.3-astra', effort: 'medium' } });
    expect(pill()).toBe('Astra');
    expect(effort()).toBe('Medium');
    await put({ provider: 'codex', model: { id: 'gpt-6.3-astra', effort: 'high' } });
    expect(effort()).toBe('High');
    await put({ provider: 'codex', model: { id: 'gpt-6.3-astra', effort: 'persistent' } });
    expect(effort()).toBeUndefined();
    expect(field()).toBe(input);
    expect(input.value).toBe('keep this draft');
    expect(conversationsStore.get(id)?.model?.profile).toBeUndefined();
    expect(
      rt.commands.some((c) =>
        ['conversation.create', 'conversation.handoff', 'send', 'model'].includes(c.op),
      ),
    ).toBe(false);
  });

  it('shows refusal without a completed step and leaves the current effort intact', async () => {
    render(<ChatDock conv={id} machine={rt.machineId} />);
    const old = effort();
    await put({ pendingModel: { id: base.model!.id, effort: 'low', since: 10, applying: false } });
    expect(status()).toContain('Low');
    expect(effort()).toBe(old);
    await put({ pendingModel: { ...request, applying: true } });
    await put({
      modelLog: [
        {
          at: 23,
          from: base.model,
          to: { id: request.id, effort: null, profile: 'xai' },
          toProvider: 'codex',
          refused: 'conflict',
        },
      ],
    });
    expect(status()).toContain('did not change');
    expect(status()).toContain('Grok Build');
    expect(document.querySelector('.hx-dockstat__step[data-state="done"]')).toBeNull();
    expect(pill()).toBe('Opus 5.5');
  });

  it('keeps a missing profile visible without falling back to another catalogue', async () => {
    render(<ChatDock conv={id} machine={rt.machineId} />);
    await put({ provider: 'codex', model: { id: 'gpt-6.3-astra', profile: 'missing', effort: null } });
    expect(pill()).toBe('gpt-6.3-astra · missing');
    expect(effort()).toBeUndefined();
  });

  it('uses the Antigravity catalogue without inheriting Codex speed or unsupported effort', async () => {
    render(<ChatDock conv={id} machine={rt.machineId} />);
    await put({ provider: 'antigravity', model: { id: 'gemini-4-neon', effort: 'high', fast: true } });
    expect(pill()).toBe('Gemini Neon');
    expect(effort()).toBeUndefined();
    expect(document.querySelector('.hx-model__fast')).toBeNull();
    expect(document.querySelector('.hx-model .hx-agent')?.getAttribute('data-agent')).toBe('antigravity');
  });

  it('does not borrow another provider’s profile or send a level missing from the target', () => {
    expect(pickerAgentOf([codex], 'claude', 'xai')).toBeNull();
    const target = pickerAgentOf([codex], 'codex', 'xai')!;
    const choice = firstChoice(pickerAgentOf([codex], 'codex')!);
    expect(
      withModel({ ...choice, effort: 'high' }, target, { ...target.models[0], defaultEffort: 'high' }).effort,
    ).toBeNull();
  });
});
