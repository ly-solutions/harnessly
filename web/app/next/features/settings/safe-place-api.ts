// Where the machine keeps its safe and the move to the hub's (cmd/runtime/safe_move.go). A runtime of before has no such
// route, and a machine this is nothing for answers with no safe: nothing is shown then.
import { getPage, sendBody } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { SYNC_TIMEOUT_MS } from '@/next/features/settings/ext-providers-api';
import {
  answer,
  bool,
  isRefused,
  list,
  num,
  obj,
  str,
  type TAnswerOutcome,
} from '@/next/features/settings/platform-answer';
import { t } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;

/** Whose value of a name both places have is to be used: this machine's or the hub's. */
export type TSafeSide = 'here' | 'hub';

export interface ISafeLeft {
  id: string;
  name: string;
  message: string;
  choices: TSafeSide[];
}

export interface ISafePlace {
  place: 'local' | 'hub';
  state: string;
  /** The runtime's words for the person. */
  message: string;
  chosen: boolean;
  canMove: boolean;
  canReturn: boolean;
  /** The machine was somebody else's before. */
  handed: boolean;
  /** The secrets that stay on the machine, each with the reason. */
  left: ISafeLeft[];
  /** How many sign-ins of connectors and keys of the agents' own servers stay on the machine. */
  stays: number;
}

const isSide = (v: unknown): v is TSafeSide => v === 'here' || v === 'hub';

const readLeft = (v: unknown): ISafeLeft => {
  const o = obj(v, 'left');
  return {
    id: str(o.id, 'left.id'),
    name: str(o.name, 'left.name'),
    message: str(o.message, 'left.message'),
    choices: list(o.choices, 'left.choices', (c) => c).filter(isSide),
  };
};

const readPlace = answer((o): ISafePlace | null => {
  if (o.safe === undefined || o.safe === null) return null;
  const s = obj(o.safe, 'safe');
  return {
    place: s.place === 'hub' ? 'hub' : 'local',
    state: str(s.state, 'safe.state'),
    message: str(s.message, 'safe.message'),
    chosen: bool(s.chosen, 'safe.chosen'),
    canMove: bool(s.canMove, 'safe.canMove'),
    canReturn: bool(s.canReturn, 'safe.canReturn'),
    handed: s.handed === true,
    left: list(s.left, 'safe.left', readLeft),
    stays: s.stays === undefined ? 0 : num(s.stays, 'safe.stays'),
  };
});

const url = (machine: MachineId) => runtimePath(platformPath('/safe-place'), machine);

/** Where the machine's safe is; null when the machine did not say or this is nothing for it. */
export const loadSafePlace = async (machine: MachineId): Promise<ISafePlace | null> => {
  const res = await getPage(url(machine), readPlace, TIMEOUT_MS);
  return 'ok' in res && !isRefused(res.value) ? res.value : null;
};

const post = (machine: MachineId, body: object) =>
  sendBody('POST', url(machine), body, readPlace, SYNC_TIMEOUT_MS);

export const moveSafe = (machine: MachineId) => post(machine, { to: 'hub' });
/** Back to the machine's file; `anyway`: also while the hub does not answer. */
export const returnSafe = (machine: MachineId, anyway: boolean) => post(machine, { to: 'local', anyway });
export const chooseSecret = (machine: MachineId, name: string, use: TSafeSide) =>
  post(machine, { name, use });

/** The answer of a button as the place it is now, or why it did not work; `away`: the hub does not answer. */
export const placeOutcome = (
  res: TAnswerOutcome<ISafePlace | null>,
): { place: ISafePlace | null } | { error: string; away: boolean } => {
  if (!('ok' in res)) return { error: t('next.settings.failed'), away: false };
  if (isRefused(res.value))
    return { error: res.value.message || t('next.settings.failed'), away: res.value.refused === 'away' };
  return { place: res.value };
};
