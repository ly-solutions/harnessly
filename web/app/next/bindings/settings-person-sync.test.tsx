// @vitest-environment jsdom
// What follows the person to a machine, on the pages: the group of Settings → Machines and the line of Settings →
// Connections, from the runtime's answers to the routes their buttons call.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

const stub = vi.hoisted(() => ({ goTo: vi.fn() }));
vi.mock('@/next/routes/routes', async (original) => ({
  ...(await original<typeof import('@/next/routes/routes')>()),
  goTo: stub.goTo,
}));

import { ConnectionsPage } from '@/next/bindings/settings-connections';
import PersonSync from '@/next/bindings/settings-person-sync';
import { isConnRefusal, loadConnections } from '@/next/features/connections/api';
import ConnectionsSection from '@/next/features/connections/connections-section';
import { pinLocale } from '@/next/i18n';

const view = (more: object = {}) => ({
  on: true,
  pinned: false,
  state: 'ok',
  message: 'On: the same on all your machines.',
  at: Date.now() - 5 * 60_000,
  here: [],
  waiting: [],
  ...more,
});
const off = view({ on: false, state: 'off', message: 'Off: they change apart.' });
const waiting = [
  {
    id: 'git:example.com/acme/lib',
    name: 'example.com/acme/lib',
    reason: 'no-folder',
    message: 'Notes in the hub: 2.',
  },
];
const held = [{ id: 'c2', name: 'Wiki', reason: 'clash', message: 'Remove one of the two.' }];
const conn = (id: string, name: string) => ({
  id,
  kind: 'jira',
  name,
  baseUrl: `https://${id}.example.com`,
  deployment: 'cloud',
  state: 'ok',
  capabilities: ['issues'],
});

/** What the machine answers GET <platform>/sync with; undefined: it has no such route. */
let sync: Record<string, unknown> | undefined;
let shared: string[] | undefined;
let refuse: object | null;
let calls: string[];

const json = (body: object, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

beforeAll(() => {
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
beforeEach(() => {
  pinLocale('en');
  sync = { accounts: view(), connections: view(), memory: view() };
  shared = ['c1'];
  refuse = null;
  calls = [];
  stub.goTo.mockReset();
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), 'http://machine.example');
    const method = (init?.method ?? 'GET').toUpperCase();
    if (method !== 'GET') {
      const path = url.pathname.replace(/^.*\/platform/, '');
      calls.push(
        `${method} ${path.replace(/^.*?(\/(?:sync|connections)\/)/, '$1')} ${String(init?.body ?? '')}`.trim(),
      );
      if (refuse) return json(refuse, 409);
      return json({ sync: String(init?.body ?? '').includes('false') ? off : view() });
    }
    if (/\/connections$/.test(url.pathname))
      return json({
        connections: [conn('c1', 'Tracker'), conn('c2', 'Own')],
        kinds: [],
        ...(shared ? { shared } : {}),
      });
    if (/\/sync$/.test(url.pathname) && sync) return json(sync);
    return json({ error: 'not-found' }, 404);
  });
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

let machines = 0;
const settle = async (ui: React.ReactElement) => {
  await act(async () => {
    render(ui);
  });
};
const openMachines = () => settle(<PersonSync machine={`p${++machines}`} name="box" />);
const openConnections = () =>
  settle(<ConnectionsPage machine={`c${++machines}`} start={undefined} item={null} />);
const press = (el: HTMLElement) =>
  act(async () => {
    fireEvent.click(el);
  });

describe('what follows the person, in Settings → Machines', () => {
  it('says of each whether it is on, when it was in step and how many did not come', async () => {
    sync = { accounts: off, connections: view({ here: held }), memory: view({ waiting }) };
    await openMachines();
    expect(screen.getByText('What follows you to box')).toBeTruthy();
    expect(screen.getByText('Off: they change apart')).toBeTruthy();
    expect(
      screen.getAllByText('On: the same on all your machines · Last sync: 5 min ago · Did not travel: 1'),
    ).toHaveLength(2);
    await press(screen.getByRole('button', { name: 'API accounts: Open' }));
    expect(stub.goTo).toHaveBeenLastCalledWith(
      expect.objectContaining({ section: 'models', item: 'providers' }),
    );
    await press(screen.getByRole('button', { name: 'Connections: Open' }));
    expect(stub.goTo).toHaveBeenLastCalledWith(expect.objectContaining({ section: 'connections' }));
  });

  it('folds the memory out with its list and its switch', async () => {
    sync = { memory: view({ waiting }) };
    await openMachines();
    expect(screen.queryByRole('button', { name: /API accounts/ })).toBeNull();
    await press(screen.getByRole('button', { name: "Claude's memory: Details" }));
    await press(screen.getByRole('button', { name: 'Did not travel: 1' }));
    expect(screen.getByText('example.com/acme/lib')).toBeTruthy();
    expect(screen.getByText('Notes in the hub: 2.')).toBeTruthy();
    await press(screen.getByRole('button', { name: 'Sync now' }));
    await press(screen.getByRole('switch', { name: "Claude's memory on all my machines" }));
    expect(calls).toEqual(['POST /sync/memory', 'PUT /sync/memory {"on":false}']);
    expect(screen.getByText('Off: they change apart.')).toBeTruthy();
  });

  it('folds the settings of harnessly out in place of the memory', async () => {
    const own = {
      id: 'runtime.idleStop',
      name: 'Stop an idle chat',
      reason: 'machine',
      message: 'Only here.',
    };
    sync = { memory: view(), settings: view({ here: [own] }) };
    await openMachines();
    await press(screen.getByRole('button', { name: "Claude's memory: Details" }));
    await press(screen.getByRole('button', { name: 'Settings of harnessly: Details' }));
    expect(screen.queryByRole('switch', { name: "Claude's memory on all my machines" })).toBeNull();
    await press(screen.getByRole('button', { name: 'Did not travel: 1' }));
    expect(screen.getByText('Stop an idle chat')).toBeTruthy();
    await press(screen.getByRole('button', { name: 'Sync now' }));
    await press(screen.getByRole('switch', { name: 'Settings of harnessly on all my machines' }));
    expect(calls).toEqual(['POST /sync/settings', 'PUT /sync/settings {"on":false}']);
  });

  it('folds the MCP services out with their switch, and one list at a time', async () => {
    const left = [
      { id: 'm1', name: 'Notes', reason: 'program', message: 'It is only on box-2. It is a program.' },
    ];
    sync = { mcp: view({ waiting: left }), memory: view({ waiting }) };
    await openMachines();
    await press(screen.getByRole('button', { name: "Claude's memory: Details" }));
    await press(screen.getByRole('button', { name: 'MCP services: Details' }));
    expect(screen.queryByRole('switch', { name: "Claude's memory on all my machines" })).toBeNull();
    await press(screen.getByRole('button', { name: 'Did not travel: 1' }));
    expect(screen.getByText('It is only on box-2. It is a program.')).toBeTruthy();
    await press(screen.getByRole('button', { name: 'Sync now' }));
    await press(screen.getByRole('switch', { name: 'MCP services on all my machines' }));
    expect(calls).toEqual(['POST /sync/mcp', 'PUT /sync/mcp {"on":false}']);
    expect(screen.getByText('Off: they change apart.')).toBeTruthy();
    // The other row keeps its own state.
    expect(screen.getByText(/On: the same on all your machines · Last sync/)).toBeTruthy();
  });

  it.each([
    ['en', 'What follows you to box', 'On · The hub refused'],
    ['ru', 'Что приходит с вами на box', 'Включена · The hub refused'],
  ] as const)('passes on a refusal and an older hub in %s', async (language, title, refused) => {
    pinLocale(language);
    sync = {
      connections: view({ state: 'refused', message: 'The hub refused.', at: 0 }),
      memory: view({ state: 'older-hub', message: 'The hub is of an earlier version.', at: 0 }),
    };
    await openMachines();
    expect(screen.getByText(title)).toBeTruthy();
    expect(screen.getByText(refused)).toBeTruthy();
    expect(screen.getByText(/The hub is of an earlier version/)).toBeTruthy();
  });

  it('is not there on a machine that says nothing of it', async () => {
    sync = undefined;
    await openMachines();
    expect(document.body.textContent).toBe('');
    cleanup();
    sync = {};
    await openMachines();
    expect(document.body.textContent).toBe('');
  });
});

describe('the line of the sync in Settings → Connections', () => {
  const line = () => screen.queryByRole('switch', { name: 'Connections on all my machines' });

  it('shows what is held with the reason, and calls the routes of the connections', async () => {
    sync = { connections: view({ here: held }) };
    await openConnections();
    expect(line()?.getAttribute('aria-checked')).toBe('true');
    await press(screen.getByRole('button', { name: 'Did not travel: 1' }));
    expect(screen.getByText('Remove one of the two.')).toBeTruthy();
    await press(screen.getByRole('button', { name: 'Sync now' }));
    await press(line()!);
    expect(calls).toEqual(['POST /connections/sync', 'PUT /connections/sync {"on":false}']);
    expect(line()?.getAttribute('aria-checked')).toBe('false');
    refuse = { error: 'pinned', message: 'It is set for this machine.' };
    await press(line()!);
    expect(screen.getByText('It is set for this machine.')).toBeTruthy();
    expect(line()?.getAttribute('aria-checked')).toBe('false');
  });

  it('is in Russian too', async () => {
    pinLocale('ru');
    await openConnections();
    expect(screen.getByRole('switch', { name: 'Подключения на всех моих машинах' })).toBeTruthy();
  });

  it('says a removal leaves the other machines, only for a connection they have', async () => {
    const res = await loadConnections('m');
    if (!('ok' in res) || isConnRefusal(res.value)) throw new Error('no list');
    expect(res.value.map((c) => c.shared === true)).toEqual([true, false]);
    const none = async () => null;
    await settle(
      <ConnectionsSection
        connections={res.value}
        onDetect={async () => ({ error: '' })}
        onConnect={none}
        onCheck={none}
        onRename={none}
        onPrimary={none}
        onRemove={none}
      />,
    );
    expect(screen.getByText(/Disconnect «Tracker»\?.*it leaves your other machines too/)).toBeTruthy();
    expect(screen.getByText(/Disconnect «Own»\?/).textContent).not.toMatch(/other machines/);
  });

  it('draws the page of a runtime of before as it was', async () => {
    sync = undefined;
    shared = undefined;
    await openConnections();
    expect(line()).toBeNull();
    expect(screen.getByText('Tracker')).toBeTruthy();
    expect(screen.queryByText(/other machines/)).toBeNull();
  });
});
