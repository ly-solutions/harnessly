// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { createMerger, inboxOf, mergeInbox, nsId, PREF } from './merge';
import { parseDesktopState, type IDesktopState } from './model';
import { serializeProps } from './wire';

const chat = (id: string, over: Record<string, unknown> = {}) => ({
  id,
  title: id,
  status: 'none',
  pinned: false,
  projectId: null,
  createdAt: 1,
  lastPromptAt: 1,
  lastActivityAt: 1,
  terminal: true,
  canStopTerminal: true,
  ...over,
});

/** What a server's page publishes: its sidebar's props through the wire. */
const published = (props: Record<string, unknown>) =>
  serializeProps({
    brand: 'Harnessly',
    loadError: null,
    view: 'chat',
    person: { name: 'Ann' },
    machine: null,
    otherMachines: [],
    unread: false,
    notificationsOpen: false,
    searchOpen: false,
    more: [{ id: 'settings', icon: 'settings', label: 'Settings', current: false, onSelect: () => 1 }],
    profile: [],
    actions: { onPin: () => 1, onMove: () => 1, onAttachChat: () => 1, onCreateGroup: () => 1 },
    onOpen: () => 1,
    onNewChat: () => 1,
    onSearch: () => 1,
    onNotifications: () => 1,
    ...props,
  }).data;

const state = (over: Partial<IDesktopState> = {}): IDesktopState =>
  parseDesktopState({
    mode: 'shared',
    theme: null,
    active: { server: 'b', chat: 'b1' },
    servers: [
      {
        id: 'a',
        name: 'Alpha',
        state: 'online',
        props: published({
          brand: 'Alpha brand',
          chats: [chat('a1', { projectId: 'p', pinned: true }), chat('a2', { parentId: 'a1' })],
          projects: [{ id: 'p', name: 'Web' }],
          favorites: { groups: [{ id: 'g', name: 'Work', chats: ['a1'] }], loose: [] },
          $prefs: { [PREF.folders]: '{"layout":"folders"}', [PREF.inbox]: '[["a2",5]]' },
        }),
      },
      {
        id: 'b',
        name: 'Beta',
        state: 'online',
        props: published({
          brand: 'Beta brand',
          chats: [chat('b1', { projectId: 'q', launch: { id: 'L', prompt: 'p', model: 'm' } })],
          projects: [
            { id: 'q', name: 'Web' },
            { id: 'r', name: 'Docs' },
          ],
          favorites: { groups: [], loose: ['b1'] },
          machineReveal: 2,
          people: { asks: [{ id: 'k', question: '?' }], now: 5, onOpen: () => 1 },
          $skin: { mode: 'dark', palette: 'forest', looks: {}, vars: {} },
          $prefs: { [PREF.folders]: '{"layout":"inbox"}', [PREF.inbox]: '[["b1",-3]]' },
        }),
      },
      { id: 'c', name: 'Gamma', state: 'offline', props: null },
    ],
    ...over,
  });

describe('merge', () => {
  it('lists the chats of all servers with their ids made the servers’ own', () => {
    const { merge } = createMerger(vi.fn());
    const { props } = merge(state());
    expect(props.chats?.map((c) => c.id)).toEqual(['a~a1', 'a~a2', 'b~b1']);
    const [a1, a2, b1] = props.chats ?? [];
    expect(a1).toMatchObject({ projectId: 'a~p', machine: 'Alpha' });
    expect(a2.parentId).toBe('a~a1');
    expect(b1).toMatchObject({ projectId: 'b~q', machine: 'Beta', launch: { id: 'b~L', model: 'm' } });
    expect(props.currentId).toBe('b~b1');
  });

  it('keeps the projects of each server apart, naming the server when two share a name', () => {
    const { props } = createMerger(vi.fn()).merge(state());
    expect(props.projects).toEqual([
      { id: 'a~p', name: 'Web · Alpha' },
      { id: 'b~q', name: 'Web · Beta' },
      { id: 'b~r', name: 'Docs' },
    ]);
    expect(props.scopeOf?.('a~p')).toBe('a');
    expect(props.scopeOf?.('b~b1')).toBe('b');
    expect(props.scopeOf?.('nothing')).toBeNull();
  });

  it('puts the favorites of all servers together', () => {
    const { props } = createMerger(vi.fn()).merge(state());
    expect(props.favorites).toEqual({
      groups: [{ id: 'a~g', name: 'Work', chats: ['a~a1'] }],
      loose: ['b~b1'],
    });
  });

  it('draws the rest from the server in front, else from the first that published', () => {
    const merger = createMerger(vi.fn());
    const front = merger.merge(state());
    expect(front.primary).toBe('b');
    expect(front.props.brand).toBe('Beta brand');
    expect(front.machineReveal).toBe(2);
    expect(front.skin).toEqual({ mode: 'dark', palette: 'forest', looks: {}, vars: {} });
    expect(front.people?.asks).toEqual([{ id: 'k', question: '?' }]);
    const away = merger.merge(state({ active: { server: 'c', chat: null } }));
    expect(away.primary).toBe('a');
    expect(away.props.brand).toBe('Alpha brand');
    expect(away.props.currentId).toBeNull();
  });

  it('marks the chats of a server out of reach', () => {
    const base = state();
    const off = {
      ...base,
      servers: base.servers.map((s) => (s.id === 'a' ? { ...s, state: 'offline' as const } : s)),
    };
    const { props } = createMerger(vi.fn()).merge(off, (s) =>
      s.state === 'online' ? s.name : `${s.name} (off)`,
    );
    expect(props.chats?.[0]).toMatchObject({
      machine: 'Alpha (off)',
      terminal: false,
      canStopTerminal: false,
    });
  });

  it('names no server on a chat when there is one', () => {
    const one = state();
    const { props } = createMerger(vi.fn()).merge({ ...one, servers: [one.servers[0]] });
    expect(props.chats?.[0].machine).toBeUndefined();
    expect(props.projects?.[0].name).toBe('Web');
  });

  it('waits for the lists while no server published, and shows none without servers', () => {
    const merger = createMerger(vi.fn());
    const none = merger.merge(parseDesktopState({ servers: [{ id: 'a', name: 'A', state: 'connecting' }] }));
    expect(none.primary).toBeNull();
    expect(none.props.chats).toBeNull();
    expect(merger.merge(parseDesktopState({})).props.chats).toEqual([]);
  });

  it('keeps the identity of what did not change', () => {
    const merger = createMerger(vi.fn());
    const one = merger.merge(state());
    const two = merger.merge(state());
    expect(two.props.chats?.[0]).toBe(one.props.chats?.[0]);
    expect(two.props.projects).toBe(one.props.projects);
    expect(two.props.favorites).toBe(one.props.favorites);
    expect(two.props.actions).toBe(one.props.actions);
    expect(two.props.actions.onPin).toBe(one.props.actions.onPin);
    expect(two.props.onOpen).toBe(one.props.onOpen);
  });
});

describe('calls', () => {
  it('sends a call of the lists to the server of the ids it names, with its own ids', async () => {
    const call = vi.fn().mockResolvedValue(undefined);
    const { props } = createMerger(call).merge(state());
    await props.actions.onPin?.('a~a1', true);
    expect(call).toHaveBeenLastCalledWith('a', 'actions.onPin', ['a1', true], false);
    props.onOpen('b~b1');
    expect(call).toHaveBeenLastCalledWith('b', 'onOpen', ['b1'], true);
    await props.actions.onMove?.('b~b1', 'b~r');
    expect(call).toHaveBeenLastCalledWith('b', 'actions.onMove', ['b1', 'r'], false);
  });

  it('refuses a call across servers and one the server cannot do', async () => {
    const call = vi.fn().mockResolvedValue(undefined);
    const base = state();
    const servers = base.servers.map((s) =>
      s.id === 'a' ? { ...s, props: { ...s.props, actions: { onPin: { $fn: 'actions.onPin' } } } } : s,
    );
    const { props } = createMerger(call).merge({ ...base, servers });
    await expect(props.actions.onMove?.('a~a1', 'b~r')).rejects.toThrow();
    await expect(props.actions.onMove?.('a~a1', null)).rejects.toThrow();
    expect(call).not.toHaveBeenCalled();
  });

  it('sends a call that names no id to the server in front', async () => {
    const call = vi.fn().mockResolvedValue(undefined);
    const { props } = createMerger(call).merge(state());
    await props.actions.onCreateGroup?.('New');
    expect(call).toHaveBeenLastCalledWith('b', 'actions.onCreateGroup', ['New'], false);
    props.onNewChat();
    expect(call).toHaveBeenLastCalledWith('b', 'onNewChat', [], true);
    props.more[0].onSelect();
    expect(call).toHaveBeenLastCalledWith('b', 'more.settings.onSelect', [], true);
  });

  it('turns an anchor into its box', () => {
    const call = vi.fn().mockResolvedValue(undefined);
    const { props } = createMerger(call).merge(state());
    const bell = document.createElement('button');
    bell.getBoundingClientRect = () => ({ left: 8, top: 300, width: 32, height: 32 }) as DOMRect;
    props.onNotifications(bell);
    expect(call).toHaveBeenLastCalledWith(
      'b',
      'onNotifications',
      [{ $el: { x: 8, y: 300, w: 32, h: 32 } }],
      true,
    );
  });

  it('attaches a chat only to the field of its own server', () => {
    const call = vi.fn().mockResolvedValue(undefined);
    const { props } = createMerger(call).merge(state());
    props.actions.onAttachChat?.('a~a1');
    expect(call).not.toHaveBeenCalled();
    props.actions.onAttachChat?.('b~b1');
    expect(call).toHaveBeenLastCalledWith('b', 'actions.onAttachChat', ['b1'], true);
  });

  it('opens the dialog of an ask in the page in front', () => {
    const call = vi.fn().mockResolvedValue(undefined);
    const { people } = createMerger(call).merge(state());
    people?.onOpen('k');
    expect(call).toHaveBeenLastCalledWith('b', 'people.onOpen', ['k'], true);
  });
});

describe('prefs', () => {
  it('takes the layout of the server in front and the inbox marks of all', () => {
    const { prefs } = createMerger(vi.fn()).merge(state());
    expect(prefs[PREF.folders]).toBe('{"layout":"inbox"}');
    expect(JSON.parse(prefs[PREF.inbox] ?? '')).toEqual([
      ['a~a2', 5],
      ['b~b1', -3],
    ]);
  });

  it('splits the merged marks back by server', () => {
    const merged = mergeInbox([
      { server: 'a', value: '[["x",1],["y",2]]' },
      { server: 'b', value: 'broken' },
    ]);
    expect(inboxOf(merged, 'a')).toBe('[["x",1],["y",2]]');
    expect(inboxOf(merged, 'b')).toBe('[]');
    expect(mergeInbox([{ server: 'a', value: null }])).toBeNull();
    expect(nsId('a', 'x')).toBe('a~x');
  });
});
