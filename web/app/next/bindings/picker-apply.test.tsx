// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import ChatDock from '@/next/bindings/chat-dock';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { pickerAgents } from '@/next/features/composer/agents';
import { t } from '@/next/i18n';
import type { MachineAgent } from '@/next/protocol/v2';
import { conversationsStore } from '@/next/stores/conversations';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));
vi.mock('@/next/features/composer/provider-media', () => ({
  useProviderMedia: () => [],
  mediaBrief: () => '',
}));

const id = 'tab-k3Jx9QmZ';
const codex: MachineAgent = {
  provider: 'codex',
  version: null,
  status: 'ready',
  canSwitchModel: true,
  models: [
    { id: 'gpt-6.3-astra', label: 'Astra', hint: '', efforts: ['low', 'medium'], defaultEffort: 'medium' },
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
const button = (name: string) => screen.getByRole('button', { name });
const choose = (name: RegExp) => {
  fireEvent.click(document.querySelector('.hx-model')!);
  fireEvent.click(document.querySelector('.hx-picker__center')!);
  fireEvent.click(screen.getByRole('option', { name }));
};
const confirm = async () =>
  act(async () => {
    button('Continue in this chat').click();
    await settle();
  });
const start = async (feature = true, sameProvider = false) => {
  const rt = new FakeRuntime();
  rt.machine = {
    ...rt.machine,
    agents: [...rt.machine.agents.filter((a) => a.provider === 'claude'), codex],
  };
  rt.welcome = {
    ...rt.welcome,
    machine: rt.machine,
    features: feature ? ['model-switch', 'handoff'] : ['handoff'],
  };
  if (sameProvider)
    rt.conversations = rt.conversations.map((c) =>
      c.id === id
        ? { ...c, provider: 'codex', model: { id: 'gpt-6.3-astra', effort: 'medium', permission: 'ask' } }
        : c,
    );
  await bootFake({ rt });
  const handoff = {
    agents: pickerAgents([codex]),
    onPick: vi.fn(),
    onQuickHandoff: vi.fn().mockResolvedValue(undefined),
  };
  render(<ChatDock conv={id} machine={rt.machineId} handoff={handoff} />);
  const changes = () =>
    rt.commands.filter((c) =>
      ['model', 'conversation.handoff', 'conversation.create', 'send'].includes(c.op),
    );
  return { rt, handoff, changes };
};

beforeEach(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
  useFakeTime();
});
afterEach(() => {
  cleanup();
  hub.stop();
  vi.useRealTimers();
});

it('waits for consent, sends only the model request for the original chat and waits for confirmation', async () => {
  const { rt, changes, handoff } = await start();
  const input = screen.getByRole('textbox', { name: t('next.composer.label') }) as HTMLTextAreaElement;
  fireEvent.change(input, { target: { value: 'my draft' } });
  choose(/Astra/);
  expect(screen.getByText(/will have access to this chat/).textContent).toContain('Main account');
  const depth = screen.getByRole('combobox') as HTMLSelectElement;
  expect(depth.value).toBe('medium');
  fireEvent.change(depth, { target: { value: 'low' } });
  expect(changes()).toHaveLength(0);
  await confirm();
  expect(changes()).toHaveLength(1);
  expect(changes()[0]).toEqual({
    op: 'model',
    body: { id, opId: expect.any(String), provider: 'codex', model: 'gpt-6.3-astra', effort: 'low' },
  });
  expect(handoff.onQuickHandoff).not.toHaveBeenCalled();
  expect(document.querySelector('.hx-model__name')?.textContent).toBe('Opus 5.5');
  expect(input.value).toBe('my draft');
  expect(input.isConnected).toBe(true);
  expect(conversationsStore.get(id)?.provider).toBe('claude');
  expect(rt.commands.some((c) => c.op === 'send')).toBe(false);
});

it('keeps the original account on refusal of a same-provider profile switch', async () => {
  const { rt, changes, handoff } = await start(true, true);
  rt.handlers.set('model', () => ({ r: 'refused', code: 'conflict' }));
  choose(/Grok Build/);
  expect(screen.getByText(/will have access to this chat/).textContent).toContain('xai');
  expect(screen.queryByRole('combobox')).toBeNull();
  await confirm();
  expect(changes()).toHaveLength(1);
  expect(changes()[0].body).toEqual({
    id,
    opId: expect.any(String),
    provider: 'codex',
    profile: 'xai',
    model: 'grok-build-0.1',
    effort: null,
  });
  expect(screen.getByText('the agent kept the one it had')).toBeTruthy();
  expect(handoff.onQuickHandoff).not.toHaveBeenCalled();
  expect(handoff.onPick).not.toHaveBeenCalled();
  expect(document.querySelector('.hx-model__name')?.textContent).toBe('Astra');
});

it('cancels without sending a command', async () => {
  const { changes, handoff } = await start();
  choose(/Astra/);
  fireEvent.click(button('Cancel'));
  expect(changes()).toHaveLength(0);
  expect(handoff.onQuickHandoff).not.toHaveBeenCalled();
});

it.each([true, false])('keeps explicit handoff with feature %s', async (feature) => {
  const { changes, handoff } = await start(feature);
  choose(/Astra/);
  if (feature) fireEvent.click(button('Continue in a new chat'));
  expect(screen.queryByText('Continue in this chat')).toBeNull();
  expect(handoff.onQuickHandoff).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('radio', { name: /Link to the chat/ }));
  await act(async () => {
    button('Open new chat').click();
    await settle();
  });
  expect(handoff.onQuickHandoff).toHaveBeenCalledWith(
    expect.objectContaining({ provider: 'codex' }),
    expect.objectContaining({ id: 'gpt-6.3-astra' }),
    'link',
  );
  expect(changes()).toHaveLength(0);
});
