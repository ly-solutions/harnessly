// The person's machines and their sockets. The active machine holds machine, convs and the open conversation; the
// others hold only convs (badges and toasts), and their sockets close after 10 minutes of a hidden tab.

import { useEffect } from 'react';
import { pageClock } from '@/next/core/clock';
import { deviceId } from '@/next/core/device';
import { savingData } from '@/next/core/net/data-saver';
import { getPage } from '@/next/core/net/http';
import { machineApi } from '@/next/core/net/machine';
import { storeSink } from '@/next/core/realtime/apply';
import { noteCentralCursor, waitsForCentral } from '@/next/core/realtime/central-first';
import { forgetResume } from '@/next/core/realtime/cursors';
import {
  browserEnv,
  RealtimeClient,
  type Env,
  type OfflineCause,
  type Sink,
  type SocketLike,
} from '@/next/core/realtime/client';
import { batch } from '@/next/core/store';
import { holdConversation } from '@/next/stores/cache';
import { cancelCentralChatRead } from '@/next/stores/central';
import { onReconnectNow } from '@/next/stores/connection';
import { dropConversationData, ensureFeed, reloadStore, startEmptyFeed } from '@/next/stores/conversation';
import { activeMachineStore, homeMachineStore } from '@/next/stores/machines';
import { CAPS_QUERY, parsePage, type Channel, type ConvId, type MachineId } from '@/next/protocol/v2';

export const APP = 'next/0.1.0';
export const HIDDEN_CLOSE_MS = 10 * 60 * 1000;

export interface HubOptions {
  socket?: (url: string) => SocketLike;
  env?: Env;
  random?: () => number;
  sink?: Sink;
  probe?: (m: MachineId) => Promise<OfflineCause>;
}

/** Why a machine's socket does not open: asks its /api/v2/hello through the gateway. */
export async function probeMachine(m: MachineId): Promise<OfflineCause> {
  const res = await getPage(machineApi(m).http('/hello'), parsePage.hello, 5000);
  if ('ok' in res) return 'network';
  if (res.r === 'failed' && res.code === 'http') {
    if (res.status === 401 || res.status === 403) return 'unauthorized';
    if (res.status >= 502 && res.status <= 504) return 'machine-unreachable';
  }
  return 'network';
}

class Hub {
  private clients = new Map<MachineId, RealtimeClient>();
  private held = new Map<MachineId, (() => void)[]>();
  private loadWatchers = new Map<MachineId, number>();
  private o: HubOptions = {};
  private hiddenTimer: unknown = null;
  private unVisible: (() => void) | null = null;

  configure(o: HubOptions): void {
    this.o = o;
  }

  /** Opens a socket for each machine; each holds convs and its record, the active one its record with load. */
  start(machines: MachineId[], active: MachineId | null): void {
    batch(() => {
      for (const m of machines) this.ensure(m);
      homeMachineStore.set(active ?? machines[0] ?? null);
      this.setActive(active ?? machines[0] ?? null);
    });
    this.watchHidden();
  }

  client(m: MachineId): RealtimeClient | undefined {
    return this.clients.get(m);
  }

  ensure(m: MachineId): RealtimeClient {
    let c = this.clients.get(m);
    if (c) return c;
    const clock = pageClock();
    c = new RealtimeClient({
      machine: m,
      url: machineApi(m).ws(`/socket?${CAPS_QUERY}`),
      device: deviceId(),
      app: APP,
      sink: this.o.sink ?? storeSink,
      clock,
      // Sample at each connect, including reconnects. A setting change need not drop a working socket.
      socket: (url) => {
        const target = savingData() ? url + '&saveData=1' : url;
        return this.o.socket ? this.o.socket(target) : (new WebSocket(target) as unknown as SocketLike);
      },
      env: this.o.env ?? browserEnv,
      random: this.o.random,
      probe: () => (this.o.probe ?? probeMachine)(m),
    });
    this.clients.set(m, c);
    // Every machine holds its record too (without load): its health colours its dot among the other machines.
    this.held.set(m, [c.subscribe('convs'), c.subscribe('machine')]);
    c.start();
    return c;
  }

  setActive(m: MachineId | null): void {
    const prev = activeMachineStore.get();
    if (prev === m) return;
    activeMachineStore.set(m);
    if (prev && (this.loadWatchers.get(prev) ?? 0) === 0) this.holdMachine(prev, false);
    // The machine card at the bottom of the sidebar shows its load: the active machine reports it every 2 s.
    if (m) this.holdMachine(m, true);
  }

  /** Subscribes to live CPU/RAM/Disk load updates for a machine while its detail page is open. */
  watchLoad(m: MachineId): () => void {
    const next = (this.loadWatchers.get(m) ?? 0) + 1;
    this.loadWatchers.set(m, next);
    if (next === 1 && activeMachineStore.get() !== m) {
      this.holdMachine(m, true);
    }
    return () => {
      const cur = (this.loadWatchers.get(m) ?? 1) - 1;
      if (cur <= 0) {
        this.loadWatchers.delete(m);
        if (activeMachineStore.get() !== m && this.clients.has(m)) {
          this.holdMachine(m, false);
        }
      } else {
        this.loadWatchers.set(m, cur);
      }
    };
  }

  /** The machine keeps convs and holds its record anew, with load or without (a channel's options are its first
   *  holder's, so the record is let go before it is held the other way). */
  private holdMachine(m: MachineId, load: boolean): void {
    const c = this.ensure(m);
    const list = this.held.get(m) ?? [];
    list.slice(1).forEach((release) => release());
    this.held.set(m, [...list.slice(0, 1), c.subscribe('machine', load ? { load: true } : undefined)]);
  }

  /** Holds a conversation's channel and its place in the cache; the release lets both go. */
  openConversation(m: MachineId, conv: ConvId): () => void {
    ensureFeed(conv, m);
    const unhold = holdConversation(conv);
    const ch = `conv:${conv}` as Channel;
    if (!waitsForCentral(m, conv)) {
      const release = this.ensure(m).subscribe(ch);
      return () => {
        release();
        unhold();
      };
    }
    // the copy draws the feed; the machine is asked for what came after the copy's newest entry.
    let release: (() => void) | null = null;
    let gone = false;
    void noteCentralCursor(m, conv).finally(() => {
      if (!gone) release = this.ensure(m).subscribe(ch);
    });
    return () => {
      gone = true;
      release?.();
      unhold();
    };
  }

  /** A conversation that conversation.create just made: its channel from the first event. */
  openNewConversation(m: MachineId, conv: ConvId, epoch: string): () => void {
    startEmptyFeed(conv, m, pageClock().now());
    const unhold = holdConversation(conv);
    const release = this.ensure(m).subscribeNew(`conv:${conv}` as Channel, epoch);
    return () => {
      release();
      unhold();
    };
  }

  /**
   * «Перезагрузить чат»: what the page holds of the conversation goes (its feed, «Сейчас», the gates, the cursor), and
   * the machine is asked for it whole on a new socket. The page itself stays; the chat draws its skeleton until the
   * snapshot comes, so a line that is dead shows itself.
   */
  reloadConversation(m: MachineId, conv: ConvId): void {
    const ch = `conv:${conv}` as Channel;
    batch(() => {
      cancelCentralChatRead(conv);
      forgetResume(m, ch);
      dropConversationData(conv);
      ensureFeed(conv, m);
      reloadStore.set(conv, (reloadStore.get(conv) ?? 0) + 1);
    });
    this.clients.get(m)?.reload(ch);
  }

  /** A machine that joined the fleet while the page was open: its socket, and the page's place when it had none. */
  add(m: MachineId, next: MachineId | null): void {
    batch(() => {
      this.ensure(m);
      if (homeMachineStore.get() === null) homeMachineStore.set(next ?? m);
      if (activeMachineStore.get() === null) this.setActive(next ?? m);
    });
    this.watchHidden();
  }

  /** Lets a machine's socket go (an older runtime, a machine that left the fleet): the active and home machines move
   *  to next when they were it. */
  drop(m: MachineId, next: MachineId | null): void {
    const c = this.clients.get(m);
    if (!c) return;
    batch(() => {
      for (const release of this.held.get(m) ?? []) release();
      this.held.delete(m);
      c.stop();
      this.clients.delete(m);
      if (homeMachineStore.get() === m) homeMachineStore.set(next);
      if (activeMachineStore.get() === m) {
        activeMachineStore.set(null);
        this.setActive(next);
      }
    });
  }

  reconnectNow(m: MachineId): void {
    this.clients.get(m)?.reconnectNow();
  }

  stop(): void {
    for (const c of this.clients.values()) c.stop();
    this.clients.clear();
    this.held.clear();
    this.unVisible?.();
    this.unVisible = null;
    pageClock().clearTimeout(this.hiddenTimer);
    activeMachineStore.set(null);
    homeMachineStore.set(null);
  }

  /** A hidden tab lets the sockets of the inactive machines go after 10 minutes; visible brings them back. */
  private watchHidden(): void {
    if (this.unVisible || typeof document === 'undefined') return;
    const onChange = () => {
      const clock = pageClock();
      clock.clearTimeout(this.hiddenTimer);
      if (document.visibilityState === 'hidden') {
        this.hiddenTimer = clock.setTimeout(() => {
          const active = activeMachineStore.get();
          for (const [m, c] of this.clients) if (m !== active) c.stop();
        }, HIDDEN_CLOSE_MS);
      } else {
        for (const c of this.clients.values()) c.start();
      }
    };
    document.addEventListener('visibilitychange', onChange);
    this.unVisible = () => document.removeEventListener('visibilitychange', onChange);
  }
}

export const hub = new Hub();
onReconnectNow((m) => hub.reconnectNow(m));

/** Holds a conversation's channel while the component is mounted: the cached feed draws at once, the delta follows. */
export function useConversationChannel(m: MachineId | null, conv: ConvId | null): void {
  useEffect(() => {
    if (!m || !conv) return;
    return hub.openConversation(m, conv);
  }, [m, conv]);
}
