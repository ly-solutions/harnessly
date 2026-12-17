// Board state (its `tk:tweaks`) is each viewer's own: a change goes on the page at once and is kept in this browser
// for this person, project and page — nobody else's preview moves, nothing is written for everybody (GitHub #258).
// The values an agent kept with `harnessly design props` (meta/props.json) are where every viewer starts.
import { useCallback, useEffect, useRef, useState } from 'react';
import type { MachineId } from '@/next/protocol/v2';
import type { ITweak, TTweakValue } from '@/next/features/designly/page-bridge';
import { fetchSiteProps, type TSiteProps } from '@/next/features/designly/panel/api';
import { fitTweak, tweakChanged } from '@/next/features/designly/tweaks';
import { personKey, useMe } from '@/next/stores/me';

const POLL_MS = 5000;
const NONE: Record<string, TTweakValue> = {};

/** What a board's settings are away from the board's own: the values kept for everybody. */
export const keptValues = (controls: readonly ITweak[]): Record<string, TTweakValue> => {
  const out: Record<string, TTweakValue> = {};
  for (const c of controls) if (tweakChanged(c) && c.value !== null) out[c.name] = c.value;
  return out;
};

/**
 * The changes to send the page so it stands as kept. Each kept value goes once per load of the page (`applied` remembers
 * it): what the agent, a link or the page itself sets afterwards stays, and a setting nobody kept is not touched.
 * A value kept no longer goes back to the board's own.
 */
export const toApply = (
  controls: readonly ITweak[],
  kept: Record<string, TTweakValue>,
  applied: Map<string, string> = new Map(),
) => {
  const out: { name: string; value: TTweakValue }[] = [];
  for (const c of controls) {
    const has = Object.hasOwn(kept, c.name);
    if (!has && !applied.has(c.name)) continue;
    const want = has ? kept[c.name] : c.def;
    if (has) {
      const mark = JSON.stringify(want);
      if (applied.get(c.name) === mark) continue;
      applied.set(c.name, mark);
    } else applied.delete(c.name);
    const value = want === null ? null : fitTweak(c, want);
    if (value !== null && value !== c.value) out.push({ name: c.name, value });
  }
  return out;
};

/** Where this viewer's choices for a page are kept in the browser. */
export const personalKey = (person: string, machine: string, project: string, board: string) =>
  `hx-design-state:${JSON.stringify([person, machine, project, board])}`;

const readPersonal = (key: string): Record<string, TTweakValue> => {
  try {
    const raw = window.localStorage.getItem(key);
    const v: unknown = raw ? JSON.parse(raw) : null;
    if (typeof v !== 'object' || v === null || Array.isArray(v)) return {};
    const out: Record<string, TTweakValue> = {};
    for (const [k, x] of Object.entries(v as Record<string, unknown>))
      if (typeof x === 'string' || typeof x === 'number' || typeof x === 'boolean') out[k] = x;
    return out;
  } catch {
    return {};
  }
};

const writePersonal = (key: string, values: Record<string, TTweakValue>) => {
  try {
    if (Object.keys(values).length === 0) window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, JSON.stringify(values));
  } catch {
    // A browser that keeps nothing: the choice lasts until the page is left.
  }
};

export interface ISiteProps {
  change: (name: string, value: TTweakValue) => void;
  reset: () => void;
}

export const useSiteProps = (
  machine: MachineId,
  project: string,
  board: string | null,
  /** The settings the page offers now; null while it has not said them. */
  controls: readonly ITweak[] | null,
  send: (name: string, value: TTweakValue) => void,
): ISiteProps => {
  const me = useMe();
  const person = me.k === 'ready' ? personKey(me.me) : '';
  const key = board === null ? null : personalKey(person, machine, project, board);
  const [props, setProps] = useState<TSiteProps | null>(null);
  const [personal, setPersonal] = useState<{ key: string | null; values: Record<string, TTweakValue> }>(
    () => ({
      key,
      values: key === null ? {} : readPersonal(key),
    }),
  );
  if (personal.key !== key) setPersonal({ key, values: key === null ? {} : readPersonal(key) });
  const mine = personal.key === key ? personal.values : NONE;

  useEffect(() => {
    const now = new AbortController();
    const read = () => fetchSiteProps(machine, project, now.signal).then(setProps, () => undefined);
    void read();
    const timer = setInterval(() => {
      if (!document.hidden) void read();
    }, POLL_MS);
    return () => {
      now.abort();
      clearInterval(timer);
    };
  }, [machine, project]);

  // What was put on this load of the page (toApply).
  const applied = useRef(new Map<string, string>());
  // The latest choices: two changes before the next render both stay.
  const latestMine = useRef(mine);
  useEffect(() => {
    latestMine.current = mine;
  }, [mine]);
  const latestSend = useRef(send);
  useEffect(() => {
    latestSend.current = send;
  });
  const offered = controls !== null;
  useEffect(() => {
    applied.current.clear();
  }, [machine, project, board, offered, person]);
  useEffect(() => {
    if (controls === null || board === null) return;
    for (const { name, value } of toApply(controls, { ...(props?.[board] ?? {}), ...mine }, applied.current))
      latestSend.current(name, value);
  }, [props, controls, board, mine]);

  const keep = useCallback(
    (values: Record<string, TTweakValue>) => {
      if (key === null) return;
      latestMine.current = values;
      writePersonal(key, values);
      setPersonal({ key, values });
    },
    [key],
  );

  return {
    change: (name, value) => {
      send(name, value);
      if (board === null) return;
      applied.current.set(name, JSON.stringify(value));
      keep({ ...latestMine.current, [name]: value });
    },
    reset: () => {
      keep({});
      if (controls === null || board === null) return;
      const shared = props?.[board] ?? {};
      for (const c of controls) {
        const want = Object.hasOwn(shared, c.name) ? shared[c.name] : c.def;
        if (want !== null && want !== undefined && want !== c.value) send(c.name, want);
      }
    },
  };
};
