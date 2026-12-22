// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { refreshProviderAccounts, useProviderAccounts } from '@/next/bindings/use-provider-accounts';
import { resetCore } from '@/next/core/testing/reset';
import type { MachineId } from '@/next/protocol/v2';
import { machineOrderStore, machinesStore, type MachineView } from '@/next/stores/machines';

// Two machines of one name: which account is on which is told by the organization, as in the list of machines.

const machine = (id: string, orgName?: string): MachineView =>
  ({
    machine: {
      id,
      name: 'build',
      host: 'build.example.com',
      reach: 'online',
      agents: [{ provider: 'claude', status: 'ready' }],
      ...(orgName ? { orgName } : {}),
    },
    runtime: 'v2',
    features: [],
  }) as unknown as MachineView;

const put = (...views: MachineView[]) =>
  act(() => {
    for (const v of views) machinesStore.set(v.machine.id, v);
    machineOrderStore.set(views.map((v) => v.machine.id));
  });

const names = () => {
  const { result } = renderHook(() =>
    useProviderAccounts({ provider: 'claude', machine: 'one' as MachineId }),
  );
  return () => result.current?.list.map((a) => [a.machineName, a.name]);
};

const answer = (body: unknown, status = 200) =>
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(JSON.stringify(body), { status })),
  );

beforeEach(() => answer({}, 404));
afterEach(() => {
  cleanup();
  resetCore();
  vi.unstubAllGlobals();
});

it('machines of one organization keep their plain names', () => {
  put(machine('one', 'Acme'), machine('two', 'Acme'));
  expect(names()()).toEqual([
    ['build', 'build'],
    ['build', 'build'],
  ]);
});

it('machines of several organizations are named with theirs', () => {
  put(machine('one', 'Acme'), machine('two', 'Globex'));
  expect(names()()).toEqual([
    ['build · Acme', 'build · Acme'],
    ['build · Globex', 'build · Globex'],
  ]);
});

it("the hub's own list of accounts is told apart the same way, an account's own name stays", async () => {
  put(machine('one', 'Acme'), machine('two', 'Globex'));
  const account = { provider: 'claude', machineName: 'build', online: true };
  answer({
    accounts: [
      { ...account, id: 'one', machineId: 'one', name: 'build' },
      { ...account, id: 'two:work', machineId: 'two', name: 'work@example.com' },
    ],
  });
  await refreshProviderAccounts(true);
  const read = names();
  await waitFor(() =>
    expect(read()).toEqual([
      ['build · Acme', 'build · Acme'],
      ['build · Globex', 'work@example.com'],
    ]),
  );
});
