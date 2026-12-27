import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setDataSaver } from '@/next/core/net/data-saver';
import { setFetch } from '@/next/core/net/http';
import { sendMessage } from '@/next/commands';
import { memoryKV, startPersistence, type KV } from '@/next/core/persist';
import { hub } from '@/next/core/realtime/hub';
import { FakeRuntime } from '@/next/core/testing/fake-runtime';
import { resetCore } from '@/next/core/testing/reset';
import { bootFake, fakeEnv, settle, useFakeTime } from '@/next/core/testing/setup';
import {
  bootNext,
  flushAppState,
  bootStore,
  ME_FIRST_SCREEN_MS,
  ME_RETRY_MS,
  pickActive,
  shutdownNext,
} from '@/next/boot';
import { connectionStore } from '@/next/stores/connection';
import { convsLoadedStore } from '@/next/stores/conversations';
import { machinesStore } from '@/next/stores/machines';
import { draftsStore, setDraft } from '@/next/stores/drafts';
import { localMeSource, meStore, type MeSource } from '@/next/stores/me';
import { messagesStore } from '@/next/stores/messages';
import type { ConvId, Machine } from '@/next/protocol/v2';

beforeEach(useFakeTime);
afterEach(() => {
  void shutdownNext();
  hub.stop();
  vi.useRealTimers();
});

describe('bootNext', () => {
  it('does not silently invent a local machine for a JSON gateway error', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    setFetch(async (url, options) =>
      url.endsWith('/machines')
        ? Response.json({ error: 'gateway' }, { status: 502 })
        : rt.fetch(url, options),
    );
    const booting = bootNext({ kv: () => memoryKV(), lastPerson: null });
    await settle();
    await vi.advanceTimersByTimeAsync(300);
    expect(await booting).toEqual({ k: 'failed', code: 'http' });
  });
  it('keeps a slow fleet request alive past ten seconds on a constrained link', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    setDataSaver(true);
    try {
      setFetch(async (url, options) => {
        if (url.endsWith('/machines')) await new Promise((resolve) => setTimeout(resolve, 12_000));
        return rt.fetch(url, options);
      });
      const booting = bootNext({
        kv: () => memoryKV(),
        lastPerson: null,
        hub: { socket: rt.socket, env: fakeEnv(), random: () => 0.5, probe: async () => 'network' },
      });
      await settle();
      await vi.advanceTimersByTimeAsync(12_500);
      expect(await booting).toEqual({ k: 'ready', machines: [rt.machineId] });
    } finally {
      setDataSaver(false);
    }
  });

  it('a runtime still starting (503) is asked for its machines again, not left failed (HRN-901)', async () => {
    const rt = new FakeRuntime();
    rt.machinesStarting = 2;
    await bootFake({ rt, start: false });
    const booting = bootNext({
      kv: () => memoryKV(),
      lastPerson: null,
      hub: { socket: rt.socket, env: fakeEnv(), random: () => 0.5, probe: async () => 'network' },
    });
    await settle();
    await vi.advanceTimersByTimeAsync(2500);
    const st = await booting;
    expect(st).toEqual({ k: 'ready', machines: [rt.machineId] });
    expect(rt.machinesStarting).toBe(0);
  });

  it('me → machines → hello → a socket per v2 machine', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const booting = bootNext({
      kv: () => memoryKV(),
      lastPerson: null,
      hub: { socket: rt.socket, env: fakeEnv(), random: () => 0.5, probe: async () => 'network' },
    });
    await settle();
    await vi.advanceTimersByTimeAsync(300);
    const st = await booting;
    await settle();
    expect(st).toEqual({ k: 'ready', machines: [rt.machineId] });
    // No /api/v2/me yet (stage E): the local stand-in answers.
    expect(meStore.get().k).toBe('ready');
    expect(machinesStore.get(rt.machineId)?.runtime).toBe('v2');
    expect(connectionStore.get(rt.machineId)?.k).toBe('live');
    expect(convsLoadedStore.has(rt.machineId)).toBe(true);
  });

  const bootWithHello = async (hello: FakeRuntime['hello']) => {
    const rt = new FakeRuntime();
    rt.hello = hello;
    await bootFake({ rt, start: false });
    const booting = bootNext({
      kv: () => memoryKV(),
      lastPerson: null,
      hub: { socket: rt.socket, env: fakeEnv(), random: () => 0.5, probe: async () => 'network' },
    });
    await settle();
    await vi.advanceTimersByTimeAsync(300);
    return { rt, st: await booting };
  };

  it('a machine that did not answer /hello is not «outdated»: it stays and its socket tries', async () => {
    const { rt, st } = await bootWithHello('network');
    expect(st).toEqual({ k: 'ready', machines: [rt.machineId] });
    // the socket's welcome then tells what the runtime is
    expect(machinesStore.get(rt.machineId)?.runtime).toBe('v2');
  });

  it('a machine that answers /hello as an older runtime is «outdated» and its socket goes', async () => {
    const { rt } = await bootWithHello('older');
    await settle();
    expect(bootStore.get()).toEqual({ k: 'ready', machines: [] });
    expect(machinesStore.get(rt.machineId)?.runtime).toBe('outdated');
    expect(hub.client(rt.machineId)).toBeUndefined();
  });

  it('opens the sockets without waiting for /hello (HRN-902)', async () => {
    const rt = new FakeRuntime();
    rt.hello = 'hang';
    await bootFake({ rt, start: false });
    const booting = bootNext({
      kv: () => memoryKV(),
      lastPerson: null,
      hub: { socket: rt.socket, env: fakeEnv(), random: () => 0.5, probe: async () => 'network' },
    });
    await settle();
    await vi.advanceTimersByTimeAsync(300);
    const st = await booting;
    await settle();
    expect(st).toEqual({ k: 'ready', machines: [rt.machineId] });
    expect(connectionStore.get(rt.machineId)?.k).toBe('live');
    expect(convsLoadedStore.has(rt.machineId)).toBe(true);
  });
});

const CONV = 'tab-k3Jx9QmZ' as ConvId;
const bootOpts = (rt: FakeRuntime, kv: (person: string) => KV, me: MeSource, lastPerson: string | null) => ({
  kv,
  me,
  lastPerson,
  hub: { socket: rt.socket, env: fakeEnv(), random: () => 0.5, probe: async () => 'network' as const },
});

/** Person a closed the page with a draft and a message that never got its answer. */
async function leaveUnsent(kvs: Map<string, ReturnType<typeof memoryKV>>) {
  const rt = new FakeRuntime();
  const { m } = await bootFake({ rt });
  const kv = memoryKV();
  kvs.set('a@x.ru', kv);
  const p = startPersistence(kv, { person: 'a@x.ru' });
  await p.ready;
  setDraft(CONV, { text: 'черновик А', attachments: [] });
  rt.hang = true;
  const id = sendMessage(m, { conversationId: CONV, text: 'письмо А' });
  await vi.advanceTimersByTimeAsync(400);
  await p.flushNow();
  // The page is closed while the send has no answer; here its attempt ends at cmdTimeoutMs.
  await vi.advanceTimersByTimeAsync(12000);
  p.stop();
  hub.stop();
  resetCore();
  return id;
}

describe('whose data the page keeps', () => {
  it('starts the outbox only after me, and only for the person it was written for', async () => {
    const kvs = new Map<string, ReturnType<typeof memoryKV>>();
    const id = await leaveUnsent(kvs);
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const openKV = (person: string) => {
      if (!kvs.has(person)) kvs.set(person, memoryKV());
      return kvs.get(person)!;
    };
    let release!: (s: Awaited<ReturnType<MeSource['load']>>) => void;
    const me: MeSource = {
      load: () => new Promise((r) => (release = r)),
      patch: async () => ({ r: 'failed' }),
    };
    const booting = bootNext(bootOpts(rt, openKV, me, 'a@x.ru'));
    await vi.advanceTimersByTimeAsync(400);
    // The cache of the last person draws, but nothing of their outbox is back or sent while me is unknown.
    expect(draftsStore.get(CONV)?.text).toBe('черновик А');
    expect(messagesStore.has(id)).toBe(false);
    expect(rt.commands).toHaveLength(0);
    release(await localMeSource({ email: 'a@x.ru' }).load());
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    await settle();
    expect(messagesStore.get(id)).toBeDefined();
    expect(rt.commands.filter((c) => c.op === 'send' && c.body.opId === id).length).toBeGreaterThanOrEqual(1);
  });

  it('is a clean start for another person: no draft, no outbox, nothing sent in the old name', async () => {
    const kvs = new Map<string, ReturnType<typeof memoryKV>>();
    const id = await leaveUnsent(kvs);
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const opened: string[] = [];
    const openKV = (person: string) => {
      opened.push(person);
      if (!kvs.has(person)) kvs.set(person, memoryKV());
      return kvs.get(person)!;
    };
    const booting = bootNext(bootOpts(rt, openKV, localMeSource({ email: 'b@x.ru' }), 'a@x.ru'));
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    await settle();
    expect(opened).toEqual(['a@x.ru', 'b@x.ru']);
    expect(draftsStore.has(CONV)).toBe(false);
    expect(messagesStore.has(id)).toBe(false);
    expect(rt.commands.filter((c) => c.op === 'send')).toHaveLength(0);
    // Person a's own database still has their message for the next time they sign in.
    expect(kvs.get('a@x.ru')!.dump().outbox.has(id)).toBe(true);
    expect(kvs.get('b@x.ru')!.dump().outbox.size).toBe(0);
  });

  it('a me that failed is asked again: the page is ready meanwhile and the outbox starts once me answers (GitHub #29)', async () => {
    const kvs = new Map<string, ReturnType<typeof memoryKV>>();
    const id = await leaveUnsent(kvs);
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const openKV = (person: string) => {
      if (!kvs.has(person)) kvs.set(person, memoryKV());
      return kvs.get(person)!;
    };
    const good = localMeSource({ email: 'a@x.ru' });
    let answers = 0;
    const me: MeSource = {
      // A runtime restarting mid-upgrade: a broken reply, then a refused connection, then the record.
      load: async () => {
        answers += 1;
        if (answers === 1) throw new TypeError("Cannot read properties of undefined (reading 'density')");
        if (answers === 2) return { k: 'failed', code: 'network' };
        return good.load();
      },
      patch: good.patch,
    };
    const booting = bootNext(bootOpts(rt, openKV, me, 'a@x.ru'));
    await vi.advanceTimersByTimeAsync(400);
    const st = await booting;
    expect(st).toEqual({ k: 'ready', machines: [rt.machineId] });
    expect(meStore.get()).toEqual({ k: 'failed', code: 'http' });
    expect(rt.commands.filter((c) => c.op === 'send')).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(ME_RETRY_MS[0] + ME_RETRY_MS[1] + 100);
    await settle();
    await vi.advanceTimersByTimeAsync(400);
    await settle();
    expect(answers).toBe(3);
    expect(meStore.get().k).toBe('ready');
    expect(messagesStore.get(id)).toBeDefined();
    expect(rt.commands.filter((c) => c.op === 'send' && c.body.opId === id).length).toBeGreaterThanOrEqual(1);
  });

  it('a me the home machine holds back does not hold the first screen, and is taken when it comes (HRN-879)', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const good = localMeSource({ email: 'a@x.ru' });
    // A home machine whose agent keeps its link while its runtime hangs: me answers after 10 s.
    const me: MeSource = {
      load: () => new Promise((resolve) => setTimeout(() => resolve(good.load()), 10_000)),
      patch: good.patch,
    };
    let ready = false;
    const booting = bootNext(bootOpts(rt, () => memoryKV(), me, null)).then((st) => {
      ready = true;
      return st;
    });
    await vi.advanceTimersByTimeAsync(ME_FIRST_SCREEN_MS + 400);
    expect(ready).toBe(true);
    expect(await booting).toEqual({ k: 'ready', machines: [rt.machineId] });
    expect(meStore.get().k).toBe('loading');
    const socket = hub.client(rt.machineId);
    expect(socket).toBeDefined();
    await vi.advanceTimersByTimeAsync(10_000);
    await settle();
    expect(meStore.get().k).toBe('ready');
    expect(hub.client(rt.machineId)).toBe(socket);
    expect(machinesStore.get(rt.machineId)?.runtime).toBe('v2');
    expect(connectionStore.get(rt.machineId)?.k).toBe('live');
  });

  it('does not persist another account’s fleet, library or draft while the hint is unconfirmed', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const old = memoryKV();
    const next = memoryKV();
    const original = [{ ...rt.machine, name: 'cached' }];
    await old.set('reads', 'machines', original);
    await old.set('drafts', CONV, { text: 'original', attachments: [] });
    const good = localMeSource({ email: 'b@example.com' });
    let release!: () => void;
    const wait = new Promise<void>((resolve) => {
      release = resolve;
    });
    const me: MeSource = {
      load: async () => {
        await wait;
        return good.load();
      },
      patch: good.patch,
    };
    const booting = bootNext(bootOpts(rt, (p) => (p === 'a@example.com' ? old : next), me, 'a@example.com'));
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    const { putLibraryView } = await import('@/next/stores/library-views');
    putLibraryView(rt.machineId, { from: 'machine', designs: ['new'], layout: null });
    setDraft(CONV, { text: 'unconfirmed', attachments: [] });
    await vi.advanceTimersByTimeAsync(6000);
    await flushAppState();
    expect(await old.get('reads', 'machines')).toEqual(original);
    expect(await old.get('drafts', CONV)).toMatchObject({ text: 'original' });
    expect(old.dump().library.size).toBe(0);
    expect(old.dump().convs.size).toBe(0);
    release();
    await vi.advanceTimersByTimeAsync(400);
    expect(draftsStore.has(CONV)).toBe(false);
    expect(next.dump().drafts.has(CONV)).toBe(false);
  });

  it('keeps edits through a temporary me failure and saves them when the hinted owner returns', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const db = memoryKV();
    await db.set('drafts', CONV, { text: 'saved', attachments: [] });
    await db.set('reads', 'machines', [rt.machine]);
    const good = localMeSource({ email: 'a@example.com' });
    let attempts = 0;
    const me: MeSource = {
      load: async () => (++attempts === 1 ? { k: 'failed', code: 'network' } : good.load()),
      patch: good.patch,
    };
    const booting = bootNext(bootOpts(rt, () => db, me, 'a@example.com'));
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    setDraft(CONV, { text: 'edited offline', attachments: [] });
    await vi.advanceTimersByTimeAsync(350);
    await flushAppState();
    expect(await db.get('drafts', CONV)).toMatchObject({ text: 'saved' });
    await vi.advanceTimersByTimeAsync(500);
    await flushAppState();
    expect(await db.get('drafts', CONV)).toMatchObject({ text: 'edited offline' });
  });

  it.each([
    ['edit', 100],
    ['clear', 100],
    ['edit', ME_FIRST_SCREEN_MS + 400],
    ['clear', ME_FIRST_SCREEN_MS + 400],
  ] as const)(
    'keeps a pre-identity draft %s on a deep link after %d ms without a hint',
    async (action, delay) => {
      const rt = new FakeRuntime();
      await bootFake({ rt, start: false });
      const db = memoryKV();
      await db.set('drafts', CONV, { text: 'stale', attachments: [] });
      const good = localMeSource({ email: 'a@example.com' });
      let release!: () => void;
      const wait = new Promise<void>((resolve) => {
        release = resolve;
      });
      const me: MeSource = {
        load: async () => {
          await wait;
          return good.load();
        },
        patch: good.patch,
      };
      const booting = bootNext(bootOpts(rt, () => db, me, null));
      await vi.advanceTimersByTimeAsync(delay);
      // The central history can draw the chat and mount its channel while
      // boot is waiting for /me and before it processes the fleet.
      expect(bootStore.get().k).toBe(delay < ME_FIRST_SCREEN_MS ? 'starting' : 'ready');
      const close = hub.openConversation(rt.machineId, CONV);
      const client = hub.client(rt.machineId);
      await settle();
      setDraft(CONV, { text: 'typed', attachments: [] });
      await settle();
      if (action === 'clear') draftsStore.delete(CONV);
      await settle();
      release();
      await vi.advanceTimersByTimeAsync(500);
      await booting;
      expect(hub.client(rt.machineId)).toBe(client);
      expect(hub.client(rt.machineId)?.isSubscribed(`conv:${CONV}`)).toBe(true);
      await flushAppState();
      const text = action === 'clear' ? undefined : 'typed';
      expect(draftsStore.get(CONV)?.text).toBe(text);
      expect((await db.get<{ text: string }>('drafts', CONV))?.text).toBe(text);
      close();
    },
  );

  it('restarts through a temporary failure and standalone 404 after replacing the hinted owner', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const db = memoryKV();
    await db.set('reads', 'machines', [rt.machine]);
    let calls = 0;
    setFetch(async (url, init) => {
      if (!url.endsWith('/machines')) return rt.fetch(url, init);
      calls++;
      if (calls === 1) return Response.json([rt.machine]);
      return new Response('unavailable', { status: calls === 2 ? 502 : 404 });
    });
    let release!: () => void;
    const wait = new Promise<void>((resolve) => {
      release = resolve;
    });
    const good = localMeSource({ email: 'b@example.com' });
    const me: MeSource = {
      load: async () => {
        await wait;
        return good.load();
      },
      patch: good.patch,
    };
    const booting = bootNext(
      bootOpts(rt, (p) => (p === 'a@example.com' ? db : memoryKV()), me, 'a@example.com'),
    );
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    release();
    await vi.advanceTimersByTimeAsync(1500);
    expect(calls).toBe(3);
    expect(bootStore.get()).toEqual({ k: 'ready', machines: ['local'] });
    expect(hub.client('local')).toBeDefined();
  });

  it('restarts the live fleet when a cached identity is replaced after the first screen', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const old = memoryKV();
    const fresh = memoryKV();
    await old.set('reads', 'machines', [{ ...rt.machine, name: 'cached' }]);
    const good = localMeSource({ email: 'b@example.com' });
    let confirm!: () => void;
    const me: MeSource = {
      load: () => new Promise((resolve) => (confirm = () => resolve(good.load()))),
      patch: good.patch,
    };
    const booting = bootNext(bootOpts(rt, (p) => (p === 'a@example.com' ? old : fresh), me, 'a@example.com'));
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    const before = hub.client(rt.machineId);
    expect(before).toBeDefined();
    confirm();
    await vi.advanceTimersByTimeAsync(400);
    expect(bootStore.get()).toEqual({ k: 'ready', machines: [rt.machineId] });
    expect(hub.client(rt.machineId)).toBeDefined();
    expect(hub.client(rt.machineId)).not.toBe(before);
    expect(connectionStore.get(rt.machineId)?.k).toBe('live');
  });

  it('retires sends before waiting for a slow last draft write', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const kv = memoryKV();
    let release!: () => void;
    const pending = new Promise<void>((resolve) => (release = resolve));
    let flushing = false;
    const slow: KV = {
      ...kv,
      set: async (area, key, value) => {
        if (area === 'drafts') {
          flushing = true;
          await pending;
        }
        await kv.set(area, key, value);
      },
    };
    const booting = bootNext(bootOpts(rt, () => slow, localMeSource(), null));
    await vi.advanceTimersByTimeAsync(500);
    await booting;
    rt.latencyMs = 200;
    rt.gatewayErrors = 1;
    sendMessage(rt.machineId, { conversationId: CONV, text: 'first' });
    sendMessage(rt.machineId, { conversationId: CONV, text: 'second' });
    setDraft(CONV, { text: 'last draft', attachments: [] });
    await settle();
    const closing = shutdownNext();
    try {
      expect(flushing).toBe(true);
      await vi.advanceTimersByTimeAsync(2000);
      expect(rt.gatewayErrors).toBe(0);
      expect(rt.commands.filter((c) => c.op === 'send')).toHaveLength(0);
    } finally {
      release();
      await closing;
    }
    expect(kv.dump().drafts.get(CONV)).toMatchObject({ text: 'last draft' });
  });

  it('does not resume boot or start the outbox after a slow cache is closed', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const kv = memoryKV();
    let release!: () => void;
    const hold = new Promise<void>((resolve) => (release = resolve));
    const slow: KV = {
      ...kv,
      all: async (area) => {
        await hold;
        return kv.all(area);
      },
    };
    const me = localMeSource();
    const load = vi.spyOn(me, 'load');
    const booting = bootNext(bootOpts(rt, () => slow, me, 'local'));
    await shutdownNext();
    release();
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    expect(load).not.toHaveBeenCalled();
    expect(bootStore.get().k).toBe('starting');
    expect(hub.client(rt.machineId)).toBeUndefined();
  });

  it('draws the machines and me the last page read before me answers, and keeps the live ones (HRN-1758)', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const kv = memoryKV();
    await kv.set('reads', 'machines', [
      {
        id: rt.machineId,
        name: 'kept',
        host: '',
        reach: 'online',
        lastSeenAt: null,
        runtime: null,
        agents: [],
      },
    ]);
    await kv.set('reads', 'me', {
      email: 'a@x.ru',
      name: 'Kept Name',
      settings: ((await localMeSource({ email: 'a@x.ru' }).load()) as { me: { settings: unknown } }).me
        .settings,
      rev: 1,
    });
    const good = localMeSource({ email: 'a@x.ru' });
    const me: MeSource = {
      load: () => new Promise((resolve) => setTimeout(() => resolve(good.load()), 10_000)),
      patch: good.patch,
    };
    let ready = false;
    const booting = bootNext(bootOpts(rt, () => kv, me, 'a@x.ru')).then((st) => {
      ready = true;
      return st;
    });
    await vi.advanceTimersByTimeAsync(400);
    expect(ready).toBe(true);
    expect(await booting).toEqual({ k: 'ready', machines: [rt.machineId] });
    const shown = meStore.get();
    expect(shown.k === 'ready' && shown.me.name).toBe('Kept Name');
    await vi.advanceTimersByTimeAsync(10_000);
    await settle();
    const live = meStore.get();
    expect(live.k === 'ready' && live.me.name).not.toBe('Kept Name');
  });

  it('a me retry that hears 401 is the sign-in screen, not a local success', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    let answers = 0;
    const me: MeSource = {
      load: async () => (++answers === 1 ? { k: 'failed', code: 'timeout' } : { k: 'signed-out' }),
      patch: async () => ({ r: 'failed' }),
    };
    const booting = bootNext(bootOpts(rt, () => memoryKV(), me, null));
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    await vi.advanceTimersByTimeAsync(ME_RETRY_MS[0] + 100);
    await settle();
    expect(meStore.get().k).toBe('signed-out');
  });

  it('empties the stores when the page lets the person go', async () => {
    const rt = new FakeRuntime();
    await bootFake({ rt, start: false });
    const booting = bootNext(bootOpts(rt, () => memoryKV(), localMeSource({ email: 'a@x.ru' }), null));
    await vi.advanceTimersByTimeAsync(400);
    await booting;
    await settle();
    setDraft(CONV, { text: 'x', attachments: [] });
    expect(machinesStore.size).toBeGreaterThan(0);
    await shutdownNext();
    expect(draftsStore.size).toBe(0);
    expect(machinesStore.size).toBe(0);
    expect(meStore.get().k).toBe('loading');
  });
});

describe('the machine the page opens on (#57)', () => {
  const m = (id: string, mine?: boolean) => ({ id, mine }) as unknown as Machine;
  it("is the person's pick, else their first own machine, not one they only administer", () => {
    expect(pickActive([m('theirs', false), m('mine', true)], null)).toBe('mine');
    expect(pickActive([m('theirs', false), m('mine', true)], 'theirs')).toBe('theirs');
    expect(pickActive([m('a'), m('b')], null)).toBe('a');
    expect(pickActive([m('theirs', false)], null)).toBe('theirs');
    expect(pickActive([], null)).toBeNull();
  });
});
