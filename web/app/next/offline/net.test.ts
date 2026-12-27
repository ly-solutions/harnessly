import { afterEach, describe, expect, it } from 'vitest';
import { flush, setScheduler } from '@/next/core/store';
import { held } from '@/next/core/net/http';
import { setDataSaver } from '@/next/core/net/data-saver';
import {
  checkNet,
  netStore,
  noteAnswer,
  noteNoAnswer,
  onBackOnline,
  startNet,
  stopNet,
  type INetEnv,
} from './net';

setScheduler('sync');

/** A device whose browser flag, server and timers the test holds. */
const device = (o: { browser?: boolean; server?: boolean } = {}) => {
  const state = { browser: o.browser ?? true, server: o.server ?? true, probes: 0, time: 1000 };
  const handlers = new Map<string, Set<() => void>>();
  const timers = new Map<number, { fn: () => void; ms: number }>();
  let next = 1;
  const env: INetEnv = {
    browserOnline: () => state.browser,
    reach: async () => {
      state.probes += 1;
      return state.server;
    },
    on: (event, fn) => {
      const set = handlers.get(event) ?? new Set();
      set.add(fn);
      handlers.set(event, set);
      return () => set.delete(fn);
    },
    setTimeout: (fn, ms) => {
      const id = next++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimeout: (h) => void timers.delete(h as number),
    now: () => state.time,
  };
  const fire = (event: string) => {
    for (const fn of [...(handlers.get(event) ?? [])]) fn();
  };
  const tick = async () => {
    const all = [...timers.values()];
    timers.clear();
    for (const { fn, ms } of all) {
      state.time += ms;
      fn();
    }
    await settle();
  };
  return { state, env, fire, tick, timers };
};

const settle = async () => {
  for (let i = 0; i < 5; i += 1) await Promise.resolve();
  flush();
};

afterEach(() => {
  stopNet();
  setDataSaver(false);
  netStore.set({ online: true, since: 0 });
  flush();
});

describe('device network (HRN-1803)', () => {
  it('confirms a browser loss and recovers even if the OS flag stays false', async () => {
    const d = device();
    startNet(d.env);
    await settle();
    d.state.browser = false;
    d.fire('offline');
    expect(netStore.get().online).toBe(true);
    await settle();
    expect(netStore.get().online).toBe(true);

    d.state.server = false;
    d.fire('offline');
    await settle();
    d.fire('online');
    await settle();
    expect(netStore.get().online).toBe(true);
    await d.tick();
    expect(netStore.get()).toEqual({ online: false, since: 19_000 });
    d.state.server = true;
    await d.tick();
    expect(netStore.get().online).toBe(true);
    expect(d.timers.size).toBe(0);
  });

  it('does not drop the page on one missed probe and detects sustained loss', async () => {
    const d = device({ server: false });
    startNet(d.env);
    await settle();
    expect(netStore.get().online).toBe(true);
    expect(d.timers.size).toBe(1);
    await d.tick();
    expect(netStore.get().online).toBe(false);
    expect(d.timers.size).toBe(1);
    d.state.server = true;
    await d.tick();
    expect(netStore.get().online).toBe(true);
    expect(d.timers.size).toBe(0);
  });

  it('keeps a slow link through false offline events and two rapid failed probes', async () => {
    setDataSaver(true);
    const d = device({ browser: false, server: false });
    startNet(d.env);
    await settle();
    d.state.time += 4500;
    d.fire('offline');
    await settle();
    expect(netStore.get().online).toBe(true);
    noteAnswer();
    await d.tick();
    expect(netStore.get().online).toBe(true);
    expect(d.state.probes).toBe(2);
  });

  it('coalesces a burst of machine failures and lets a heartbeat cancel the probe', async () => {
    const d = device();
    startNet(d.env);
    await settle();
    d.state.server = false;
    for (let i = 0; i < 20; i++) noteNoAnswer();
    expect(d.timers.size).toBe(1);
    expect(d.state.probes).toBe(1);
    noteAnswer();
    expect(d.timers.size).toBe(0);
    noteNoAnswer();
    await d.tick();
    expect(netStore.get().online).toBe(true);
    await d.tick();
    expect(netStore.get().online).toBe(false);
  });

  it('an API reply beats a late failed probe and restores offline immediately', async () => {
    const d = device({ browser: false, server: false });
    startNet(d.env);
    await settle();
    await d.tick();
    expect(netStore.get().online).toBe(false);
    let resolve!: (ok: boolean) => void;
    d.env.reach = () =>
      new Promise<boolean>((done) => {
        resolve = done;
      });
    const old = checkNet();
    expect(checkNet()).toBe(old);
    await held(async () => new Response('{}'), 'GET', 1000);
    expect(netStore.get().online).toBe(true);
    resolve(false);
    await old;
    expect(netStore.get().online).toBe(true);
    expect(d.timers.size).toBe(0);
  });

  it('ignores a probe from the previous mount without clearing the new check', async () => {
    const first = device({ browser: false, server: false });
    startNet(first.env);
    let finish!: (ok: boolean) => void;
    const second = device();
    second.env.reach = () =>
      new Promise<boolean>((done) => {
        finish = done;
      });
    startNet(second.env);
    const current = checkNet();
    await settle();
    expect(netStore.get().online).toBe(true);
    expect(checkNet()).toBe(current);
    finish(true);
    await current;
  });

  it('skips the startup manifest if a bootstrap read succeeds in data saver', async () => {
    setDataSaver(true);
    const d = device();
    startNet(d.env);
    expect(d.timers.size).toBe(1);
    await held(async () => new Response('{}'), 'GET', 1000);
    await d.tick();
    expect(d.state.probes).toBe(0);
  });

  it('tells a page waiting for the network that the device is back once per return', async () => {
    const d = device({ browser: false, server: false });
    startNet(d.env);
    await settle();
    await d.tick();
    let back = 0;
    const stop = onBackOnline(() => (back += 1));
    d.state.server = true;
    await checkNet();
    await checkNet();
    expect(back).toBe(1);
    stop();
  });
});
