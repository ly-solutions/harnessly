// @vitest-environment jsdom
// The line of the accounts' sync on the page «По API»: from the runtime's answer to the routes its buttons call.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { ExtProvidersPage } from '@/next/bindings/settings-ext-providers';
import { pinLocale } from '@/next/i18n';

const account = (id: string, name: string, more: object = {}) => ({
  id,
  name,
  baseUrl: `https://${id}.example.com/v1`,
  host: `${id}.example.com`,
  api: 'openai',
  preset: '',
  hasKey: true,
  models: [{ id: 'm1' }],
  ...more,
});

const synced = {
  on: true,
  pinned: false,
  state: 'ok',
  message: 'On: your API accounts are the same on all your machines.',
  at: Date.now() - 5 * 60_000,
  here: [
    { id: 'lan', name: 'Lan', reason: 'local', message: 'The server is on this machine or its network.' },
  ],
  waiting: [
    { id: 'far', name: 'Far', reason: 'no-secret', message: 'Its key has not come from the safe yet.' },
  ],
};

/** What the machine answers a GET with now, and every other call the page made. */
let sync: object | undefined;
let refuse: { status: number; body: object } | null;
let calls: { method: string; path: string; body: string }[];

const json = (body: object, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

beforeAll(() => {
  pinLocale('en');
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  })) as unknown as typeof window.matchMedia;
});
beforeEach(() => {
  sync = synced;
  refuse = null;
  calls = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), 'http://machine.example');
    const method = (init?.method ?? 'GET').toUpperCase();
    if (method !== 'GET')
      calls.push({
        method,
        path: url.pathname.replace(/^.*\/ext-providers/, ''),
        body: String(init?.body ?? ''),
      });
    if (/\/ext-providers\/sync$/.test(url.pathname))
      return refuse ? json(refuse.body, refuse.status) : json({ sync });
    if (/\/ext-providers$/.test(url.pathname))
      return json({
        providers: [account('corp', 'Corp', { shared: sync !== undefined }), account('lan', 'Lan')],
        presets: [],
        accounts: true,
        launch: true,
        ...(sync ? { sync } : {}),
      });
    return json({ error: 'not-found' }, 404);
  });
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

let machines = 0;
const open = async () => {
  machines += 1;
  render(<ExtProvidersPage machine={`m${machines}`} />);
  await screen.findByRole('button', { name: /Corp.*model/ });
};
const line = () => screen.queryByRole('switch', { name: 'API accounts on all my machines' });
const press = async (el: HTMLElement) => {
  await act(async () => {
    fireEvent.click(el);
  });
};

describe('the line of the sync', () => {
  it('says it is on, when it was in step last, and what did not travel with the reasons', async () => {
    await open();
    expect(line()?.getAttribute('aria-checked')).toBe('true');
    expect(screen.getByText(/the same on all your machines\. Last sync: 5 min ago\./)).toBeTruthy();
    expect(screen.getAllByText('only here')).toHaveLength(1);
    expect(screen.queryByText(/this machine or its network/)).toBeNull();
    await press(screen.getByRole('button', { name: 'Did not travel: 2' }));
    expect(screen.getByText(/this machine or its network/)).toBeTruthy();
    expect(screen.getByText(/has not come from the safe/)).toBeTruthy();
  });

  it('turns it off and makes a round now by the routes of the machine', async () => {
    await open();
    await press(screen.getByRole('button', { name: 'Sync now' }));
    expect(calls.map(({ method, path }) => `${method} ${path}`)).toEqual(['POST /sync']);
    sync = { ...synced, on: false, state: 'off', message: 'Off: they change apart.', here: [], waiting: [] };
    await press(line()!);
    expect(calls[1]).toEqual({ method: 'PUT', path: '/sync', body: '{"on":false}' });
    expect(await screen.findByText('Off: they change apart.')).toBeTruthy();
    expect(line()?.getAttribute('aria-checked')).toBe('false');
    expect(screen.queryByRole('button', { name: 'Sync now' })).toBeNull();
    expect(screen.queryByText('only here')).toBeNull();
  });

  it.each([
    ['refused', 'This machine came to you from somebody else. Accept it in the hub.'],
    ['older-hub', 'The hub is older than this machine.'],
  ])('passes on the words of a sync that is %s', async (state, message) => {
    sync = { ...synced, state, message, at: 0 };
    await open();
    expect(screen.getByText(message)).toBeTruthy();
    expect(screen.queryByText(/Last sync/)).toBeNull();
  });

  it('does not turn what the environment of the machine set, and says why a switch was refused', async () => {
    sync = { ...synced, pinned: true };
    await open();
    expect((line() as HTMLButtonElement).disabled).toBe(true);
    cleanup();
    sync = synced;
    refuse = { status: 409, body: { error: 'pinned', message: 'It is set for this machine.' } };
    await open();
    await press(line()!);
    expect(screen.getByText('It is set for this machine.')).toBeTruthy();
    expect(line()?.getAttribute('aria-checked')).toBe('true');
  });

  it('warns that a removal leaves the other machines too, only for an account they have', async () => {
    await open();
    await press(screen.getByRole('button', { name: /Lan.*model/ }));
    await press(screen.getByRole('button', { name: 'Remove' }));
    expect(screen.queryByText(/your other machines too/)).toBeNull();
    await press(screen.getByRole('button', { name: /Lan.*model/ }));
    await press(screen.getByRole('button', { name: /Corp.*model/ }));
    const removes = screen.getAllByRole('button', { name: 'Remove' });
    await press(removes[0]!);
    expect(screen.getByText(/leaves your other machines too/)).toBeTruthy();
    expect(calls).toEqual([]);
  });

  it('draws the page of a runtime that says nothing of a sync as before', async () => {
    sync = undefined;
    await open();
    expect(line()).toBeNull();
    expect(screen.queryByText('only here')).toBeNull();
    expect(screen.getByText(/kept in this machine's safe/)).toBeTruthy();
  });
});
