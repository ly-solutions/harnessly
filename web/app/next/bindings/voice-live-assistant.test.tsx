// @vitest-environment jsdom
// The assistant's voice: what it hears goes to the chat in focus, or a new chat when nothing is in focus,
// and never «into this chat»; every action on a chat is an event of its talk with the prompt folded in its detail;
// «focus» and «stop_chat» of the router; typed text with and without a call.
import { act, cleanup, render, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { IVoiceLiveControls } from '@/next/features/voice-live/voice-live';
import type { IVoiceTask } from '@/next/features/voice-live/use-voice-call';
import type { IRoutePlan } from '@/next/bindings/voice-router';
import type { Conversation, ConvId, MachineId } from '@/next/protocol/v2';

vi.mock('@/next/i18n', () => ({
  t: (key: string, vars?: { title?: string }) => (vars?.title === undefined ? key : `${key}:${vars.title}`),
}));

interface IVoiceProps {
  onTask?: (task: IVoiceTask, controls: IVoiceLiveControls) => void;
  onBegin?: () => void;
  mode?: string;
  conv?: string;
  controlsRef?: { current: IVoiceLiveControls | null };
  startRef?: { current: (() => void) | null };
}
const voice = vi.hoisted(() => ({ props: null as null | IVoiceProps, started: 0 }));
vi.mock('@/next/features/voice-live/voice-live', () => ({
  default: (p: IVoiceProps) => {
    voice.props = p;
    if (p.startRef) p.startRef.current = () => (voice.started += 1);
    return null;
  },
}));

const s = vi.hoisted(() => ({
  talk: {
    rev: 1,
    focus: null as string | null,
    chats: [] as { conv: string; title: string; since: number }[],
  },
  lines: [] as { role: string; text: string; kind?: string; chat?: string; detail?: string }[],
  handler: null as null | ((text: string) => void | Promise<void>),
  live: [] as boolean[],
}));
vi.mock('@/next/features/assistant/store', () => ({
  useAssistantTalk: () => ({ ...s.talk, lines: [], loaded: true, complete: true }),
  appendToTalk: (_m: unknown, lines: typeof s.lines) => {
    s.lines.push(...lines);
    return Promise.resolve();
  },
  setAssistantLive: (on: boolean) => s.live.push(on),
  setLiveLine: () => undefined,
  setAssistantTextHandler: (fn: typeof s.handler) => {
    s.handler = fn;
    return () => (s.handler = null);
  },
}));

const api = vi.hoisted(() => ({
  setFocus: vi.fn((_m: unknown, conv: string | null) => {
    s.talk.focus = conv;
    return Promise.resolve({ rev: 2 });
  }),
  followChat: vi.fn(() => Promise.resolve({ rev: 2 })),
}));
vi.mock('@/next/features/assistant/api', async (orig) => ({
  ...(await orig<typeof import('@/next/features/assistant/api')>()),
  setFocus: api.setFocus,
  followChat: api.followChat,
}));

const cmd = vi.hoisted(() => ({
  sendMessage: vi.fn(),
  interrupt: vi.fn(() => ({ done: Promise.resolve({ k: 'done' }) })),
  createConversation: vi.fn(() => ({
    firstClientId: null,
    conversation: Promise.resolve('new1'),
    done: Promise.resolve({ k: 'done' }),
  })),
}));
vi.mock('@/next/commands', async (orig) => ({
  ...(await orig<typeof import('@/next/commands')>()),
  sendMessage: cmd.sendMessage,
  interrupt: cmd.interrupt,
  createConversation: cmd.createConversation,
}));

const router = vi.hoisted(() => ({
  plan: null as null | IRoutePlan,
  bodies: [] as Record<string, unknown>[],
}));
vi.mock('@/next/bindings/voice-router', async (orig) => ({
  ...(await orig<typeof import('@/next/bindings/voice-router')>()),
  routeVoice: (_m: unknown, body: Record<string, unknown>) => {
    router.bodies.push(body);
    return router.plan ? Promise.resolve(router.plan) : Promise.reject(new Error('offline'));
  },
}));
vi.mock('@/next/core/realtime/hub', () => ({ hub: { openConversation: () => () => undefined } }));
const nav = vi.hoisted(() => ({ goTo: vi.fn() }));
vi.mock('@/next/routes/routes', async (orig) => ({
  ...(await orig<typeof import('@/next/routes/routes')>()),
  goTo: nav.goTo,
}));

import Router from '@/platform/router';
import { linkControl } from './desktop-commands';
import VoiceLiveAssistant, { eventLine } from '@/next/bindings/voice-live-assistant';
import { conversationsStore } from '@/next/stores/conversations';
import { askAssistant, useAssistantAsk } from '@/next/features/voice-live/assistant-call';
import { ASSISTANT_CONV } from '@/next/features/assistant/api';
import { setVoiceField, type IVoiceField } from '@/next/features/voice-live/field';

vi.mock('./voice-live-agent', () => ({ default: () => null }));
vi.mock('./voice-live-gpt', () => ({ default: () => null }));
vi.mock('@/next/features/voice-live/assistant-setting', () => ({ useVoiceAssistant: () => true }));

const M = 'm1' as MachineId;
const conv = (id: string, title: string) =>
  ({
    id,
    machineId: M,
    title,
    cwd: '/w',
    test: false,
    pinned: false,
    lastActivityAt: 1,
    lastTurn: null,
    state: { k: 'idle' },
  }) as unknown as Conversation;

const said: string[] = [];
const controls: IVoiceLiveControls = {
  say: (text) => {
    said.push(text);
    return Promise.resolve(true);
  },
  note: () => undefined,
};
const plan = (actions: IRoutePlan['actions'], say = 'Готово.'): IRoutePlan => ({ say, actions, ms: 1 });

const mount = async () => {
  render(<VoiceLiveAssistant machine={M} />);
  await act(async () => {});
};
const hear = async (text: string) => {
  await act(async () => voice.props?.onTask?.({ id: 't1', text }, controls));
  await act(async () => {});
};
const events = () => s.lines.filter((l) => l.role === 'event');

beforeEach(() => {
  s.talk = { rev: 1, focus: null, chats: [] };
  s.lines = [];
  s.handler = null;
  router.plan = null;
  router.bodies = [];
  said.length = 0;
  voice.started = 0;
  for (const f of [
    api.setFocus,
    api.followChat,
    cmd.sendMessage,
    cmd.interrupt,
    cmd.createConversation,
    nav.goTo,
  ])
    f.mockClear();
  act(() => {
    conversationsStore.set('c1' as ConvId, conv('c1', 'Лендинг'));
    conversationsStore.set('c2' as ConvId, conv('c2', 'Отчёт'));
  });
});
afterEach(cleanup);

describe('the assistant voice: where work goes', () => {
  it('is the voice of mode «assistant» under the assistant talk', async () => {
    await mount();
    expect(voice.props?.mode).toBe('assistant');
    expect(voice.props?.conv).toBe('assistant:');
  });

  it('sends the router «agent» to the chat in focus, with mode and focus in the request', async () => {
    s.talk.focus = 'c1';
    router.plan = plan([{ do: 'agent', text: 'PROMPT: сверстай шапку' }]);
    await mount();
    await hear('сверстай шапку');
    expect(router.bodies[0]).toMatchObject({ mode: 'assistant', focus: 'c1' });
    expect(cmd.sendMessage).toHaveBeenCalledTimes(1);
    expect(cmd.sendMessage.mock.calls[0][1]).toMatchObject({
      conversationId: 'c1',
      text: 'PROMPT: сверстай шапку',
    });
    expect(cmd.createConversation).not.toHaveBeenCalled();
    expect(nav.goTo).not.toHaveBeenCalled();
  });

  it('carries the existing desktop only to the same visible, focused chat on an agent task', async () => {
    s.talk.focus = 'c1';
    await Router.push('/c/c1');
    linkControl({ chat: 'c1', machine: M, device: 'dv_123456' });
    try {
      await mount();
      router.plan = plan([{ do: 'agent', text: 'PROMPT' }]);
      await hear('Собери отчёт');
      expect(cmd.sendMessage.mock.calls[0][1].desktop).toEqual({ device: 'dv_123456', computer: true });
      router.plan = plan([{ do: 'send', chat: 'c2', text: 'PROMPT' }]);
      await hear('Передай сообщение');
      expect(cmd.sendMessage.mock.calls[1][1]).not.toHaveProperty('desktop');
      router.plan = plan([{ do: 'agent', text: 'PROMPT' }]);
      await Router.push('/c/c2');
      await hear('Проверь результат');
      expect(cmd.sendMessage.mock.calls[2][1]).not.toHaveProperty('desktop');
    } finally {
      linkControl(null);
      await Router.push('/');
    }
  });

  it('makes a new chat for «agent» when nothing is in focus, without leaving the screen', async () => {
    router.plan = plan([{ do: 'agent', text: 'PROMPT: собери отчёт' }]);
    await mount();
    await hear('собери отчёт');
    expect(cmd.sendMessage).not.toHaveBeenCalled();
    expect(cmd.createConversation).toHaveBeenCalledTimes(1);
    expect(nav.goTo).not.toHaveBeenCalled();
    expect(events()).toEqual([
      expect.objectContaining({ kind: 'created', chat: 'new1', detail: 'PROMPT: собери отчёт' }),
    ]);
    // The new chat is under control and in focus: what follows goes there.
    expect(api.followChat).toHaveBeenCalledWith(M, 'new1', expect.any(String));
    expect(api.setFocus).toHaveBeenCalledWith(M, 'new1');
  });

  it('sends nothing to any chat when the router is not there, and says so', async () => {
    s.talk.focus = 'c2';
    await mount();
    await hear('что там с выводами?');
    expect(cmd.sendMessage).not.toHaveBeenCalled();
    expect(cmd.createConversation).not.toHaveBeenCalled();
    expect(said.some((l) => l.includes('nothing was sent to any chat'))).toBe(true);
  });

  it('answers a question itself and notes the chats it read', async () => {
    s.talk.focus = 'c1';
    router.plan = { ...plan([], 'В лендинге собрана шапка, ждёт цвета.'), read: ['c1'] };
    await mount();
    await hear('что там в лендинге?');
    expect(cmd.sendMessage).not.toHaveBeenCalled();
    expect(events()).toEqual([expect.objectContaining({ kind: 'note', chat: 'c1' })]);
    expect(said.some((l) => l.includes('ждёт цвета'))).toBe(true);
  });

  it('writes an action as an event: the prompt is its detail, never a line of the talk', async () => {
    s.talk.focus = 'c1';
    router.plan = plan([{ do: 'agent', text: 'SECRET PROMPT' }], 'Передал в лендинг.');
    await mount();
    await hear('сделай');
    expect(events()).toEqual([
      {
        role: 'event',
        kind: 'sent',
        chat: 'c1',
        text: 'next.voice.assistant.event.sent:Лендинг',
        detail: 'SECRET PROMPT',
      },
    ]);
    const spoken = s.lines.filter((l) => l.role !== 'event');
    expect(spoken.some((l) => l.text.includes('SECRET PROMPT'))).toBe(false);
    expect(eventLine({ kind: 'done', chat: 'c1' as ConvId, title: 'X', detail: '  ' })).not.toHaveProperty(
      'detail',
    );
  });
});

describe('the assistant voice: focus and stop_chat', () => {
  it('«focus» puts the chat in focus and writes it', async () => {
    router.plan = plan([{ do: 'focus', chat: 'c2' }], 'Переключился.');
    await mount();
    await hear('переключись');
    expect(api.setFocus).toHaveBeenCalledWith(M, 'c2');
    expect(nav.goTo).not.toHaveBeenCalled();
    expect(events()).toEqual([expect.objectContaining({ kind: 'focused', chat: 'c2' })]);
    expect(api.followChat).toHaveBeenCalledWith(M, 'c2', 'Отчёт');
  });

  it('«stop_chat» interrupts the chat and writes it', async () => {
    router.plan = plan([{ do: 'stop_chat', chat: 'c1' }], 'Остановил.');
    await mount();
    await hear('стоп лендинг');
    expect(cmd.interrupt).toHaveBeenCalledWith(M, 'c1');
    expect(events()).toEqual([expect.objectContaining({ kind: 'stopped', chat: 'c1' })]);
  });
});

describe('the assistant voice: typed text', () => {
  it('with no call: a task through the router, its line written as the assistant', async () => {
    s.talk.focus = 'c1';
    router.plan = plan([{ do: 'send', chat: 'c2', text: 'PROMPT' }], 'Отправил в отчёт.');
    await mount();
    await act(async () => s.handler?.('скажи отчёту'));
    expect(s.lines[0]).toEqual({ role: 'user', text: 'скажи отчёту' });
    expect(cmd.sendMessage.mock.calls[0][1]).toMatchObject({ conversationId: 'c2', text: 'PROMPT' });
    expect(s.lines.at(-1)).toEqual({ role: 'assistant', text: 'Отправил в отчёт.' });
  });

  it("during a call: the person's words in the call", async () => {
    await mount();
    const typed: string[] = [];
    if (voice.props?.controlsRef)
      voice.props.controlsRef.current = { ...controls, type: (x) => typed.push(x) };
    await act(async () => s.handler?.('привет'));
    expect(typed).toEqual(['привет']);
    expect(router.bodies).toEqual([]);
  });

  it("an agent chat's ask puts that chat in focus and starts the talk", async () => {
    render(<VoiceLiveAssistant machine={M} ask={{ machine: M, focus: 'c2' as ConvId, at: 1 }} />);
    await act(async () => {});
    expect(api.setFocus).toHaveBeenCalledWith(M, 'c2');
    expect(voice.started).toBe(1);
    expect(events()).toEqual([expect.objectContaining({ kind: 'focused', chat: 'c2' })]);
  });

  it('keeps a desktop voice mounted between wake and publication of its field without an assistant screen', async () => {
    const VoiceLayer = (await import('@/next/features/voice-live/voice-layer')).default;
    const pending = renderHook(useAssistantAsk);
    render(<VoiceLayer />);
    act(() => askAssistant(M, 'c2' as ConvId));
    expect(voice.started).toBe(1);
    expect(s.handler).not.toBeNull();
    expect(pending.result.current?.machine).toBe(M);
    act(() => setVoiceField({ conv: ASSISTANT_CONV, machine: M } as IVoiceField));
    expect(pending.result.current).toBeNull();
    expect(s.handler).not.toBeNull();
    expect(voice.started).toBe(1);
    act(() => setVoiceField(null));
    expect(s.handler).toBeNull();
  });
});
