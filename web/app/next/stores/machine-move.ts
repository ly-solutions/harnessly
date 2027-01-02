// The move of each machine's data into the hub (features/settings/machine-move.ts), asked of the machine while it is
// on: every 15 s while it moves, every 5 minutes once it is over or stopped. One request per machine whoever shows it
// («Машины», the chat's bar).
import { useEffect, useSyncExternalStore } from 'react';
import { createKeyedStore, useKey } from '@/next/core/store';
import { onReadsForgotten, readGeneration } from '@/next/stores/kept-reads';
import {
  loadMachineMove,
  moveDone,
  moveStopped,
  retryMachineMove,
  type IMachineMove,
} from '@/next/features/settings/machine-move';
import type { MachineId } from '@/next/protocol/v2';

const MOVING_MS = 15_000;
const QUIET_MS = 5 * 60_000;

/** null: the machine moves nothing (or does not say); absent: not asked yet. */
export const machineMoveStore = createKeyedStore<MachineId, IMachineMove | null>();

interface Watch {
  n: number;
  timer: ReturnType<typeof setTimeout> | null;
  retried: number;
}

const watchers = new Map<MachineId, Watch>();
let retries = 0;

onReadsForgotten(() => {
  for (const w of watchers.values()) if (w.timer !== null) clearTimeout(w.timer);
  watchers.clear();
  for (const machine of [...machineMoveStore.keys()]) machineMoveStore.delete(machine);
});

function schedule(machine: MachineId, w: Watch, ms: number) {
  if (watchers.get(machine) !== w) return;
  if (w.timer !== null) clearTimeout(w.timer);
  w.timer = setTimeout(() => {
    w.timer = null;
    void ask(machine, w);
  }, ms);
}

async function ask(machine: MachineId, w: Watch) {
  if (watchers.get(machine) !== w) return;
  const retried = w.retried;
  const move = await loadMachineMove(machine);
  // The last reader may have left and a new one mounted with the very same id.
  // A retry that succeeded in the meantime already set the next poll.
  if (watchers.get(machine) !== w || w.retried !== retried) return;
  machineMoveStore.set(machine, move);
  const quiet = move === null || moveDone(move) || moveStopped(move);
  schedule(machine, w, quiet ? QUIET_MS : MOVING_MS);
}

/** The machine's move, asked while `on` (the machine answers) and something on the page shows it. */
export const useMachineMove = (machine: MachineId | null, on: boolean): IMachineMove | null | undefined => {
  const session = useSyncExternalStore(onReadsForgotten, readGeneration, readGeneration);
  useEffect(() => {
    if (machine === null || !on || session !== readGeneration()) return;
    const w = watchers.get(machine) ?? { n: 0, timer: null, retried: 0 };
    w.n++;
    watchers.set(machine, w);
    if (w.n === 1) void ask(machine, w);
    return () => {
      if (watchers.get(machine) !== w) return;
      w.n--;
      if (w.n === 0) {
        if (w.timer !== null) clearTimeout(w.timer);
        watchers.delete(machine);
      }
    };
  }, [machine, on, session]);
  return useKey(machineMoveStore, machine);
};

/** «Повторить»: the move as the machine has it after; false when the machine did not take it. */
export const retryMove = async (machine: MachineId): Promise<boolean> => {
  const session = readGeneration();
  const w = watchers.get(machine);
  const attempt = ++retries;
  const move = await retryMachineMove(machine);
  if (move === null || session !== readGeneration()) return false;
  if (watchers.get(machine) !== w || (w && w.retried > attempt)) return true;
  if (w) w.retried = attempt;
  machineMoveStore.set(machine, move);
  if (w) schedule(machine, w, MOVING_MS);
  return true;
};
