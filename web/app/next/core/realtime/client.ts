// One socket per machine (spec §2): hello, then channels on demand with a reference count; a snapshot and events
// with seq per channel; events at or below the snapshot's seq are dropped, a gap re-subscribes with the cursor.
// A reconnect resumes by epoch + afterSeq and afterEntryId, so the feed is never reloaded whole.
//
// Pulse: a ping every 15 s; 20 s without a frame is stale, 35 s closes the socket and opens it again. A runtime that
// beats by itself (a pong nobody asked for) is answered with a ping at once: a hidden tab, whose timers the browser
// stretches to a minute, keeps its socket by the runtime's clock. Backoff
// 3 → 6 → 12 → 20 s with ±20 % jitter, reset by welcome; online and visible reconnect at once. The connection is
// an explicit union with the moment of the next try, for the banner «Нет связи · через N с · Сейчас».

import { batch } from '@/next/core/store';
import { savingData } from '@/next/core/net/data-saver';
import { noteAnswer, noteNoAnswer, onBackOnline } from '@/next/offline/net';
import type { Clock } from '@/next/core/clock';
import {
  parseServerFrame,
  type Channel,
  type ClientFrame,
  type Connection,
  type EntryId,
  type EvFrame,
  type FrameErrorCode,
  type MachineId,
  type ServerFrame,
  type SnapshotFrame,
} from '@/next/protocol/v2';

export const PING_MS = 15000;
/** The `t` of a pong the runtime sends unasked (its own beat); a ping of the page carries its clock, never 0. */
export const SERVER_BEAT_T = 0;
export const STALE_MS = 20000;
export const DEAD_MS = 35000;
export const CONNECT_MS = 10000;
export const BACKOFF_MS = [3000, 6000, 12000, 20000] as const;
export const JITTER = 0.2;
/** A socket that was live and closed (a hub replica moving its machines, a runtime restarting for an update) is tried
 *  again after this, not after BACKOFF_MS[0]: a planned close is back within a second, and the page shows
 *  «connecting» meanwhile instead of «Нет связи». Only the first try is quick; the next ones back off as always. */
export const QUICK_RETRY_MS = 500;
/** …and only for a socket that had been live this long: one that a machine closes at once is not tried in a loop. */
export const QUICK_AFTER_LIVE_MS = 5000;

export type Welcome = Extract<ServerFrame, { f: 'welcome' }>;
export type OfflineCause = Extract<Connection, { k: 'offline' }>['cause'];

export interface Cursor {
  epoch: string;
  seq: number;
}

/** Where the stores take the frames; the client knows nothing of what they mean. */
export interface Sink {
  welcome(machine: MachineId, frame: Welcome): void;
  snapshot(machine: MachineId, frame: SnapshotFrame): void;
  event(machine: MachineId, frame: EvFrame): void;
  channelError(machine: MachineId, ch: Channel, code: FrameErrorCode): void;
  /** Where a channel stopped before: a cached chat resumes from it. */
  resumeOf(machine: MachineId, ch: Channel): { cursor: Cursor | null; lastEntryId: EntryId | null };
  forgetResume(machine: MachineId, ch: Channel): void;
  noteCursor(machine: MachineId, ch: Channel, cursor: Cursor): void;
  connection(machine: MachineId, c: Connection): void;
}

/** What the client needs of a WebSocket. */
export interface SocketLike {
  send(data: string): void;
  close(code?: number, reason?: string): void;
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: unknown) => void) | null;
  onerror: ((ev: unknown) => void) | null;
}

/** The browser around the socket: whether it is online, when it comes online or the tab becomes visible. */
export interface Env {
  isOnline(): boolean;
  on(event: 'online' | 'visible', fn: () => void): () => void;
}

export const browserEnv: Env = {
  isOnline: () => (typeof navigator === 'undefined' ? true : navigator.onLine !== false),
  on(event, fn) {
    if (typeof window === 'undefined') return () => {};
    if (event === 'online') {
      window.addEventListener('online', fn);
      const stopBack = onBackOnline(fn);
      return () => {
        window.removeEventListener('online', fn);
        stopBack();
      };
    }
    const onVis = () => {
      if (document.visibilityState === 'visible') fn();
    };
    document.addEventListener('visibilitychange', onVis);
    return () => document.removeEventListener('visibilitychange', onVis);
  },
};

export interface ClientOptions {
  machine: MachineId;
  url: string;
  device: string;
  app: string;
  sink: Sink;
  clock: Clock;
  socket: (url: string) => SocketLike;
  env?: Env;
  random?: () => number;
  /** Tells why a socket would not open: the gateway is alive but the machine is not, or the person is signed out. */
  probe?: () => Promise<OfflineCause>;
}

interface Sub {
  refs: number;
  opts?: { load?: boolean };
  /** The channel's position on this connection; null until its snapshot. */
  cursor: Cursor | null;
  /** A gap was seen and a sub with the cursor went out: drop events until the replay closes the gap. */
  resyncing: boolean;
  /** The runtime refused the channel this many times in a row; the sub goes again after a step of SUB_RETRY_MS. */
  refusals?: number;
  retry?: unknown;
  /** Frames of this channel the page could not read on this connection; each one asked for its snapshot whole. */
  unreadable?: number;
}

/**
 * GitHub #118, #119. A frame of a held channel that this page cannot read (a turn_finished with a live turn, a disk size
 * past the safe integers) no longer closes the socket: the channel alone is asked for its snapshot whole, so the other
 * channels keep their frames and a replay does not bring the same frame back. Past this many on one connection the
 * runtime and the page truly disagree, and the socket starts over as before.
 */
export const UNREADABLE_FRAMES_PER_CHANNEL = 3;

/** The channel a frame that failed to decode was about, when it is an event or a snapshot of one. */
function frameChannel(raw: unknown): Channel | null {
  if (typeof raw !== 'object' || raw === null) return null;
  const { f, ch } = raw as { f?: unknown; ch?: unknown };
  return (f === 'ev' || f === 'snapshot') && typeof ch === 'string' ? (ch as Channel) : null;
}

/**
 * A held channel the runtime refused (not-found, too-many-subs) is asked for again after these steps, then
 * every 30 s while it is held: a loaded machine answers a conversation's snapshot past its budget with not-found, and a
 * channel let go for that silently stops the chat's frames — the queue over the field keeps rows the agent answered
 * long ago, the commands still work. Only a malformed channel (bad-channel) is let go for good.
 */
export const SUB_RETRY_MS = [2000, 5000, 15_000, 30_000] as const;

interface SeqWaiter {
  ch: Channel;
  seq: number;
  epoch: string | null;
  resolve: (how: 'seen' | 'gone') => void;
}

export class RealtimeClient {
  readonly machine: MachineId;
  private readonly o: ClientOptions;
  private readonly env: Env;
  private readonly random: () => number;
  private ws: SocketLike | null = null;
  private conn: Connection = { k: 'connecting', attempt: 1 };
  private epoch: string | null = null;
  private failures = 0;
  /** When the socket last said welcome. */
  private welcomedAt = Number.NEGATIVE_INFINITY;
  private stopped = true;
  private readonly subs = new Map<Channel, Sub>();
  private waiters: SeqWaiter[] = [];
  private timers: { ping?: unknown; stale?: unknown; dead?: unknown; retry?: unknown; connect?: unknown } =
    {};
  private unlisten: (() => void)[] = [];
  /** Set by an error frame that ends the connection: unauthorized is not retried, proto is. */
  private endCause: OfflineCause | null = null;

  constructor(o: ClientOptions) {
    this.o = o;
    this.machine = o.machine;
    this.env = o.env ?? browserEnv;
    this.random = o.random ?? Math.random;
  }

  get connection(): Connection {
    return this.conn;
  }

  get currentEpoch(): string | null {
    return this.epoch;
  }

  start(): void {
    if (!this.stopped) return;
    this.stopped = false;
    this.unlisten = [
      this.env.on('online', () => {
        // Browser online and an API reply can arrive in either order. Never tear down a handshake in progress.
        if (this.conn.k === 'offline' && this.conn.cause === 'unauthorized') return;
        if (this.conn.k === 'offline' || this.conn.k === 'stale') this.reconnectNow();
      }),
      this.env.on('visible', () => {
        if (this.conn.k === 'offline' && this.conn.cause === 'unauthorized') return;
        if (this.conn.k === 'offline' || this.conn.k === 'stale') this.reconnectNow();
        else if (this.conn.k === 'live') this.ping();
      }),
    ];
    this.connect(1);
  }

  stop(): void {
    if (this.stopped) return;
    this.stopped = true;
    for (const u of this.unlisten) u();
    this.unlisten = [];
    this.clearTimers();
    this.drop();
    // The socket is closed on purpose and nothing opens it until start(): the page must not count the machine as
    // on the line.
    this.setConn({ k: 'offline', retryAt: Number.POSITIVE_INFINITY, cause: 'paused' });
    this.settleWaiters(() => true, 'gone');
  }

  /** «Сейчас»: a new socket at once, whatever the backoff said. */
  reconnectNow(): void {
    if (this.stopped) return;
    this.clearTimers();
    this.drop();
    this.failures = 0;
    this.connect(1);
  }

  /** Holds a channel while the returned release is not called; the first holder subscribes. */
  subscribe(ch: Channel, opts?: { load?: boolean }): () => void {
    let sub = this.subs.get(ch);
    if (!sub) {
      sub = { refs: 0, opts, cursor: this.o.sink.resumeOf(this.machine, ch).cursor, resyncing: false };
      this.subs.set(ch, sub);
    }
    sub.refs += 1;
    if (sub.refs === 1 && (this.conn.k === 'live' || this.conn.k === 'stale')) this.sendSub(ch);
    let released = false;
    return () => {
      if (released) return;
      released = true;
      // A refused channel may have been opened again before its old holder unmounted.
      if (this.subs.get(ch) === sub) this.release(ch);
    };
  }

  /** A channel that exists from now on (conversation.create): subscribed from its first event (afterSeq 0). */
  subscribeNew(ch: Channel, epoch: string): () => void {
    if (!this.subs.has(ch)) this.o.sink.noteCursor(this.machine, ch, { epoch, seq: 0 });
    return this.subscribe(ch);
  }

  isSubscribed(ch: Channel): boolean {
    return this.subs.has(ch);
  }

  /** Asks for a held channel's snapshot again, whole (its state is doubted, not its events). */
  resnapshot(ch: Channel): void {
    const sub = this.subs.get(ch);
    if (!sub) return;
    this.o.sink.forgetResume(this.machine, ch);
    sub.cursor = null;
    sub.resyncing = false;
    if (this.conn.k === 'live' || this.conn.k === 'stale') this.sendSub(ch);
  }

  /**
   * «Перезагрузить чат»: a held channel is asked for whole on a new socket. Its cursor goes, so nothing of the old
   * line is trusted; the caller forgets the channel's resume first, or the new socket would take the cursor from it.
   */
  reload(ch: Channel): void {
    const sub = this.subs.get(ch);
    if (sub) {
      sub.cursor = null;
      sub.resyncing = false;
    }
    this.reconnectNow();
  }

  /** Resolves once the channel has shown seq (the effect of a command), or when it cannot any more. */
  waitSeq(ch: Channel, seq: number, timeoutMs: number): Promise<'seen' | 'gone' | 'late'> {
    const sub = this.subs.get(ch);
    if (!sub) return Promise.resolve('gone');
    if (sub.cursor && sub.cursor.epoch === this.epoch && sub.cursor.seq >= seq)
      return Promise.resolve('seen');
    return new Promise((resolve) => {
      const waiter: SeqWaiter = {
        ch,
        seq,
        epoch: this.epoch,
        resolve: (how) => {
          this.o.clock.clearTimeout(timer);
          resolve(how);
        },
      };
      const timer = this.o.clock.setTimeout(() => {
        this.waiters = this.waiters.filter((w) => w !== waiter);
        resolve('late');
      }, timeoutMs);
      this.waiters.push(waiter);
    });
  }

  // ---- the socket

  private connect(attempt: number): void {
    if (this.stopped) return;
    this.endCause = null;
    this.setConn({ k: 'connecting', attempt });
    let ws: SocketLike;
    try {
      ws = this.o.socket(this.o.url);
    } catch {
      this.fail();
      return;
    }
    this.ws = ws;
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.send({ f: 'hello', proto: 2, device: this.o.device, app: this.o.app });
    };
    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      this.onData(ev.data);
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      const settled = this.o.clock.now() - this.welcomedAt >= QUICK_AFTER_LIVE_MS;
      if ((this.conn.k === 'live' || this.conn.k === 'stale') && settled) this.quickRetry();
      else this.fail();
    };
    ws.onerror = () => {};
    this.timers.connect = this.o.clock.setTimeout(
      () => {
        if (this.ws === ws && this.conn.k === 'connecting') {
          this.drop();
          this.fail();
        }
      },
      savingData() ? 20_000 : CONNECT_MS,
    );
  }

  private onData(data: unknown): void {
    if (typeof data !== 'string') return;
    this.heard();
    const lines = data.split('\n').filter((l) => l.trim() !== '');
    batch(() => {
      for (const line of lines) {
        let frame: ServerFrame;
        let raw: unknown;
        try {
          raw = JSON.parse(line);
          frame = parseServerFrame(raw);
        } catch {
          const ch = frameChannel(raw);
          if (ch && this.recoverChannel(ch)) continue;
          // A frame outside the protocol: this page and the runtime disagree. Start over; the next socket may fit.
          this.endCause = 'proto';
          this.drop();
          this.fail();
          return;
        }
        this.onFrame(frame);
        noteAnswer();
        if (!this.ws) return;
      }
    });
  }

  private onFrame(frame: ServerFrame): void {
    switch (frame.f) {
      case 'welcome':
        this.onWelcome(frame);
        return;
      case 'snapshot':
        this.onSnapshot(frame);
        return;
      case 'ev':
        this.onEvent(frame);
        return;
      case 'pong':
        // t 0 is no ping of this page: the runtime beats by itself and hears the answer as the page's sign of life.
        if (frame.t === SERVER_BEAT_T) this.ping();
        return;
      case 'error':
        if (frame.ch) {
          if (!this.subs.has(frame.ch)) return;
          this.o.sink.channelError(this.machine, frame.ch, frame.code);
          if (frame.code === 'bad-channel') this.forget(frame.ch);
          else this.subAgain(frame.ch);
          this.settleWaiters((w) => w.ch === frame.ch, 'gone');
          return;
        }
        this.endCause = frame.code === 'unauthorized' ? 'unauthorized' : 'proto';
        this.drop();
        this.fail();
    }
  }

  private onWelcome(w: Welcome): void {
    this.o.clock.clearTimeout(this.timers.connect);
    const epochChanged = this.epoch !== null && this.epoch !== w.epoch;
    this.epoch = w.epoch;
    this.failures = 0;
    this.welcomedAt = this.o.clock.now();
    this.o.sink.welcome(this.machine, w);
    this.setConn({ k: 'live', since: this.o.clock.now() });
    if (epochChanged) this.settleWaiters(() => true, 'gone');
    for (const [ch, sub] of this.subs) {
      // A channel resumes from where this page stopped: the cursor it had on the last connection, or the one the
      // cache kept. The runtime decides between a replay, a snapshot after afterEntryId, and a full one; a
      // conversation's replay ends with a snapshot "after" it that adds nothing, so the page knows it caught up.
      sub.resyncing = false;
      sub.unreadable = 0;
      this.o.clock.clearTimeout(sub.retry);
      sub.retry = undefined;
      // The hub's offline copy may have replaced the feed or list since this socket stopped. Its old
      // position then describes data the page no longer holds, even if the runtime kept the same epoch.
      sub.cursor = this.o.sink.resumeOf(this.machine, ch).cursor;
      this.sendSub(ch);
    }
    this.schedulePing();
  }

  private onSnapshot(s: SnapshotFrame): void {
    const sub = this.subs.get(s.ch);
    if (!sub || !this.epoch) return;
    // A snapshot from an earlier subscription must not roll back an event
    // already applied on this epoch. Equal seq still completes a replay.
    if (sub.cursor?.epoch === this.epoch && s.seq < sub.cursor.seq) return;
    sub.cursor = { epoch: this.epoch, seq: s.seq };
    sub.resyncing = false;
    sub.refusals = 0;
    this.o.clock.clearTimeout(sub.retry);
    sub.retry = undefined;
    this.o.sink.snapshot(this.machine, s);
    this.o.sink.noteCursor(this.machine, s.ch, sub.cursor);
    this.settleWaiters((w) => w.ch === s.ch && w.seq <= s.seq, 'seen');
  }

  private onEvent(ev: EvFrame): void {
    const sub = this.subs.get(ev.ch);
    // No position on this epoch yet: the channel's snapshot (or replay from afterSeq 0) has not started.
    if (!sub || !sub.cursor || sub.cursor.epoch !== this.epoch) return;
    if (ev.seq <= sub.cursor.seq) return;
    if (ev.seq > sub.cursor.seq + 1) {
      if (!sub.resyncing) {
        sub.resyncing = true;
        this.sendSub(ev.ch);
      }
      return;
    }
    sub.resyncing = false;
    sub.cursor = { epoch: sub.cursor.epoch, seq: ev.seq };
    this.o.sink.event(this.machine, ev);
    this.o.sink.noteCursor(this.machine, ev.ch, sub.cursor);
    this.settleWaiters((w) => w.ch === ev.ch && w.seq <= ev.seq, 'seen');
  }

  /** A frame of a held channel could not be read: its snapshot is asked for whole, a bounded number of times. */
  private recoverChannel(ch: Channel): boolean {
    const sub = this.subs.get(ch);
    if (!sub || !this.epoch) return false;
    const n = (sub.unreadable ?? 0) + 1;
    if (n > UNREADABLE_FRAMES_PER_CHANNEL) return false;
    sub.unreadable = n;
    this.resnapshot(ch);
    return true;
  }

  private sendSub(ch: Channel): void {
    const sub = this.subs.get(ch);
    if (!sub) return;
    const frame: Extract<ClientFrame, { f: 'sub' }> = { f: 'sub', ch };
    if (sub.cursor) {
      frame.epoch = sub.cursor.epoch;
      frame.afterSeq = sub.cursor.seq;
    }
    const last = this.o.sink.resumeOf(this.machine, ch).lastEntryId;
    if (last && ch.startsWith('conv:')) frame.afterEntryId = last;
    if (sub.opts) frame.opts = sub.opts;
    this.send(frame);
  }

  /** The runtime refused a held channel: it is asked for again a step later, as long as someone holds it. */
  private subAgain(ch: Channel): void {
    const sub = this.subs.get(ch);
    if (!sub) return;
    this.o.clock.clearTimeout(sub.retry);
    const n = sub.refusals ?? 0;
    sub.refusals = n + 1;
    sub.retry = this.o.clock.setTimeout(
      () => {
        sub.retry = undefined;
        if (this.subs.get(ch) !== sub || this.stopped) return;
        if (this.conn.k === 'live' || this.conn.k === 'stale') this.sendSub(ch);
      },
      SUB_RETRY_MS[Math.min(n, SUB_RETRY_MS.length - 1)],
    );
  }

  private forget(ch: Channel): void {
    const sub = this.subs.get(ch);
    if (!sub) return;
    this.o.clock.clearTimeout(sub.retry);
    this.subs.delete(ch);
  }

  private release(ch: Channel): void {
    const sub = this.subs.get(ch);
    if (!sub) return;
    sub.refs -= 1;
    if (sub.refs > 0) return;
    this.o.clock.clearTimeout(sub.retry);
    this.subs.delete(ch);
    if (this.ws && this.conn.k !== 'connecting') this.send({ f: 'unsub', ch });
    this.settleWaiters((w) => w.ch === ch, 'gone');
  }

  private send(frame: ClientFrame): void {
    try {
      this.ws?.send(JSON.stringify(frame));
    } catch {}
  }

  private ping(): void {
    this.send({ f: 'ping', t: this.o.clock.now() });
  }

  private schedulePing(): void {
    this.o.clock.clearTimeout(this.timers.ping);
    this.timers.ping = this.o.clock.setTimeout(() => {
      if (!this.ws) return;
      this.ping();
      this.schedulePing();
    }, PING_MS);
  }

  /** Any frame: the connection is alive; the silence timers start again. */
  private heard(): void {
    const { clock } = this.o;
    clock.clearTimeout(this.timers.stale);
    clock.clearTimeout(this.timers.dead);
    this.timers.stale = clock.setTimeout(
      () => {
        if (this.conn.k === 'live') this.setConn({ k: 'stale', since: clock.now() });
      },
      savingData() ? 30_000 : STALE_MS,
    );
    this.timers.dead = clock.setTimeout(() => {
      // Silence past 35 s: this socket is gone even if the browser has not noticed. A new one at once.
      this.drop();
      this.connect(1);
    }, DEAD_MS);
    if (this.conn.k === 'stale') {
      this.setConn({ k: 'live', since: clock.now() });
      // A stalled socket can come back without a new welcome. Repair just the channels the copy replaced.
      for (const [ch, sub] of this.subs) {
        if (sub.cursor && !this.o.sink.resumeOf(this.machine, ch).cursor) this.resnapshot(ch);
      }
    }
  }

  /** Closes the socket without hearing about it. */
  private drop(): void {
    const ws = this.ws;
    this.ws = null;
    if (ws) {
      ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null;
      try {
        ws.close();
      } catch {}
    }
  }

  private fail(): void {
    if (this.stopped) return;
    this.clearTimers();
    const now = this.o.clock.now();
    // Without a probe every failure is the network's; the probe tells a sleeping machine from a dead link.
    const cause: OfflineCause = this.endCause ?? 'network';
    if (cause === 'network') noteNoAnswer();
    if (cause === 'unauthorized') {
      this.setConn({ k: 'offline', retryAt: Number.POSITIVE_INFINITY, cause });
      return;
    }
    const base = BACKOFF_MS[Math.min(this.failures, BACKOFF_MS.length - 1)];
    const delay = Math.round(base * (1 + (this.random() * 2 - 1) * JITTER));
    this.failures += 1;
    const attempt = this.failures + 1;
    this.setConn({ k: 'offline', retryAt: now + delay, cause });
    this.timers.retry = this.o.clock.setTimeout(() => this.connect(attempt), delay);
    if (!this.endCause && this.env.isOnline() && this.o.probe) {
      const at = this.conn;
      void this.o.probe().then((found) => {
        if (this.conn !== at || this.conn.k !== 'offline') return;
        if (found === 'unauthorized') {
          this.o.clock.clearTimeout(this.timers.retry);
          this.setConn({ k: 'offline', retryAt: Number.POSITIVE_INFINITY, cause: found });
        } else if (found !== this.conn.cause) {
          this.setConn({ ...this.conn, cause: found });
        }
      });
    }
  }

  /** The first try after a live socket closed: soon, and as «connecting»; a failure of it backs off as usual. */
  private quickRetry(): void {
    if (this.stopped) return;
    this.clearTimers();
    const delay = Math.round(QUICK_RETRY_MS * (1 + (this.random() * 2 - 1) * JITTER));
    this.setConn({ k: 'connecting', attempt: 1 });
    this.timers.retry = this.o.clock.setTimeout(() => this.connect(1), delay);
  }

  private clearTimers(): void {
    const { clock } = this.o;
    for (const t of Object.values(this.timers)) clock.clearTimeout(t);
    this.timers = {};
    // Retries belong to the old socket. The next welcome subscribes all
    // held channels itself, and a stopped client should retain no timers.
    for (const sub of this.subs.values()) {
      clock.clearTimeout(sub.retry);
      sub.retry = undefined;
    }
  }

  private setConn(c: Connection): void {
    this.conn = c;
    this.o.sink.connection(this.machine, c);
  }

  private settleWaiters(match: (w: SeqWaiter) => boolean, how: 'seen' | 'gone'): void {
    if (this.waiters.length === 0) return;
    const keep: SeqWaiter[] = [];
    for (const w of this.waiters) {
      if (match(w)) w.resolve(how);
      else keep.push(w);
    }
    this.waiters = keep;
  }
}
