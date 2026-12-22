// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { AccountLimits, accountsOn, OtherMachinesLimits } from '@/next/bindings/account-limits';
import { seedLimits } from '@/next/bindings/use-limits';
import { readLimitsOf } from '@/next/features/limits/model';
import type { MachineAgent } from '@/next/protocol/v2';
import { putMachines, type FleetMachine } from '@/next/stores/machines';

const week = (usedPct: number) => ({ sevenDay: { usedPct, resetsAt: Date.now() / 1000 + 90_000 } });
const LOGIN = 'cx-aaaaaaaaaa';

const agent = (provider: string, more: object = {}) =>
  ({
    provider,
    version: '1',
    status: 'ready',
    models: [],
    canSwitchModel: true,
    ...more,
  }) as unknown as MachineAgent;
const machine = (id: string, name: string, more: object = {}) =>
  ({
    id,
    name,
    host: name,
    reach: 'online',
    lastSeenAt: null,
    runtime: null,
    agents: [
      agent('codex', {
        profiles: [{ id: LOGIN, label: 'Second', vendor: 'gpt', configured: true, models: [] }],
      }),
    ],
    ...more,
  }) as unknown as FleetMachine;

const limitsOn = (own: number, more: number) => ({
  claude: null,
  codex: week(own),
  profiles: { [LOGIN]: { profile: LOGIN, account: '', ...week(more) } },
});

const asked: { url: string; body: unknown }[] = [];
let answers: Record<string, unknown> = {};
beforeEach(() => {
  asked.length = 0;
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string, init?: RequestInit) => {
      asked.push({ url: String(url), body: init?.body ? JSON.parse(String(init.body)) : null });
      const id = new URL(String(url), 'http://localhost').searchParams.get('machine') ?? '';
      if (String(url).includes('/limits/refresh'))
        return Promise.resolve(
          Response.json({ accounts: [{ key: LOGIN, state: 'wait', nextAt: Date.now() + 60_000 }] }),
        );
      return Promise.resolve(
        answers[id]
          ? Response.json({ machines: [{ id, limits: answers[id] }] })
          : new Response('{}', { status: 502 }),
      );
    }),
  );
});
afterEach(() => {
  cleanup();
  putMachines([]);
  vi.unstubAllGlobals();
});

it('lists the accounts of the other machines by the machine, an offline one from what is remembered', async () => {
  answers = { m2: limitsOn(20, 40) };
  seedLimits('m3', limitsOn(70, 90));
  putMachines([
    machine('m1', 'laptop'),
    machine('m2', 'studio'),
    machine('m3', 'attic', { reach: 'unreachable' }),
    machine('m4', 'admin-only', { mine: false }),
  ]);
  render(<OtherMachinesLimits machine="m1" of={{ provider: 'codex' }} />);
  await waitFor(() =>
    expect(screen.getByRole('region', { name: 'studio' }).textContent).toContain('80% left'),
  );
  expect(screen.getByRole('region', { name: 'studio · Second' }).textContent).toContain('60% left');
  const off = screen.getByRole('region', { name: 'attic' });
  expect(off.textContent).toContain('30% left');
  expect(off.textContent).toContain('offline');
  expect(within(off).queryByRole('button')).toBeNull();
  expect(screen.queryByText(/admin-only|laptop/)).toBeNull();
  // A machine that is off is not asked.
  expect(asked.some((a) => a.url.includes('machine=m3'))).toBe(false);
});

it('asks for the one account on its own machine and says when it may be asked again', async () => {
  answers = { m2: limitsOn(20, 40) };
  render(<AccountLimits machine="m2" account={LOGIN} limits={null} loading />);
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
  });
  await waitFor(() => expect(screen.getByRole('status').textContent).toContain('1 min'));
  const post = asked.find((a) => a.url.includes('/limits/refresh'));
  expect(post?.url).toContain('machine=m2');
  expect(post?.body).toEqual({ accounts: [LOGIN] });
  // The machine's numbers are read again after it.
  expect(asked.at(-1)?.url).toMatch(/\/machines\?machine=m2$/);
});

it('takes a provider by API by its preset and names Antigravity’s second pool', () => {
  const view = {
    machine: machine('m2', 'studio', { agents: [agent('antigravity')] }),
  } as unknown as Parameters<typeof accountsOn>[0];
  const known = readLimitsOf({
    antigravity: { ...week(5), extra: [{ id: '3p-weekly', title: 'Claude', ...week(9).sevenDay }] },
    profiles: {
      'api:glm/one': { profile: 'api:glm', account: 'one', ...week(1) },
      'api:deepseek/two': {
        profile: 'api:deepseek',
        account: 'two',
        balance: { amount: 3, currency: 'USD' },
      },
    },
  });
  expect(accountsOn(view, known, { preset: 'glm' }).map((a) => a.key)).toEqual(['api:glm/one']);
  expect(accountsOn(view, known, { provider: 'antigravity' })[0].limits?.extra?.[0].title).toBe(
    'Claude and GPT',
  );
  expect(accountsOn(view, known, { provider: 'codex' })).toEqual([]);
});
