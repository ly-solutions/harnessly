// What follows the person to this machine (cmd/runtime/routes_sync.go): the API accounts, the connections, the
// MCP services, the memory of the projects and the settings of harnessly in one answer, and the switches of the ones that have no other reader here. A runtime of before
// has no such route: nothing is shown then.
import { getPage, sendBody, sendPage } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import {
  readSync,
  readSynced,
  SYNC_TIMEOUT_MS,
  type IExtSync,
} from '@/next/features/settings/ext-providers-api';
import { answer, isRefused, type TAnswerOutcome } from '@/next/features/settings/platform-answer';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;

export interface IPersonSync {
  accounts?: IExtSync;
  connections?: IExtSync;
  mcp?: IExtSync;
  memory?: IExtSync;
  settings?: IExtSync;
}

const url = (machine: MachineId, rest: `/${string}`) => runtimePath(platformPath(rest), machine);

const part = (v: unknown, name: keyof IPersonSync): IPersonSync =>
  v === undefined || v === null ? {} : { [name]: readSync(v) };

const readPersonSync = answer((o): IPersonSync => ({
  ...part(o.accounts, 'accounts'),
  ...part(o.connections, 'connections'),
  ...part(o.mcp, 'mcp'),
  ...part(o.memory, 'memory'),
  ...part(o.settings, 'settings'),
}));

/** What follows the person; null when the machine did not say. */
export const loadPersonSync = async (machine: MachineId): Promise<IPersonSync | null> => {
  const res = await getPage(url(machine, '/sync'), readPersonSync, TIMEOUT_MS);
  return 'ok' in res && !isRefused(res.value) ? res.value : null;
};

const turn = (rest: `/${string}`) => (machine: MachineId, on: boolean) =>
  sendBody('PUT', url(machine, rest), { on }, readSynced, SYNC_TIMEOUT_MS);
const now = (rest: `/${string}`) => (machine: MachineId) =>
  sendPage('POST', url(machine, rest), readSynced, SYNC_TIMEOUT_MS);

export const turnConnectionsSync = turn('/connections/sync');
export const syncConnectionsNow = now('/connections/sync');
export const turnMcpSync = turn('/sync/mcp');
export const syncMcpNow = now('/sync/mcp');
export const turnMemorySync = turn('/sync/memory');
export const syncMemoryNow = now('/sync/memory');
export const turnSettingsSync = turn('/sync/settings');
export const syncSettingsNow = now('/sync/settings');

/** The answer of a switch as the sync it is now, or the words of why it did not turn. */
export const syncOutcome = (res: TAnswerOutcome<IExtSync>): { sync: IExtSync } | { error: string } => {
  if (!('ok' in res)) return { error: t('next.settings.failed') };
  if (isRefused(res.value)) return { error: res.value.message || t('next.settings.failed') };
  return { sync: res.value };
};
