// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const create = vi.hoisted(() => vi.fn());
vi.mock('@/next/commands', () => ({ createConversation: create }));
const record = vi.hoisted(() => vi.fn(() => Promise.resolve({ id: 'abc', conv: 'tab-new' })));
vi.mock('@/next/features/designly/api', () => ({ recordDesignChat: record }));
const goTo = vi.hoisted(() => vi.fn());
const askVoiceStart = vi.hoisted(() => vi.fn());
vi.mock('@/next/features/voice-live/field', () => ({ askVoiceStart }));
vi.mock('@/next/routes/routes', async (original) => ({
  ...(await original<typeof import('@/next/routes/routes')>()),
  goTo,
}));

import {
  bindDesignConv,
  creatingStore,
  designBindingStore,
  resetDesignConvs,
  startDesignConv,
  useDesignConv,
} from '@/next/bindings/design-conv';
import { setScheduler } from '@/next/core/store';
import { DESIGN_CONV, designKey } from '@/next/features/designly/design-conv';
import type { Conversation, MachineId } from '@/next/protocol/v2';
import { conversationsStore, convsLoadedStore } from '@/next/stores/conversations';

const M = 'm-design' as MachineId;
const DIR = '/lib/abc';
const KEY = designKey(M, 'abc');
const STORAGE = 'hx-next-design-convs';

const conv = (id: string, lastActivityAt: number, cwd = DIR) =>
  ({ id, machineId: M, cwd, lastActivityAt, pinned: false }) as unknown as Conversation;

const putList = (list: Conversation[]) =>
  act(() => {
    for (const c of list) conversationsStore.set(c.id as Conversation['id'], c);
    convsLoadedStore.set(M, true);
  });

/** A create that answers when the test says so. */
const pendingCreate = (firstClientId: string | null = 'c-1') => {
  let finish: (id: string | null) => void = () => {};
  const conversation = new Promise<string | null>((resolve) => {
    finish = resolve;
  });
  const done = conversation.then((id) =>
    id ? { k: 'done' } : { k: 'failed', failure: { r: 'refused', code: 'internal' } },
  );
  create.mockReturnValueOnce({ firstClientId, conversation, done });
  return finish;
};

beforeEach(() => {
  setScheduler('sync');
  localStorage.clear();
  resetDesignConvs();
  create.mockReset();
  record.mockClear();
});
afterEach(() => {
  cleanup();
  for (const k of [...conversationsStore.keys()]) conversationsStore.delete(k);
  convsLoadedStore.delete(M);
  setScheduler('frame');
});

describe("the design's current chat", () => {
  it('shows the chat the person came from and remembers it as the last one', () => {
    bindDesignConv(KEY, { id: 'tab-last', fresh: false });
    putList([conv('tab-last', 10), conv('tab-from', 20, '/elsewhere')]);
    const { result } = renderHook(() => useDesignConv(M, 'abc', 'tab-from'));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-from' });
    expect(designBindingStore.get(KEY)).toEqual({ id: 'tab-from', fresh: false });
  });

  it('opens on the last chat the browser kept, before the machine has answered', () => {
    localStorage.setItem(STORAGE, JSON.stringify({ [KEY]: { last: 'tab-kept', seen: ['tab-kept'] } }));
    const { result } = renderHook(() => useDesignConv(M, 'abc', null));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-kept' });
  });

  it('reads the bare id an older page kept', () => {
    localStorage.setItem(STORAGE, JSON.stringify({ [KEY]: 'tab-old' }));
    const { result } = renderHook(() => useDesignConv(M, 'abc', null));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-old' });
  });

  it('lets a stale chat go: a space opens on a new chat, and the one made there is shown (HRN-1391)', () => {
    bindDesignConv(KEY, { id: 'tab-old', fresh: false });
    putList([conv('tab-old', 10), conv('tab-made', 20)]);
    const { result, rerender } = renderHook(() => useDesignConv(M, 'abc', null, undefined, 'tab-old'));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.none });
    act(() => bindDesignConv(KEY, { id: 'tab-made', fresh: false }));
    rerender();
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-made' });
  });

  it("is a new chat without one, not the folder's latest", () => {
    putList([conv('tab-a', 30)]);
    const { result } = renderHook(() => useDesignConv(M, 'abc', null));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.none });
  });

  it('does not switch when the list is read again or another chat of the folder works', () => {
    bindDesignConv(KEY, { id: 'tab-a', fresh: false });
    putList([conv('tab-a', 30), conv('tab-b', 10)]);
    const { result } = renderHook(() => useDesignConv(M, 'abc', null));
    putList([conv('tab-b', 99), conv('tab-c', 98)]);
    putList([conv('tab-a', 31)]);
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-a' });
  });

  it('changes on a pick and keeps it, over the chat the address came from', () => {
    putList([conv('tab-from', 20), conv('tab-b', 10)]);
    const { result, rerender } = renderHook(() => useDesignConv(M, 'abc', 'tab-from'));
    act(() => result.current.pick('tab-b'));
    rerender();
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-b' });
    expect(JSON.parse(localStorage.getItem(STORAGE) ?? '{}')[KEY].last).toBe('tab-b');
    act(() => result.current.pick(null));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.none });
  });

  it('takes ?chat= off the address on a pick, so a reload does not bring the old chat back', () => {
    putList([conv('tab-from', 20)]);
    const { result } = renderHook(() => useDesignConv(M, 'abc', 'tab-from'));
    act(() => result.current.pick(null));
    expect(goTo).toHaveBeenCalledWith({ kind: 'site', id: 'abc', edit: true }, { replace: true });
  });

  it('takes ?chat= off the screen it names: an app opened as the main thing stays on its object', () => {
    putList([conv('tab-from', 20)]);
    goTo.mockClear();
    const address = { kind: 'app', id: 'harnessly.docs', object: 'plan-x1' } as const;
    const { result } = renderHook(() => useDesignConv(M, 'app:harnessly.docs/plan-x1', 'tab-from', address));
    act(() => result.current.pick(null));
    expect(goTo).toHaveBeenCalledWith(address, { replace: true });
  });

  it('leaves the address alone when it names no chat', () => {
    putList([conv('tab-b', 10)]);
    goTo.mockClear();
    const { result } = renderHook(() => useDesignConv(M, 'abc', null));
    act(() => result.current.pick('tab-b'));
    expect(goTo).not.toHaveBeenCalled();
  });
});

describe("the design's first message", () => {
  it('makes exactly one chat, however many times it is sent, and shows it at once', async () => {
    putList([]);
    const finish = pendingCreate();
    const first = {
      machine: M,
      design: 'abc',
      key: KEY,
      dir: DIR,
      choice: null,
      text: 'hi',
      attachments: [],
      onRefused: vi.fn(),
    };
    expect(startDesignConv(first)).toBe('c-1');
    expect(startDesignConv(first)).toBeNull();
    expect(create).toHaveBeenCalledTimes(1);
    expect(create.mock.calls[0][1]).toMatchObject({ where: { cwd: DIR }, first: { text: 'hi' } });

    const { result } = renderHook(() => useDesignConv(M, 'abc', null));
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.none });
    await act(async () => finish('tab-new'));
    expect(creatingStore.get(KEY)).toEqual({ clientId: 'c-1', conv: 'tab-new' });
    // The machine's list has not got it yet: still this chat, not a new one and not another one.
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-new' });
    putList([conv('tab-old', 1), conv('tab-new', 2)]);
    expect(result.current.picked).toEqual({ k: DESIGN_CONV.conv, id: 'tab-new' });
    expect(designBindingStore.get(KEY)).toEqual({ id: 'tab-new', fresh: false });
    // The machine keeps that the chat was started from the design.
    expect(record).toHaveBeenCalledWith(M, 'abc', 'tab-new');
  });

  it('gives the words back and binds nothing when the machine refuses the chat', async () => {
    const finish = pendingCreate();
    const onRefused = vi.fn();
    record.mockClear();
    startDesignConv({
      machine: M,
      design: 'abc',
      key: KEY,
      dir: DIR,
      choice: null,
      text: 'hi',
      attachments: [],
      onRefused,
    });
    await act(async () => finish(null));
    expect(onRefused).toHaveBeenCalledWith('hi');
    expect(creatingStore.has(KEY)).toBe(false);
    expect(designBindingStore.has(KEY)).toBe(false);
    expect(record).not.toHaveBeenCalled();
  });

  it("records no app object's chat in the library, and hands the chat to the app", async () => {
    const finish = pendingCreate();
    const onCreated = vi.fn();
    record.mockClear();
    const key = designKey(M, 'app:harnessly.docs');
    startDesignConv({
      machine: M,
      design: 'app:harnessly.docs',
      key,
      dir: DIR,
      choice: null,
      text: 'hi',
      attachments: [],
      onRefused: vi.fn(),
      unlisted: true,
      onCreated,
    });
    await act(async () => finish('tab-app'));
    expect(onCreated).toHaveBeenCalledWith('tab-app');
    expect(record).not.toHaveBeenCalled();
    expect(designBindingStore.get(key)).toEqual({ id: 'tab-app', fresh: true });
  });

  it('the voice button with nothing typed makes an empty chat and asks its field to talk (HRN-1850)', async () => {
    const finish = pendingCreate(null);
    askVoiceStart.mockClear();
    const clientId = startDesignConv({
      machine: M,
      design: 'abc',
      key: KEY,
      dir: DIR,
      choice: null,
      text: '',
      attachments: [],
      onRefused: vi.fn(),
      talk: true,
    });
    expect(clientId).not.toBeNull();
    expect(create.mock.calls[0][1]).not.toHaveProperty('first');
    // A second press while it is made does nothing.
    expect(
      startDesignConv({
        machine: M,
        design: 'abc',
        key: KEY,
        dir: DIR,
        choice: null,
        text: '',
        attachments: [],
        onRefused: vi.fn(),
        talk: true,
      }),
    ).toBeNull();
    expect(askVoiceStart).not.toHaveBeenCalled();
    await act(async () => finish('tab-talk'));
    expect(designBindingStore.get(KEY)).toEqual({ id: 'tab-talk', fresh: true });
    expect(askVoiceStart).toHaveBeenCalledTimes(1);
  });

  it('the voice button with words sends them as the first message and talks', async () => {
    const finish = pendingCreate();
    askVoiceStart.mockClear();
    expect(
      startDesignConv({
        machine: M,
        design: 'abc',
        key: KEY,
        dir: DIR,
        choice: null,
        text: 'hi',
        attachments: [],
        onRefused: vi.fn(),
        talk: true,
      }),
    ).toBe('c-1');
    expect(create.mock.calls[0][1]).toMatchObject({ first: { text: 'hi' } });
    await act(async () => finish('tab-talk'));
    expect(askVoiceStart).toHaveBeenCalledTimes(1);
  });

  it('a plain first message does not start the voice', async () => {
    const finish = pendingCreate();
    askVoiceStart.mockClear();
    startDesignConv({
      machine: M,
      design: 'abc',
      key: KEY,
      dir: DIR,
      choice: null,
      text: 'hi',
      attachments: [],
      onRefused: vi.fn(),
    });
    await act(async () => finish('tab-new'));
    expect(askVoiceStart).not.toHaveBeenCalled();
  });
});
