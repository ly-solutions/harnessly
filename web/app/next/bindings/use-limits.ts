// The agent's limits for the composer's chip: asked for when the chat opens and every minute while the page is visible
// (they move slowly; the machine itself reads them about as often). The last good answer is kept through a stumble, so
// a failed ask changes nothing for a machine that has answered once.
import { useCallback, useEffect, useState } from 'react';
import { createKeyedStore, sameItems, useAll, useKey } from '@/next/core/store';
import { useLinkRestored } from '@/next/stores/connection';
import { useDayStartHour } from '@/next/stores/me';
import { askLimits, loadMachineLimits } from '@/next/features/limits/api';
import {
  modelLimits,
  otherLimitsOf,
  limitsOfOwner,
  readLimitsOf,
  type IAsked,
  type LimitsOwner,
  type LimitsView,
  type MachineLimits,
  type OtherLimits,
} from '@/next/features/limits/model';
import type { MachineId } from '@/next/protocol/v2';

export const LIMITS_POLL_MS = 60_000;

interface IEntry {
  limits: MachineLimits | null;
  /** The last ask failed. */
  failed: boolean;
}

const entries = createKeyedStore<MachineId, IEntry>();

/** The asks in the order they were made, and the last one whose answer was taken: an earlier ask that comes back later
 *  (the minute's, overtaken by a press) must not put the old numbers back. */
let turns = 0;
const taken = new Map<MachineId, number>();

const ask = async (machine: MachineId): Promise<void> => {
  const turn = ++turns;
  const take = (next: (prev: IEntry | undefined) => IEntry) => {
    if ((taken.get(machine) ?? 0) > turn) return;
    taken.set(machine, turn);
    entries.patch(machine, next);
  };
  try {
    const limits = await loadMachineLimits(machine);
    take(() => ({ limits, failed: false }));
  } catch {
    take((prev) => ({ limits: prev?.limits ?? null, failed: true }));
  }
};

/** what the hub remembers of the machine's limits (the fleet's list), drawn until the machine answers. A
 *  machine that has answered on this page keeps its own word. */
export const seedLimits = (machine: MachineId, usage: unknown): void => {
  const limits = readLimitsOf(usage);
  if (limits) entries.patch(machine, (prev) => prev ?? { limits, failed: false });
};

/** The card's «other subscriptions», when the machine has any. */
const othersOf = (limits: MachineLimits, owner: LimitsOwner): { others?: OtherLimits[] } => {
  const others = otherLimitsOf(limits, owner);
  return others.length > 0 ? { others } : {};
};

/** Keeps the machine's limits asked while something on the page shows them. */
const useLimitsAsked = (machine: MachineId | null): void => {
  // The link coming back asks at once, not at the next minute.
  const restored = useLinkRestored(machine);
  useEffect(() => {
    if (!machine) return;
    let live = true;
    let timer: number | undefined;
    const schedule = () => {
      timer = window.setTimeout(() => void again(), LIMITS_POLL_MS);
    };
    const again = async () => {
      window.clearTimeout(timer);
      if (!document.hidden) await ask(machine);
      if (live) schedule();
    };
    const resume = () => {
      if (!document.hidden) void again();
    };
    void again();
    document.addEventListener('visibilitychange', resume);
    return () => {
      live = false;
      window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', resume);
    };
  }, [machine, restored]);
};

/** Everything the machine says of its limits (Settings lists them by account); null until it has answered. */
export const useMachineLimits = (machine: MachineId | null): MachineLimits | null => {
  const entry = useKey(entries, machine);
  useLimitsAsked(machine);
  return entry?.limits ?? null;
};

/** What is known of a machine's limits; undefined until its first answer (or the hub's word of it), good or not. */
export type TKnownLimits = MachineLimits | null | undefined;

const knownOf = (entry: IEntry | undefined): TKnownLimits => (entry ? entry.limits : undefined);

/** useMachineLimits that tells «has not answered yet» from «has none». */
export const useKnownLimits = (machine: MachineId | null): TKnownLimits => {
  const entry = useKey(entries, machine);
  useLimitsAsked(machine);
  return knownOf(entry);
};

/** What is known of several machines' limits, whether they answer now or not; it asks none (LimitsAsked does). */
export const useFleetLimits = (machines: readonly MachineId[]): ReadonlyMap<MachineId, TKnownLimits> => {
  const list = useAll(entries, (store) => machines.map((m) => knownOf(store.get(m))), sameItems);
  return new Map(machines.map((m, i) => [m, list[i]]));
};

/** Keeps one machine's limits asked while it is on the page: a list of machines has one for each that can answer. */
export const LimitsAsked = ({ machine }: { machine: MachineId }) => {
  useLimitsAsked(machine);
  return null;
};

/** Has the machine read these accounts now (a press, a new sign-in) and takes what it has after it. */
export const refreshLimits = async (machine: MachineId, accounts: readonly string[]): Promise<IAsked[]> => {
  try {
    return await askLimits(machine, accounts);
  } finally {
    await ask(machine);
  }
};

/** «Обновить» of one account: whether it is being asked, and what became of the last press. */
export const useLimitsRefresh = (machine: MachineId, account: string) => {
  const of = `${machine}\n${account}`;
  const [box, setBox] = useState<{ of: string; busy: boolean; said: IAsked | 'failed' | null }>({
    of,
    busy: false,
    said: null,
  });
  const mine = box.of === of;
  const busy = mine && box.busy;
  const onRefresh = useCallback(() => {
    if (busy) return;
    setBox({ of, busy: true, said: null });
    // The answer of an account the person has left says nothing of the one on the page now.
    const put = (said: IAsked | 'failed') =>
      setBox((now) => (now.of === of ? { of, busy: false, said } : now));
    void refreshLimits(machine, [account]).then(
      (all) => put(all.find((a) => a.key === account) ?? 'failed'),
      () => put('failed'),
    );
  }, [machine, account, of, busy]);
  return { busy, said: mine ? box.said : null, onRefresh };
};

/** Null while the first answer has not come: the chip is not drawn before it knows what to say. */
export const useAgentLimits = (
  machine: MachineId | null,
  owner: LimitsOwner | null,
  model?: string | null,
): LimitsView | null => {
  const entry = useKey(entries, machine);
  const dayStartHour = useDayStartHour();
  useLimitsAsked(machine);

  if (!entry || !owner || !machine) return null;
  const { provider } = owner;
  if (owner.profile !== null) {
    // A vendor's profile has a chip only once the machine has its limits: one it cannot ask says nothing, not zero.
    const limits = entry.limits ? limitsOfOwner(entry.limits, owner) : null;
    if (!limits || !entry.limits) return null;
    return {
      state: 'ready',
      provider,
      profile: owner.profile,
      limits,
      spend: null,
      ...othersOf(entry.limits, owner),
    };
  }
  // The spend is Claude's: a Codex chat goes by its limits only.
  const claudeSpend = provider === 'claude' ? (entry.limits?.claudeSpend ?? null) : null;
  const spend = claudeSpend ? { spend: claudeSpend, dayStartHour } : null;
  if (entry.limits) {
    const limits = modelLimits(limitsOfOwner(entry.limits, owner), provider, model);
    return { state: 'ready', provider, limits, spend, ...othersOf(entry.limits, owner) };
  }
  if (entry.failed) return { state: 'failed', provider, onRetry: () => ask(machine) };
  return { state: 'ready', provider, limits: null, spend: null };
};
