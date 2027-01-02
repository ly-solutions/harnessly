// @vitest-environment jsdom
// A chat goes on with another agent in place, from the field's picker and from «Continue in another model», against a
// runtime that has the feature model-transfer and one that has not.
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { useRef } from 'react';
import ChatDock from '@/next/bindings/chat-dock';
import { useChatHandoff } from '@/next/bindings/chat-handoff';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { pinLocale } from '@/next/i18n';
import type { ConvId, Conversation, MachineAgent, MachineId, PendingModel } from '@/next/protocol/v2';
import { useConversation } from '@/next/stores/conversations';
import { requestContinue } from '@/next/stores/ui-requests';
import { PortalContext } from '@/next/ui/portal';

vi.mock('@/next/bindings/use-limits', () => ({ useAgentLimits: () => null, useMachineLimits: () => null }));
vi.mock('@/next/bindings/use-context-window', () => ({ useContextWindow: () => null }));
vi.mock('@/next/features/composer/provider-media', () => ({
  useProviderMedia: () => [],
  mediaBrief: () => '',
}));

const ID: ConvId = 'tab-k3Jx9QmZ';
const NOW = Date.parse('2026-10-22T12:00:00Z');
const model = (id: string, label: string, efforts: ('low' | 'medium' | 'high')[] = []) => ({
  id,
  label,
  hint: '',
  efforts,
  defaultEffort: efforts[0] ?? null,
});
const codex: MachineAgent = {
  provider: 'codex',
  version: null,
  status: 'ready',
  canSwitchModel: true,
  models: [model('gpt-6.3-astra', 'Astra', ['low', 'medium'])],
};
const antigravity: MachineAgent = {
  provider: 'antigravity',
  version: null,
  status: 'ready',
  canSwitchModel: true,
  models: [model('gemini-3.1-pro', 'Gemini 3.1 Pro')],
};
const LIMITED: Partial<Conversation> = {
  limited: { provider: 'claude', window: 'session', at: NOW, resetsAt: NOW + 3_600_000, continueAt: null },
};

const Chat = ({ machine }: { machine: MachineId }) => {
  const record = useConversation(ID);
  const handoff = useChatHandoff(machine, ID, record);
  return (
    <>
      <ChatDock conv={ID} machine={machine} handoff={handoff.handoff} />
      {handoff.sheets}
      {handoff.onForkTurn && <span>can fork</span>}
    </>
  );
};
const Page = ({ machine }: { machine: MachineId }) => {
  const root = useRef<HTMLDivElement>(null);
  return (
    <PortalContext.Provider value={root}>
      <div className="hx-root" ref={root} />
      <Chat machine={machine} />
    </PortalContext.Provider>
  );
};

const start = async (over: Partial<Conversation> = {}, features = ['model-switch', 'model-transfer']) => {
  const rt = new FakeRuntime();
  rt.machine = {
    ...rt.machine,
    agents: [...rt.machine.agents.filter((a) => a.provider === 'claude'), codex, antigravity],
  };
  rt.welcome = {
    ...rt.welcome,
    machine: rt.machine,
    features: ['handoff', 'fork', ...features] as typeof rt.welcome.features,
  };
  rt.conversations = rt.conversations.map((c) => (c.id === ID ? { ...c, ...over } : c));
  await bootFake({ rt });
  render(<Page machine={rt.machineId} />);
  await act(settle);
  const sent = (op: string) => rt.commands.filter((c) => c.op === op).map((c) => c.body);
  const pending = async (p: PendingModel | undefined, patch: Partial<Conversation> = {}) => {
    const conv = rt.conversations.find((c) => c.id === ID)!;
    await act(async () => {
      rt.emit('convs', {
        type: 'conversation_upsert',
        conv: { ...conv, ...patch, pendingModel: p, rev: conv.rev + 1 },
      });
      await settle();
    });
  };
  return { rt, sent, pending };
};
const press = async (name: string | RegExp, role = 'button') =>
  act(async () => {
    screen.getByRole(role, { name }).click();
    await settle();
  });
const choose = (name: RegExp) => {
  fireEvent.click(document.querySelector('.hx-model')!);
  fireEvent.click(document.querySelector('.hx-picker__center')!);
  fireEvent.click(screen.getByRole('option', { name }));
};
const checked = (name: RegExp | string) =>
  screen.getByRole('radio', { name }).getAttribute('aria-checked') === 'true';
const MOVE: PendingModel = {
  provider: 'codex',
  id: 'gpt-6.3-astra',
  effort: 'low',
  since: NOW,
  applying: false,
  phase: 'waiting',
  wait: 'turn',
  carry: 'link',
};

beforeAll(() => {
  pinLocale('en');
  // The field measures itself where a hint stands in it; jsdom has no layout.
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
});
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

describe('how the next agent learns the conversation', () => {
  it('is the full context by default, and the link when the person says so', async () => {
    const { sent } = await start();
    choose(/Astra/);
    expect(checked(/Full context/)).toBe(true);
    await press(/Link to the chat/, 'radio');
    await press('Continue in this chat');
    expect(sent('model')).toEqual([
      expect.objectContaining({ id: ID, provider: 'codex', model: 'gpt-6.3-astra', carry: 'link' }),
    ]);
  });

  it('is the link once the limit is used up', async () => {
    const { sent } = await start(LIMITED);
    choose(/Astra/);
    expect(checked(/Link to the chat/)).toBe(true);
    await press('Continue in this chat');
    expect(sent('model')).toEqual([expect.objectContaining({ carry: 'link' })]);
  });

  it('is still the full context if the person wants it with the limit used up, with no warning', async () => {
    const { sent } = await start(LIMITED);
    choose(/Astra/);
    await press(/Full context/, 'radio');
    expect(screen.queryByRole('alert')).toBeNull();
    expect(document.body.textContent).not.toMatch(/cost|expensive|tokens/i);
    await press('Continue in this chat');
    expect(sent('model')).toEqual([expect.objectContaining({ carry: 'history' })]);
  });

  it('is the link for a new chat too when the limit is used up, and a summary cannot be asked for', async () => {
    const { sent } = await start(LIMITED);
    choose(/Astra/);
    await press('Continue in a new chat');
    expect((screen.getByRole('radio', { name: /Summary/ }) as HTMLButtonElement).disabled).toBe(true);
    expect(checked(/Link to the chat/)).toBe(true);
    await press('Open new chat');
    expect(sent('conversation.handoff')).toEqual([
      expect.objectContaining({ mode: 'link', provider: 'codex' }),
    ]);
    expect(sent('model')).toHaveLength(0);
  });

  it('is not asked about on a runtime that cannot be told', async () => {
    const { sent } = await start(LIMITED, ['model-switch']);
    choose(/Astra/);
    expect(screen.queryByRole('radio')).toBeNull();
    await press('Continue in this chat');
    expect(sent('model')).toHaveLength(1);
    expect(sent('model')[0]).not.toHaveProperty('carry');
  });
});

describe('whom a chat can go on with', () => {
  it('goes to Antigravity and back from it', async () => {
    const { sent } = await start();
    choose(/Gemini 3.1 Pro/);
    await press('Continue in this chat');
    expect(sent('model')).toEqual([
      expect.objectContaining({ provider: 'antigravity', model: 'gemini-3.1-pro', carry: 'history' }),
    ]);
    cleanup();
    hub.stop();
    const back = await start({ provider: 'antigravity', model: { id: 'gemini-3.1-pro', effort: null } });
    expect(screen.getByText('can fork')).toBeTruthy();
    choose(/Astra/);
    await press('Continue in this chat');
    expect(back.sent('model')).toEqual([expect.objectContaining({ provider: 'codex', carry: 'history' })]);
  });

  it('leaves Antigravity to a new chat on a runtime without the feature', async () => {
    await start({}, ['model-switch']);
    choose(/Gemini 3.1 Pro/);
    expect(screen.queryByRole('button', { name: 'Continue in this chat' })).toBeNull();
    cleanup();
    hub.stop();
    await start({ provider: 'antigravity', model: { id: 'gemini-3.1-pro', effort: null } }, ['model-switch']);
    expect(screen.queryByText('can fork')).toBeNull();
    choose(/Astra/);
    expect(screen.queryByRole('button', { name: 'Continue in this chat' })).toBeNull();
  });
});

describe('a change that waits', () => {
  it.each([
    ['turn', 'Model will change to Codex · Astra · Low after the turn'],
    ['question', 'Model will change to Codex · Astra · Low once you answer the question'],
    ['permission', 'Model will change to Codex · Astra · Low once you decide on the agent’s request'],
    ['background', 'Model will change to Codex · Astra · Low when the background work ends'],
  ] as const)('says that it waits for %s, and is done now or called off', async (wait, words) => {
    const { sent, pending } = await start();
    const own = { ...(await import('@/next/stores/conversations')).conversationsStore.get(ID)!.model! };
    await pending({ ...MOVE, wait });
    const line = within(screen.getByText(words).closest('.hx-dockstat') as HTMLElement);
    await act(async () => {
      line.getByRole('button', { name: 'Now' }).click();
      await settle();
    });
    expect(sent('model').at(-1)).toMatchObject({
      provider: 'codex',
      model: 'gpt-6.3-astra',
      effort: 'low',
      carry: 'link',
      now: true,
    });
    await act(async () => {
      line.getByRole('button', { name: 'Cancel' }).click();
      await settle();
    });
    expect(sent('model').at(-1)).toMatchObject({ provider: 'claude', model: own.id, effort: own.effort });
    expect(sent('model').at(-1)).not.toHaveProperty('now');
    expect(sent('model').at(-1)).not.toHaveProperty('carry');
  });

  it('offers nothing to hurry while the agent only starts, and nothing at all once the old one is being stopped', async () => {
    const { pending } = await start();
    await pending({ ...MOVE, wait: 'agent' });
    expect(screen.queryByRole('button', { name: 'Now' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy();
    await pending({ ...MOVE, wait: undefined, phase: 'closing' });
    expect(screen.getByText('Stopping the previous agent, then Codex · Astra · Low')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull();
    await pending({ ...MOVE, wait: undefined, phase: 'starting', applying: true }, { provider: 'codex' });
    expect(screen.getByText('Starting Codex · Astra · Low')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull();
  });

  it('can be changed for another agent while it waits', async () => {
    const { sent, pending } = await start();
    await pending(MOVE);
    choose(/Gemini 3.1 Pro/);
    await press('Continue in this chat');
    expect(sent('model').at(-1)).toMatchObject({ provider: 'antigravity', carry: 'history' });
  });

  it('keeps the takeover message out of the person’s queue', async () => {
    const { rt } = await start();
    await act(async () => {
      hub.openConversation(rt.machineId, ID);
      await settle();
    });
    const message = (clientId: string, text: string) => ({
      clientId,
      conversationId: ID,
      kind: 'prompt' as const,
      text,
      attachments: [],
      mode: 'queue' as const,
      createdAt: NOW,
      attempts: 0,
      state: { k: 'queued' as const, position: 1, reason: 'agent-busy' as const, wait: null },
      rev: 1,
    });
    await act(async () => {
      for (const m of [message('takeover-1', '<handoff secret>'), message('mine-1', 'my next words')])
        rt.emit(`conv:${ID}`, { type: 'message_upsert', message: m });
      await settle();
    });
    expect(screen.getByText('my next words')).toBeTruthy();
    expect(screen.queryByText(/handoff secret/)).toBeNull();
  });
});

describe('«Continue in another model»', () => {
  const open = async (name: string) => {
    await act(async () => {
      requestContinue(ID);
      await settle();
    });
    await act(async () => {
      screen.getByRole('button', { name }).click();
      await vi.advanceTimersByTimeAsync(400);
    });
  };

  it('goes on in this chat by the link when the limit is used up', async () => {
    const { sent } = await start(LIMITED);
    await open('Astra');
    expect(checked('In this chat')).toBe(true);
    expect(checked('Link to the chat')).toBe(true);
    expect(screen.getByRole('radio', { name: 'Full context' })).toBeTruthy();
    await press('Continue');
    expect(sent('model')).toEqual([expect.objectContaining({ provider: 'codex', carry: 'link' })]);
    expect(sent('conversation.handoff')).toHaveLength(0);
  });

  it('opens a new chat by the link, without the agent’s note, when the limit is used up', async () => {
    const { sent } = await start(LIMITED);
    await open('Astra');
    await press('In a new chat', 'radio');
    expect(checked('Link to the chat')).toBe(true);
    expect(screen.queryByRole('radio', { name: 'Agent’s note' })).toBeNull();
    await press('Continue');
    expect(sent('conversation.handoff')).toEqual([
      expect.objectContaining({ mode: 'link', provider: 'codex' }),
    ]);
  });

  it('offers only a new chat for an agent that cannot take this one over', async () => {
    await start({}, []);
    await open('Astra');
    expect(screen.queryByRole('radio', { name: 'In this chat' })).toBeNull();
    expect(screen.getByRole('radio', { name: 'Link to the chat' })).toBeTruthy();
  });
});
