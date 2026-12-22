import { describe, expect, it } from 'vitest';
import { CHILD_STATE, childState, runsOn, startedIn, waitingBelow } from '@/next/features/chat/delegation';
import type { Conversation, MachineAgent } from '@/next/protocol/v2';

const chat = (id: string, createdAt: number, state: Conversation['state'], bgAgents = 0): Conversation =>
  ({ id, createdAt, state, bgAgents }) as unknown as Conversation;

describe('startedIn', () => {
  const chats = [
    chat('a', 100, { k: 'idle', since: 0 }),
    chat('b', 200, { k: 'idle', since: 0 }),
    chat('c', 300, { k: 'idle', since: 0 }),
  ];
  it('takes the chats created while the turn ran', () => {
    expect(startedIn(chats, 150, 250).map((c) => c.id)).toEqual(['b']);
  });
  it('runs on to now for a live turn', () => {
    expect(startedIn(chats, 150, null).map((c) => c.id)).toEqual(['b', 'c']);
  });
});

describe('childState', () => {
  it('reads an idle chat as done, unless its background agents still run', () => {
    expect(childState(chat('a', 0, { k: 'idle', since: 0 }))).toBe(CHILD_STATE.done);
    expect(childState(chat('a', 0, { k: 'idle', since: 0 }, 2))).toBe(CHILD_STATE.working);
  });
  it('reads a question or a permission as waiting', () => {
    expect(childState(chat('a', 0, { k: 'waiting-question' } as Conversation['state']))).toBe(
      CHILD_STATE.waiting,
    );
  });
});

describe('runsOn', () => {
  const agents = [
    {
      provider: 'claude',
      status: 'ready',
      models: [{ id: 'opus', label: 'Opus', efforts: [] }],
      profiles: [
        {
          id: 'x-corp',
          label: 'Acme Proxy',
          vendor: 'custom',
          configured: true,
          models: [{ id: 'corp--qwen3.8-max', label: 'Qwen3.8 Max', efforts: [] }],
        },
      ],
    },
  ] as unknown as MachineAgent[];
  it('names the model as the picker does, and whose it is', () => {
    expect(runsOn(agents, { provider: 'claude', model: 'opus', effort: 'high' })).toBe(
      'Opus · high · Claude Code',
    );
    expect(runsOn(agents, { provider: 'claude', profile: 'x-corp', model: 'corp--qwen3.8-max' })).toBe(
      'Qwen3.8 Max · Acme Proxy',
    );
  });
  it('keeps the ids when the profile is gone or signed out, and the agent alone without a model', () => {
    expect(runsOn(agents, { provider: 'claude', profile: 'x-old', model: 'old-1' })).toBe('old-1 · x-old');
    expect(runsOn([], { provider: 'codex' })).toBe('Codex');
    expect(runsOn(agents, { provider: 'claude' })).toBe('Claude Code');
  });
});

describe('waitingBelow (HRN-1634)', () => {
  const sub = (id: string, parentId: string | undefined, k: string): Conversation =>
    ({ id, parentId, createdAt: 0, state: { k, since: 0 } }) as unknown as Conversation;
  it('finds the grandchild that waits for the person under its subchat', () => {
    const all = [
      sub('root', undefined, 'working'),
      sub('mid', 'root', 'working'),
      sub('kid', 'mid', 'waiting-permission'),
      sub('quiet', 'root', 'working'),
      sub('done', 'quiet', 'ready'),
    ];
    const below = waitingBelow(all, 'root');
    expect(below.get('mid')?.id).toBe('kid');
    expect(below.has('quiet')).toBe(false);
  });
  it('leaves out the subchat itself and survives a loop of parents', () => {
    const all = [
      sub('mid', 'root', 'waiting-question'),
      sub('a', 'mid', 'working'),
      sub('b', 'a', 'working'),
      sub('a', 'b', 'working'),
    ];
    expect(waitingBelow(all, 'root').has('mid')).toBe(false);
  });
});
