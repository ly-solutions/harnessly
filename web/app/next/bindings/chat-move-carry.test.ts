// @vitest-environment jsdom
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { IMoveSource, IMoveTarget } from '@/next/features/chat-move/api';

const api = vi.hoisted(() => ({ targets: vi.fn(), post: vi.fn(), status: vi.fn() }));
const nav = vi.hoisted(() => ({ path: '/chat/tab-a', goTo: vi.fn(), toast: vi.fn() }));
vi.mock('@/next/features/chat-move/api', async (real) => ({
  ...(await real<typeof import('@/next/features/chat-move/api')>()),
  fetchMoveTargets: api.targets,
  postMove: api.post,
  fetchMoveStatus: api.status,
}));
vi.mock('@/next/stores/central', () => ({ refreshCentral: vi.fn() }));
vi.mock('@/platform/router', () => ({
  default: {
    get asPath() {
      return nav.path;
    },
  },
}));
vi.mock('@/next/routes/routes', () => ({
  ROUTE: { chat: 'chat' },
  parseRoute: (path: string) => ({ kind: 'chat', id: path.replace('/chat/', '') }),
  goTo: nav.goTo,
}));
vi.mock('@/next/ui/toast', () => ({ toast: nav.toast }));

import {
  carryLater,
  dropCarry,
  movedStore,
  WAIT,
  waitingStore,
  type ICarry,
} from '@/next/bindings/chat-move-carry';
import { MoveError } from '@/next/features/chat-move/api';
import { flush as flushStores } from '@/next/core/store';
import { conversationsStore } from '@/next/stores/conversations';
import { pinLocale } from '@/next/i18n';
import type { Conversation, ConvId } from '@/next/protocol/v2';

const KEPT = 'hx.move.waiting';
const chat = (id: string, k: 'working' | 'ready') =>
  conversationsStore.set(
    id as ConvId,
    { id, state: { k, since: 1 }, model: null } as unknown as Conversation,
  );
const source = (over: Partial<IMoveSource> = {}): IMoveSource => ({
  ok: true,
  project: true,
  dirty: false,
  busy: false,
  ...over,
});
const target = (over: Partial<IMoveTarget> = {}): IMoveTarget => ({
  machineId: 'vm2',
  name: 'build',
  online: true,
  ok: true,
  checks: [],
  filesOk: true,
  changesOk: true,
  agents: [],
  ...over,
});
const carry: ICarry = {
  opId: 'op-1',
  machine: 'vm1',
  conv: 'tab-a',
  target: 'vm2',
  called: 'build',
  provider: 'claude',
  profile: '',
  model: 'opus',
  files: 'all',
};
/** Lets the promises and the stores' batches settle without moving the clock. */
const settle = async () => {
  for (let i = 0; i < 12; i++) {
    flushStores();
    await Promise.resolve();
  }
};

beforeAll(() => pinLocale('en'));
beforeEach(() => {
  vi.useFakeTimers();
  nav.path = '/chat/tab-a';
  api.targets.mockResolvedValue({ source: source(), targets: [target()] });
  api.post.mockResolvedValue({ targetMachineId: 'vm2', targetName: 'build', convId: 'tab-b' });
  chat('tab-b', 'ready');
});
afterEach(() => {
  for (const c of [...waitingStore.keys()]) waitingStore.delete(c);
  movedStore.delete('tab-a');
  flushStores();
  sessionStorage.clear();
  vi.clearAllMocks();
  vi.useRealTimers();
});

describe('a move that waits for the agent', () => {
  it('asks nothing while the agent works, then moves and opens the new chat', async () => {
    chat('tab-a', 'working');
    carryLater(carry);
    await settle();
    expect(api.targets).not.toHaveBeenCalled();
    expect(waitingStore.get('tab-a')?.state).toBe(WAIT.waiting);
    expect(sessionStorage.getItem(KEPT)).toContain('op-1');

    chat('tab-a', 'ready');
    await settle();
    expect(api.post).toHaveBeenCalledTimes(1);
    expect(api.post.mock.calls[0]?.[0]).toMatchObject({ opId: 'op-1', convId: 'tab-a', withoutFiles: false });
    expect(waitingStore.get('tab-a')).toBeUndefined();
    expect(movedStore.get('tab-a')?.toConv).toBe('tab-b');
    expect(nav.goTo).toHaveBeenCalledWith({ kind: 'chat', id: 'tab-b' });
    expect(sessionStorage.getItem(KEPT)).toBeNull();
  });

  it('takes the machine’s word that the agent is not done, and asks again', async () => {
    chat('tab-a', 'ready');
    api.targets.mockResolvedValueOnce({ source: source({ ok: false, busy: true }), targets: [target()] });
    carryLater(carry);
    await settle();
    expect(api.post).not.toHaveBeenCalled();
    expect(waitingStore.get('tab-a')?.state).toBe(WAIT.waiting);
    await vi.advanceTimersByTimeAsync(5_000);
    await settle();
    expect(api.post).toHaveBeenCalledTimes(1);
  });

  it('carries the changes the agent made while it was waited for', async () => {
    chat('tab-a', 'ready');
    api.targets.mockResolvedValue({ source: source({ dirty: true }), targets: [target()] });
    carryLater(carry);
    await settle();
    expect(api.post.mock.calls[0]?.[0]).toMatchObject({ withChanges: true, withoutFiles: false });
  });

  it('stops with the reason when the files can no longer come along, and leaves none behind silently', async () => {
    chat('tab-a', 'ready');
    api.targets.mockResolvedValue({
      source: source({ dirty: true }),
      targets: [target({ changesOk: false })],
    });
    carryLater(carry);
    await settle();
    expect(api.post).not.toHaveBeenCalled();
    expect(waitingStore.get('tab-a')).toMatchObject({ state: WAIT.failed });
    expect(waitingStore.get('tab-a')?.reason).toContain('uncommitted changes');
    expect(sessionStorage.getItem(KEPT)).toBeNull();
  });

  it('a move that was called off does not happen, also while the machines answer', async () => {
    chat('tab-a', 'ready');
    let answer: (v: unknown) => void = () => undefined;
    api.targets.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
    carryLater(carry);
    await settle();
    dropCarry('tab-a');
    answer({ source: source(), targets: [target()] });
    await settle();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(api.post).not.toHaveBeenCalled();
    expect(waitingStore.get('tab-a')).toBeUndefined();
  });

  it('leaves the person in the chat they went to, and says where the moved one is', async () => {
    nav.path = '/chat/tab-other';
    chat('tab-a', 'ready');
    carryLater(carry);
    await settle();
    expect(nav.goTo).not.toHaveBeenCalled();
    expect(nav.toast).toHaveBeenCalledWith(
      'Continued on build',
      expect.objectContaining({ tone: 'success' }),
    );
  });

  it('a move that already went through is taken as done', async () => {
    chat('tab-a', 'ready');
    api.post.mockRejectedValue(new MoveError('moved already', 'moved', 409));
    const moved = { toMachine: 'vm2', toName: 'build', toConv: 'tab-b', at: null };
    api.status.mockResolvedValue({ enabled: true, moved });
    carryLater(carry);
    await settle();
    expect(waitingStore.get('tab-a')).toBeUndefined();
    expect(movedStore.get('tab-a')).toEqual(moved);
  });
});

describe('after a reload of the tab', () => {
  it('takes up what waited, and ignores what is not ours', async () => {
    vi.resetModules();
    sessionStorage.setItem(KEPT, JSON.stringify([carry, { conv: 'tab-x' }, null]));
    const fresh = await import('@/next/bindings/chat-move-carry');
    fresh.resumeCarries();
    expect([...fresh.waitingStore.keys()]).toEqual(['tab-a']);
    await vi.advanceTimersByTimeAsync(5_000);
    await settle();
    expect(api.post).toHaveBeenCalledTimes(1);
  });
});
