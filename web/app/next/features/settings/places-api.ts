// Where the value of a setting comes from (internal/settingsctl Where): this machine alone, the person's choice for all
// their machines, the machine's operator. A runtime of before says nothing of it: no row has such a line then.
import { getPage, sendBody } from '@/next/core/net/http';
import { platformPath, runtimePath } from '@/next/core/net/machine';
import { answer, isRefused, list, obj, opt, str } from '@/next/features/settings/platform-answer';
import type { MachineId } from '@/next/protocol/v2';

const TIMEOUT_MS = 10_000;

/** Where a value may be put: this machine alone, all the person's machines, or back to what those have. */
export const PLACE = { here: 'machine', all: 'all', back: 'follow' } as const;
export type TPlace = (typeof PLACE)[keyof typeof PLACE];
const PLACES: readonly string[] = Object.values(PLACE);

export interface ISettingPlace {
  /** «default» is a value nobody chose, «stays» a setting that is always one machine's. */
  from: string;
  /** The machine's own words. */
  text: string;
  can: readonly TPlace[];
}

const readPlace = (v: unknown): readonly [string, ISettingPlace] | null => {
  const o = obj(v, 'setting');
  if (o.where === undefined || o.where === null) return null;
  const where = obj(o.where, 'where');
  const can = Array.isArray(where.can)
    ? where.can.filter((c): c is TPlace => PLACES.includes(String(c)))
    : [];
  return [str(o.key, 'key'), { from: str(where.from, 'from'), text: opt(where.text), can }];
};

export type TSettingPlaces = Readonly<Record<string, ISettingPlace>>;

const readPlaces = answer((o): TSettingPlaces =>
  Object.fromEntries(list(o.settings, 'settings', readPlace).filter((p) => p !== null)),
);

/** The places by the setting's key; null when the machine did not say. */
export const loadSettingPlaces = async (machine: MachineId): Promise<TSettingPlaces | null> => {
  const res = await getPage(runtimePath(platformPath('/settings-catalog'), machine), readPlaces, TIMEOUT_MS);
  return 'ok' in res && !isRefused(res.value) ? res.value : null;
};

/** Puts the value of a setting to a place. */
export const putSettingPlace = (machine: MachineId, key: string, to: TPlace) =>
  sendBody(
    'PUT',
    runtimePath(platformPath(`/settings-catalog/${encodeURIComponent(key)}/where`), machine),
    { to },
    answer(() => true),
    TIMEOUT_MS,
  );
