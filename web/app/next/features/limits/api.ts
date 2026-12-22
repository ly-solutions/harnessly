// The limits of a machine from the platform route the current interface reads (`…/machines`): the runtime answers it
// to the page's session, for itself, and a gateway for the person's machines.
import { platformPath } from '@/next/core/net/machine';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { readAsked, readMachineLimits, type IAsked, type MachineLimits } from '@/next/features/limits/model';
import type { MachineId } from '@/next/protocol/v2';

/** Null when the answer does not list this machine's limits at all. Throws when the machine did not answer. */
export const loadMachineLimits = async (m: MachineId): Promise<MachineLimits | null> =>
  readMachineLimits(await runtimeJson<unknown>(m, platformPath('/machines')), m);

/** A provider's CLI may take its time (`agy usage`): the machine gives up after 45 s itself. */
const ASK_TIMEOUT_MS = 50_000;

/** Asks the machine to read these accounts' limits now, at the providers' pace; throws when it did not take it. */
export const askLimits = async (m: MachineId, accounts: readonly string[]): Promise<IAsked[]> =>
  readAsked(
    await runtimeJson<unknown>(
      m,
      platformPath('/limits/refresh'),
      { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ accounts }) },
      ASK_TIMEOUT_MS,
    ),
  );
