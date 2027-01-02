import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setDataSaver } from '@/next/core/net/data-saver';
import { netStore, startNet, stopNet } from '@/next/offline/net';
import { forgetResume, resumeOf } from '@/next/core/realtime/cursors';
import { asOffline, centralStore } from '@/next/stores/central';
import { setFetch } from '@/next/core/net/http';
import { veilConversation } from '@/next/stores/conversation-merge';
import { hub } from '@/next/core/realtime/hub';
import {
  BACKOFF_MS,
  DEAD_MS,
  QUICK_AFTER_LIVE_MS,
  QUICK_RETRY_MS,
  STALE_MS,
  SUB_RETRY_MS,
  UNREADABLE_FRAMES_PER_CHANNEL,
} from '@/next/core/realtime/client';
import { fixture, FakeRuntime, type FakeSocket } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { connectionStore, secondsToRetry } from '@/next/stores/connection';
import { entryStore, feedStore, key, turnStore } from '@/next/stores/conversation';
import { conversationsStore } from '@/next/stores/conversations';
import { machineLoadStore, machinesStore } from '@/next/stores/machines';
import { holdConversation, MEMORY_CHATS, resetCache, touchConversation } from '@/next/stores/cache';
import type { ClientFrame, ConvEvent, ConvId, ConvSnapshot, Entry } from '@/next/protocol/v2';

const CONV = 'tab-k3Jx9QmZ' as ConvId;
const CH = `conv:${CONV}` as const;
const TURN = 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f10#0';

const ev = <T = ConvEvent>(name: string) => fixture<{ e: T }>(name).e;

/** A new step of the live turn with an id the snapshot does not have. */
const step = (n: number): ConvEvent => {
  const e = ev<Extract<ConvEvent, { type: 'step' }>>('ev.step');
  return { ...e, entry: { ...e.entry, id: `x:${30000 + n}#0`, at: e.entry.at + n } as Entry, counts: null };
};

const conn = (m: string) => connectionStore.get(m)!;
const subs = (s: FakeSocket) => s.sent.filter((f): f is Extract<ClientFrame, { f: 'sub' }> => f.f === 'sub');
const lastSocket = (rt: FakeRuntime) => rt.opened[rt.opened.length - 1];
const turnEntries = () => turnStore.get(key(CONV, TURN))?.entryIds ?? [];

beforeEach(useFakeTime);
afterEach(() => {
  hub.stop();
  vi.useRealTimers();
});

describe('RealtimeClient', () => {
  it.each(['live', 'waiting'] as const)(
    'resubscribes still-open %s readers when a machine rejoins',
    async (phase) => {
      const { m, rt } = await bootFake();
      if (phase === 'waiting') {
        centralStore.set({
          enabled: true,
          on: new Set([m]),
          off: new Set(),
          moved: new Set(),
          names: new Map(),
        });
        machinesStore.patch(m, (v) => v && { ...v, features: ['snapshot-after'] });
        setFetch((url, init) => {
          if (!url.includes('/history/conversations/')) return rt.fetch(url, init);
          return new Promise((_, reject) => {
            init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
          });
        });
      }
      const first = hub.openConversation(m, CONV);
      const second = hub.openConversation(m, CONV);
      await settle();
      expect(hub.client(m)?.isSubscribed(CH)).toBe(phase === 'live');
      hub.drop(m, null);
      hub.add(m, m);
      await settle();
      expect(subs(lastSocket(rt)).filter((s) => s.ch === CH)).toHaveLength(1);
      expect(hub.client(m)?.isSubscribed(CH)).toBe(true);
      first();
      first();
      expect(hub.client(m)?.isSubscribed(CH)).toBe(true);
      second();
      expect(hub.client(m)?.isSubscribed(CH)).toBe(false);
      hub.drop(m, null);
      hub.add(m, m);
      await settle();
      expect(hub.client(m)?.isSubscribed(CH)).toBe(false);
    },
  );

  it('does not re-open an unauthorized socket on visibility changes or online notifications', async () => {
    const { rt, m, env } = await bootFake();
    lastSocket(rt).deliver({ f: 'error', code: 'unauthorized' });
    expect(conn(m)).toMatchObject({ k: 'offline', cause: 'unauthorized' });
    for (let i = 0; i < 5; i++) {
      env.fire('online');
      env.fire('visible');
    }
    await settle();
    expect(rt.opened).toHaveLength(1);
    hub.reconnectNow(m);
    await settle();
    expect(rt.opened).toHaveLength(2);
  });

  it('ignores a late refusal of a channel that is no longer held', async () => {
    const { rt, m } = await bootFake();
    const release = hub.openConversation(m, CONV);
    await settle();
    release();
    const kept = feedStore.get(CONV);
    lastSocket(rt).deliver({ f: 'error', ch: CH, code: 'not-found' });
    await vi.advanceTimersByTimeAsync(SUB_RETRY_MS[0] + 1);
    expect(feedStore.get(CONV)).toBe(kept);
    expect(subs(lastSocket(rt)).filter((f) => f.ch === CH)).toHaveLength(1);
  });

  it('does not rewind the sequence or the current turn on a late snapshot from an earlier subscription', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    const before = fixture<{ data: ConvSnapshot }>('snapshot.conv');
    const seq = rt.emit(CH, step(1));
    const shown = feedStore.get(CONV);
    lastSocket(rt).deliver({ f: 'snapshot', ch: CH, seq: seq - 1, mode: 'replace', data: before.data });
    expect(feedStore.get(CONV)).toBe(shown);
    expect(resumeOf(m, CH).cursor?.seq).toBe(seq);
    rt.emit(CH, step(2));
    expect(subs(lastSocket(rt)).filter((f) => f.ch === CH)).toHaveLength(1);
    expect(turnEntries()).toContain('x:30002#0');
  });

  it('resumes a rewound transcript at its actual tail and forgets a removed tail', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    const newer = step(3);
    const older = step(2);
    if (older.type !== 'step') throw new Error('step fixture');
    rt.emit(CH, newer);
    rt.emit(CH, { type: 'feed_reset', turns: [], entries: [older.entry], beforeTurnId: null });
    expect(resumeOf(m, CH).lastEntryId).toBe(older.entry.id);
    rt.emit(CH, { type: 'feed_reset', turns: [], entries: [], beforeTurnId: null });
    expect(resumeOf(m, CH).lastEntryId).toBeNull();
    expect(resumeOf(m, CH).cursor?.seq).toBe(3);
    hub.reconnectNow(m);
    await settle();
    const request = subs(lastSocket(rt)).find((f) => f.ch === CH);
    expect(request?.afterSeq).toBe(3);
    expect(request?.afterEntryId).toBeUndefined();
  });

  it('never evicts the new session’s open chat on a late release of the previous one', async () => {
    const { m } = await bootFake();
    const old = holdConversation(CONV);
    resetCache();
    const close = hub.openConversation(m, CONV);
    await settle();
    old();
    for (let i = 0; i < MEMORY_CHATS; i++) touchConversation(`tab-other-${i}`);
    expect(feedStore.get(CONV)?.loaded).toBe(true);
    close();
    expect(feedStore.has(CONV)).toBe(false);
  });

  it('retires load watchers when a machine leaves, without downgrading a replacement watcher', async () => {
    const { rt, m } = await bootFake();
    hub.setActive(null);
    const old = hub.watchLoad(m);
    const load = { at: 1, cpu: 0.2, memUsed: 1, memTotal: 2, diskFree: 3, diskTotal: 4, busyAgents: 0 };
    machineLoadStore.set(m, load);
    hub.drop(m, null);
    expect(machineLoadStore.has(m)).toBe(false);
    const current = hub.watchLoad(m);
    await settle();
    const socket = lastSocket(rt);
    const machineSubs = () => subs(socket).filter((f) => f.ch === 'machine');
    expect(machineSubs().at(-1)?.opts?.load).toBe(true);
    const count = machineSubs().length;
    old();
    old();
    hub.setActive(m);
    hub.setActive(null);
    expect(machineSubs()).toHaveLength(count);
    current();
    current();
    expect(machineSubs()).toHaveLength(count + 1);
    machineLoadStore.set(m, load);
    hub.stop();
    expect(machineLoadStore.has(m)).toBe(false);
  });

  it('says hello with the device and subscribes machine and convs on welcome', async () => {
    const { rt, m } = await bootFake();
    const s = lastSocket(rt);
    expect(s.sent[0]).toMatchObject({ f: 'hello', proto: 2, app: 'next/0.1.0' });
    expect((s.sent[0] as { device: string }).device).toMatch(/^dev-/);
    expect(
      subs(s)
        .map((f) => f.ch)
        .sort(),
    ).toEqual(['convs', 'machine']);
    expect(conn(m).k).toBe('live');
    expect(conversationsStore.size).toBe(10);
  });

  it('receiving a frame clears offline and a second online event leaves a slow handshake alone', async () => {
    setDataSaver(true);
    const { rt, m, env } = await bootFake({ start: false });
    const before = netStore.get();
    startNet({
      browserOnline: () => false,
      reach: async () => false,
      now: Date.now,
      setTimeout,
      clearTimeout: (h) => clearTimeout(h as ReturnType<typeof setTimeout>),
      on: () => () => {},
    });
    try {
      await vi.advanceTimersByTimeAsync(5000);
      expect(netStore.get().online).toBe(false);
      hub.start([m], m);
      env.fire('online');
      await settle();
      expect(rt.opened).toHaveLength(1);
      expect(lastSocket(rt).url).toContain('&saveData=1');
      expect(netStore.get().online).toBe(true);
      rt.silence();
      await vi.advanceTimersByTimeAsync(STALE_MS + 1000);
      expect(conn(m).k).toBe('live');
      await vi.advanceTimersByTimeAsync(9000);
      expect(conn(m).k).toBe('stale');
      setDataSaver(false);
      hub.reconnectNow(m);
      await settle();
      expect(lastSocket(rt).url).not.toContain('saveData');
    } finally {
      stopNet();
      netStore.set(before);
      setDataSaver(false);
    }
  });

  it('goes live → stale → offline → live with the feed kept, resuming by afterSeq', async () => {
    const { rt, m } = await bootFake();
    const release = hub.openConversation(m, CONV);
    await settle();
    rt.emit(CH, step(1));
    expect(turnEntries()).toContain('x:30001#0');
    const kept = entryStore.get(key(CONV, 'x:30001#0'));
    const rowsBefore = feedStore.get(CONV)!.rows;

    rt.silence();
    await vi.advanceTimersByTimeAsync(STALE_MS);
    expect(conn(m).k).toBe('stale');

    rt.down = true;
    rt.emit(CH, step(2)); // the page misses these
    rt.emit(CH, step(3));
    await vi.advanceTimersByTimeAsync(DEAD_MS - STALE_MS);
    await settle();
    const off = conn(m);
    expect(off.k).toBe('offline');
    expect(secondsToRetry(off, Date.now())).toBe(BACKOFF_MS[0] / 1000);

    rt.down = false;
    await vi.advanceTimersByTimeAsync(BACKOFF_MS[0]);
    await settle();
    expect(conn(m).k).toBe('live');

    const resume = subs(lastSocket(rt)).find((f) => f.ch === CH)!;
    expect(resume).toMatchObject({ epoch: rt.epoch, afterSeq: 1 });
    expect(turnEntries()).toEqual(expect.arrayContaining(['x:30001#0', 'x:30002#0', 'x:30003#0']));
    // No reload: the objects already on the page are the same objects.
    expect(entryStore.get(key(CONV, 'x:30001#0'))).toBe(kept);
    expect(feedStore.get(CONV)!.rows).toBe(rowsBefore);
    release();
  });

  it('restores a veiled list and replaced feed on the same epoch without waiting for another event', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    rt.emit(CH, step(1));
    const original = conversationsStore.get(CONV)!;
    rt.dropAll();
    veilConversation(CONV, asOffline);
    forgetResume(m, 'convs');
    forgetResume(m, CH);
    await vi.advanceTimersByTimeAsync(BACKOFF_MS[0]);
    const sent = subs(lastSocket(rt));
    expect(sent.find((f) => f.ch === CH)).toEqual({ f: 'sub', ch: CH });
    expect(sent.find((f) => f.ch === 'convs')).toEqual({ f: 'sub', ch: 'convs' });
    expect(sent.find((f) => f.ch === 'machine')).toHaveProperty('afterSeq');
    expect(conversationsStore.get(CONV)).toMatchObject({ state: original.state, queue: original.queue });
  });

  it('repairs a forgotten list when a stalled socket wakes without a new welcome', async () => {
    const { rt, m } = await bootFake();
    const s = lastSocket(rt);
    rt.silence();
    await vi.advanceTimersByTimeAsync(STALE_MS);
    expect(conn(m).k).toBe('stale');
    forgetResume(m, 'convs');
    s.silent = false;
    s.deliver({ f: 'pong', t: 1 });
    expect(conn(m).k).toBe('live');
    expect(subs(s).slice(2)).toEqual([{ f: 'sub', ch: 'convs' }]);
  });

  it('honours a resnapshot requested while the link was down', async () => {
    const { rt, m } = await bootFake();
    rt.dropAll();
    hub.client(m)!.resnapshot('convs');
    await vi.advanceTimersByTimeAsync(BACKOFF_MS[0]);
    expect(subs(lastSocket(rt)).find((f) => f.ch === 'convs')).toEqual({ f: 'sub', ch: 'convs' });
  });

  it('does not release a replacement subscription from an old screen', async () => {
    const { rt, m } = await bootFake();
    const first = hub.openConversation(m, CONV);
    lastSocket(rt).deliver({ f: 'error', ch: CH, code: 'bad-channel' });
    const second = hub.openConversation(m, CONV);
    first();
    expect(hub.client(m)!.isSubscribed(CH)).toBe(true);
    second();
    expect(hub.client(m)!.isSubscribed(CH)).toBe(false);
  });

  it('backs off 3 → 6 → 12 → 20 → 20 s with ±20 % jitter, and welcome resets it', async () => {
    const rt = new FakeRuntime();
    rt.down = true;
    const { m } = await bootFake({ rt });
    const delays: number[] = [];
    for (let i = 0; i < 5; i += 1) {
      const c = conn(m);
      expect(c.k).toBe('offline');
      const wait = (c as { retryAt: number }).retryAt - Date.now();
      delays.push(wait);
      await vi.advanceTimersByTimeAsync(wait);
      await settle();
    }
    expect(delays).toEqual([3000, 6000, 12000, 20000, 20000]);

    rt.down = false;
    await vi.advanceTimersByTimeAsync((conn(m) as { retryAt: number }).retryAt - Date.now());
    await settle();
    expect(conn(m).k).toBe('live');
    rt.down = true;
    rt.dropAll();
    await settle();
    expect((conn(m) as { retryAt: number }).retryAt - Date.now()).toBe(3000);
  });

  it('tries a socket that was live again within a second, as connecting, then backs off as always', async () => {
    const { rt, m } = await bootFake();
    await vi.advanceTimersByTimeAsync(QUICK_AFTER_LIVE_MS);
    rt.dropAll(); // a hub replica moving its machines
    await settle();
    expect(conn(m).k).toBe('connecting');
    await vi.advanceTimersByTimeAsync(QUICK_RETRY_MS);
    await settle();
    expect(conn(m).k).toBe('live');

    await vi.advanceTimersByTimeAsync(QUICK_AFTER_LIVE_MS);
    rt.down = true;
    rt.dropAll();
    await settle();
    expect(conn(m).k).toBe('connecting');
    await vi.advanceTimersByTimeAsync(QUICK_RETRY_MS);
    await settle();
    expect(conn(m).k).toBe('offline');
    expect((conn(m) as { retryAt: number }).retryAt - Date.now()).toBe(BACKOFF_MS[0]);
  });

  it('jitters within ±20 %', async () => {
    const rt = new FakeRuntime();
    rt.down = true;
    const { m } = await bootFake({ rt, start: false });
    hub.configure({ socket: rt.socket, random: () => 0, probe: async () => 'network' });
    hub.start([m], m);
    await settle();
    expect((conn(m) as { retryAt: number }).retryAt - Date.now()).toBe(2400);
  });

  it('reconnects at once on online, on visible and on «Сейчас»', async () => {
    const rt = new FakeRuntime();
    rt.down = true;
    const { m, env } = await bootFake({ rt });
    expect(conn(m).k).toBe('offline');
    rt.down = false;
    env.fire('online');
    await settle();
    expect(conn(m).k).toBe('live');

    rt.down = true;
    rt.dropAll();
    await settle();
    rt.down = false;
    env.fire('visible');
    await settle();
    expect(conn(m).k).toBe('live');

    rt.down = true;
    rt.dropAll();
    await settle();
    rt.down = false;
    hub.reconnectNow(m);
    await settle();
    expect(conn(m).k).toBe('live');
  });

  it('after a restart resumes by afterEntryId: a snapshot after the cursor, rows kept', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    const before = entryStore.get(key(CONV, 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f11#0'));
    rt.restart('ep-after-restart');
    await vi.advanceTimersByTimeAsync(BACKOFF_MS[0]);
    await settle();
    const resume = subs(lastSocket(rt)).find((f) => f.ch === CH)!;
    expect(resume.afterEntryId).toBe(rt.lastEntryId(CONV));
    expect(resume.epoch).toBe('ep-01JB7Q0000');
    expect(entryStore.get(key(CONV, 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f11#0'))).toBe(before);
    // Events of the new epoch apply from the snapshot's seq on.
    rt.emit(CH, step(9));
    expect(turnEntries()).toContain('x:30009#0');
  });

  it('takes a full snapshot when the runtime does not know the cursor, merging by id', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    const before = entryStore.get(key(CONV, 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f11#0'));
    // The ring lost everything and the transcript has no such entry: only a replace can answer.
    rt.convs.get(CONV)!.entries = rt.convs.get(CONV)!.entries.filter((e) => e.id !== rt.lastEntryId(CONV));
    rt.ringSize = 0;
    rt.emit(CH, step(1));
    rt.emit(CH, step(2));
    rt.restart('ep-other');
    await vi.advanceTimersByTimeAsync(BACKOFF_MS[0]);
    await settle();
    expect(conn(m).k).toBe('live');
    expect(entryStore.get(key(CONV, 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f11#0'))).toBe(before);
    expect(feedStore.get(CONV)!.source).toBe('live');
  });

  it('drops events at or below the snapshot seq and re-subscribes on a gap', async () => {
    const { rt, m } = await bootFake();
    rt.ring(CH).seq = 40;
    hub.openConversation(m, CONV);
    await settle();
    const s = lastSocket(rt);
    // At or below the snapshot: already in it.
    s.deliver({ f: 'ev', ch: CH, seq: 40, e: step(1) });
    expect(turnEntries()).not.toContain('x:30001#0');
    // A gap: 41 never came. The page does not apply 42 out of order; it asks again from 40, and the runtime —
    // its ring lacks 41 — answers with a snapshot that has the step.
    rt.skip(CH);
    const delivered: string[] = [];
    const on = s.onmessage!;
    s.onmessage = (m) => {
      delivered.push(JSON.parse(String(m.data)).f);
      on(m);
    };
    rt.emit(CH, step(2));
    const resub = subs(s).filter((f) => f.ch === CH);
    expect(resub).toHaveLength(2);
    expect(resub[1]).toMatchObject({ epoch: rt.epoch, afterSeq: 40 });
    expect(delivered).toEqual(['ev', 'snapshot']);
    expect(turnEntries()).toContain('x:30002#0');
  });

  it('a held chat the runtime refused (a snapshot past its budget) is asked for again, its frames come back', async () => {
    const { rt, m } = await bootFake();
    const release = hub.openConversation(m, CONV);
    await settle();
    const s = lastSocket(rt);
    const before = subs(s).filter((f) => f.ch === CH).length;
    s.deliver({ f: 'error', ch: CH, code: 'not-found' });
    await settle();
    await vi.advanceTimersByTimeAsync(SUB_RETRY_MS[0]);
    await settle();
    expect(subs(s).filter((f) => f.ch === CH).length).toBe(before + 1);
    rt.emit(CH, step(7));
    expect(turnEntries()).toContain('x:30007#0');
    // A released channel is not asked for again.
    release();
    s.deliver({ f: 'error', ch: CH, code: 'not-found' });
    await vi.advanceTimersByTimeAsync(SUB_RETRY_MS[SUB_RETRY_MS.length - 1]);
    expect(subs(s).filter((f) => f.ch === CH).length).toBe(before + 1);
  });

  it('an unreadable frame of a chat asks for its snapshot whole instead of closing the socket (GitHub #118)', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    const s = lastSocket(rt);
    const sockets = rt.opened.length;
    const before = subs(s).filter((f) => f.ch === CH).length;
    // A turn_finished with a live turn: the page's schema refuses it.
    const bad = ev<Extract<ConvEvent, { type: 'turn_finished' }>>('ev.turn_finished');
    rt.emit(CH, { ...bad, turn: { ...bad.turn, status: 'live' } } as unknown as ConvEvent);
    await settle();
    const again = subs(s).filter((f) => f.ch === CH);
    expect(again).toHaveLength(before + 1);
    // Whole, not a replay from before the frame that would bring it back.
    expect(again.at(-1)).not.toHaveProperty('afterSeq');
    expect(s.closed).toBe(false);
    expect(rt.opened.length).toBe(sockets);
    expect(conn(m).k).toBe('live');
    rt.emit(CH, step(11));
    expect(turnEntries()).toContain('x:30011#0');
  });

  it('starts the socket over when one channel keeps sending frames the page cannot read', async () => {
    const { rt, m } = await bootFake();
    hub.openConversation(m, CONV);
    await settle();
    const s = lastSocket(rt);
    const bad = ev<Extract<ConvEvent, { type: 'turn_finished' }>>('ev.turn_finished');
    for (let i = 0; i <= UNREADABLE_FRAMES_PER_CHANNEL; i += 1) {
      s.deliver({
        f: 'ev',
        ch: CH,
        seq: 1000 + i,
        e: { ...bad, turn: { ...bad.turn, status: 'live' } },
      } as never);
    }
    await settle();
    expect(s.closed).toBe(true);
  });

  it('stops retrying on unauthorized', async () => {
    const { rt, m } = await bootFake();
    lastSocket(rt).deliver({ f: 'error', code: 'unauthorized' });
    await settle();
    const c = conn(m);
    expect(c).toMatchObject({ k: 'offline', cause: 'unauthorized' });
    expect(secondsToRetry(c, Date.now())).toBeNull();
    const opened = rt.opened.length;
    await vi.advanceTimersByTimeAsync(60000);
    expect(rt.opened.length).toBe(opened);
  });

  it('pings every 15 s and stays live while the runtime answers', async () => {
    const { rt, m } = await bootFake();
    await vi.advanceTimersByTimeAsync(61000);
    expect(lastSocket(rt).sent.filter((f) => f.f === 'ping').length).toBe(4);
    expect(conn(m).k).toBe('live');
    expect(rt.opened.length).toBe(1);
  });

  it("answers the runtime's own beat with a ping at once, and its own pong with nothing", async () => {
    const { rt } = await bootFake();
    const s = lastSocket(rt);
    const pings = () => s.sent.filter((f) => f.f === 'ping').length;
    expect(pings()).toBe(0);
    // A hidden tab: no timer of the page has run, the runtime beats.
    s.deliver({ f: 'pong', t: 0 });
    expect(pings()).toBe(1);
    // The fake answered that ping with its own t: no ping answers a pong of the page's ping.
    s.deliver({ f: 'pong', t: Date.now() });
    expect(pings()).toBe(1);
  });

  it('a stopped socket says so: the machine is not counted as on the line until it starts again', async () => {
    const { rt, m } = await bootFake();
    expect(conn(m).k).toBe('live');
    hub.client(m)!.stop();
    expect(conn(m)).toEqual({ k: 'offline', retryAt: Number.POSITIVE_INFINITY, cause: 'paused' });
    expect(secondsToRetry(conn(m), Date.now())).toBeNull();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(rt.opened.length).toBe(1);
    hub.client(m)!.start();
    await settle();
    expect(conn(m).k).toBe('live');
    expect(rt.opened.length).toBe(2);
  });

  it('reloads a chat: its data goes, a new socket asks for the whole channel (HRN-1266)', async () => {
    const { rt, m } = await bootFake();
    const release = hub.openConversation(m, CONV);
    await settle();
    rt.emit(CH, step(1));
    expect(turnEntries()).toContain('x:30001#0');
    const before = rt.opened.length;

    hub.reloadConversation(m, CONV);
    // The page's copy is gone at once: the chat draws its skeleton until the machine answers.
    expect(feedStore.get(CONV)).toMatchObject({ loaded: false, rows: [] });
    expect(entryStore.get(key(CONV, 'x:30001#0'))).toBeUndefined();
    await settle();

    expect(rt.opened.length).toBe(before + 1);
    const again = subs(lastSocket(rt)).find((f) => f.ch === CH)!;
    expect(again.epoch).toBeUndefined();
    expect(again.afterSeq).toBeUndefined();
    expect(again.afterEntryId).toBeUndefined();
    expect(conn(m).k).toBe('live');
    expect(feedStore.get(CONV)!.loaded).toBe(true);
    expect(turnEntries()).toContain('x:30001#0');
    release();
  });

  it('asks for a held channel whole again on resnapshot', async () => {
    const { rt, m } = await bootFake();
    const s = lastSocket(rt);
    const before = subs(s).filter((f) => f.ch === 'convs').length;
    hub.client(m)!.resnapshot('convs');
    const again = subs(s).filter((f) => f.ch === 'convs');
    expect(again).toHaveLength(before + 1);
    // No cursor: the runtime answers with the whole list, not with the events since.
    expect(again.at(-1)).not.toHaveProperty('afterSeq');
    expect(again.at(-1)).not.toHaveProperty('epoch');
    expect(conversationsStore.size).toBe(10);
  });

  it('counts holders of a channel: the last release unsubscribes', async () => {
    const { rt, m } = await bootFake();
    const a = hub.openConversation(m, CONV);
    const b = hub.openConversation(m, CONV);
    await settle();
    const s = lastSocket(rt);
    expect(subs(s).filter((f) => f.ch === CH)).toHaveLength(1);
    a();
    expect(s.sent.some((f) => f.f === 'unsub')).toBe(false);
    b();
    expect(s.sent.filter((f) => f.f === 'unsub')).toEqual([{ f: 'unsub', ch: CH }]);
  });
});
