// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { setScheduler } from '@/next/core/store';
import { machineOrderStore, machinesStore, putMachines, useMachines } from '@/next/stores/machines';

afterEach(() => {
  cleanup();
  machineOrderStore.set(null);
  machinesStore.delete('offline');
  setScheduler('frame');
});
it('draws the list when no socket can deliver another update', () => {
  setScheduler('sync');
  const { result } = renderHook(() => useMachines());
  expect(result.current).toBeNull();
  act(() =>
    putMachines([
      {
        id: 'offline',
        name: 'VM',
        host: 'vm',
        reach: 'unreachable',
        lastSeenAt: null,
        runtime: null,
        agents: [],
      },
    ]),
  );
  expect(result.current?.[0].machine.reach).toBe('unreachable');
  act(() => machineOrderStore.set([]));
  expect(result.current).toEqual([]);
});
