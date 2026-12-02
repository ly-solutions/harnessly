import { getPage, sendBody, sendPage, type PageOutcome } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { list, obj, optStr, str, type IConnRefusal, type TConnAnswer } from '@/next/features/connections/api';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;
const LOGIN_TIMEOUT_MS = 25_000;

export interface ICliAccount {
  id: string;
  tool: string;
  name: string;
  host: string;
  identity: string;
  state: string;
  scopes: readonly string[];
  capabilities: readonly string[];
  canLogin: boolean;
  detail: string;
}

export type TCliOutcome<T> = PageOutcome<TConnAnswer<T>>;

const path = (machine: MachineId, suffix: `/${string}`) => runtimePath(platformPath(suffix), machine);

const readStrings = (v: unknown, what: string): readonly string[] =>
  v === undefined || v === null ? [] : list(v, what, (item) => str(item, what));

const readCliAccount = (v: unknown): ICliAccount => {
  const o = obj(v, 'cli account');
  return {
    id: str(o.id, 'cli.id'),
    tool: str(o.tool, 'cli.tool'),
    name: str(o.name, 'cli.name'),
    host: optStr(o.host, 'cli.host'),
    identity: optStr(o.identity, 'cli.identity'),
    state: str(o.state, 'cli.state'),
    scopes: readStrings(o.scopes, 'cli.scopes'),
    capabilities: readStrings(o.capabilities, 'cli.capabilities'),
    canLogin: o.canLogin === true,
    detail: optStr(o.detail, 'cli.detail'),
  };
};

const orRefusal =
  <T>(read: (v: unknown) => T): ((v: unknown) => T | IConnRefusal) =>
  (v) => {
    const o = obj(v, 'cli answer');
    if (typeof o.error === 'string' && o.error !== '') return { refused: o.error };
    return read(o);
  };

export const loadCliConnections = (machine: MachineId): Promise<TCliOutcome<readonly ICliAccount[]>> =>
  getPage(
    path(machine, '/cli-connections'),
    orRefusal((v) => list(obj(v, 'cli list').accounts, 'cli.accounts', readCliAccount)),
    TIMEOUT_MS,
  );

export const checkCliConnection = (machine: MachineId, id: string): Promise<TCliOutcome<ICliAccount>> =>
  sendPage(
    'POST',
    path(machine, `/cli-connections/${encodeURIComponent(id)}/check`),
    orRefusal((v) => readCliAccount(obj(v, 'cli check').account)),
    TIMEOUT_MS,
  );

export const loginCliConnection = (
  machine: MachineId,
  id: string,
  input: { host: string; token: string },
): Promise<TCliOutcome<ICliAccount>> =>
  sendBody(
    'POST',
    path(machine, `/cli-connections/${encodeURIComponent(id)}/login`),
    input,
    orRefusal((v) => readCliAccount(obj(v, 'cli login').account)),
    LOGIN_TIMEOUT_MS,
  );
