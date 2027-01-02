import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// a chat opened on a machine whose chats the cluster keeps is drawn from the copy, and the machine's channel goes
// on from the copy's newest entry (a snapshot "after"), not from nothing (its whole tail).

const net = vi.hoisted(() => ({ getPage: vi.fn() }));
vi.mock('@/next/core/net/http', () => ({ getPage: net.getPage, sendBody: vi.fn(), sendPage: vi.fn() }));
vi.mock('@/next/core/net/machine', () => ({
  gatewayPath: (p: string) => `/gw${p}`,
  machineApi: (m: string) => ({ http: (p: string) => `/m/${m}${p}` }),
}));

import { setDataSaver } from '@/next/core/net/data-saver';
import { noteCentralCursor, waitsForCentral } from '@/next/core/realtime/central-first';
import { hub } from '@/next/core/realtime/hub';
import { forgetResume, noteLastEntry, resumeOf } from '@/next/core/realtime/cursors';
import { centralStore, loadCentralChat, resetCentral } from '@/next/stores/central';
import { dropConversationData, ensureFeed, entryStore, feedStore, key } from '@/next/stores/conversation';
import { resetCache } from '@/next/stores/cache';
import { connectionStore } from '@/next/stores/connection';
import { machinesStore } from '@/next/stores/machines';

const keep = (off: string[] = []) =>
  centralStore.set({
    enabled: true,
    off: new Set(off),
    moved: new Set(),
    names: new Map(),
    on: new Set(['a']),
  });
const entry = (id: string) => ({ t: 'say', id, turnId: 't1', at: 1, rev: 1, text: 'x' });
const chat = (ids: string[]) => ({
  ok: true,
  value: {
    turns: [],
    entries: ids.map(entry),
    beforeTurnId: null,
    conversation: { id: 'tab-1' },
    machineId: 'a',
    machine: 'online',
    complete: true,
  },
});

describe('the machine channel of a chat the copy keeps', () => {
  afterEach(() => {
    hub.stop();
    resetCache();
    dropConversationData('tab-1');
    vi.restoreAllMocks();
  });

  beforeEach(() => {
    net.getPage.mockReset();
    resetCentral();
    forgetResume('a', 'conv:tab-1');
    for (const m of [...connectionStore.keys()]) connectionStore.delete(m);
    machinesStore.set('a', { features: ['snapshot-after'] } as never);
  });

  it('goes on from the copy newest entry', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    expect(waitsForCentral('a', 'tab-1')).toBe(true);
    net.getPage.mockResolvedValue(chat(['c:e1#0', 'c:e2#0', 'live:x']));
    await noteCentralCursor('a', 'tab-1');
    // The channel may be held by voice alone, without a mounted screen.
    expect(feedStore.get('tab-1')).toMatchObject({ machineId: 'a', source: 'cached', loaded: true });
    expect(entryStore.get(key('tab-1', 'c:e2#0'))).toBeDefined();
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBe('c:e2#0');
    expect(waitsForCentral('a', 'tab-1')).toBe(false);
  });

  it.each(['release', 'drop', 'stop'] as const)(
    'does not open a late socket or advance history after %s',
    async (action) => {
      keep();
      const ensure = vi.spyOn(hub, 'ensure');
      let finish!: (v: ReturnType<typeof chat>) => void;
      net.getPage.mockReturnValueOnce(new Promise((resolve) => (finish = resolve)));
      const close = hub.openConversation('a', 'tab-1');
      const reading = loadCentralChat('tab-1');
      expect(net.getPage).toHaveBeenCalledTimes(1);
      if (action === 'release') close();
      if (action === 'drop') hub.drop('a', null);
      if (action === 'stop') hub.stop();
      finish(chat(['c:e1#0']));
      await reading;
      await Promise.resolve();
      await Promise.resolve();
      expect(ensure).not.toHaveBeenCalled();
      expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();
      expect(feedStore.get('tab-1')?.loaded).toBe(false);
      close();
    },
  );

  it('lets a second holder finish the same request after the first closes', async () => {
    keep();
    const first = new AbortController();
    net.getPage.mockResolvedValue(chat(['c:e2#0']));
    const one = noteCentralCursor('a', 'tab-1', 3000, first.signal);
    const two = noteCentralCursor('a', 'tab-1');
    first.abort();
    await Promise.all([one, two]);
    expect(net.getPage).toHaveBeenCalledTimes(1);
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBe('c:e2#0');
  });

  it('does not advance from a different conversation or overwrite a feed moved during the GET', async () => {
    keep();
    const wrong = chat(['c:e1#0']);
    wrong.value.conversation.id = 'tab-2';
    net.getPage.mockResolvedValueOnce(wrong).mockResolvedValueOnce(chat(['c:e1#0']));
    await noteCentralCursor('a', 'tab-1');
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();
    const reading = noteCentralCursor('a', 'tab-1');
    const moved = ensureFeed('tab-1', 'b');
    await reading;
    expect(feedStore.get('tab-1')).toBe(moved);
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();
  });

  it('never resumes another machine from a namesake chat in the copy', async () => {
    keep();
    const other = chat(['c:e1#0']);
    other.value.machineId = 'b';
    net.getPage.mockResolvedValue(other);
    await noteCentralCursor('a', 'tab-1');
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();
  });

  it('does not wait for a runtime whose snapshot after an entry leaves out the turns it does not touch', () => {
    keep();
    machinesStore.set('a', { features: [] } as never);
    expect(waitsForCentral('a', 'tab-1')).toBe(false);
  });

  it('does not wait when the page keeps the chat or the copy does not keep the machine', () => {
    keep();
    noteLastEntry('a', 'conv:tab-1', 'c:e9#0');
    expect(waitsForCentral('a', 'tab-1')).toBe(false);
    forgetResume('a', 'conv:tab-1');
    centralStore.set({ enabled: true, off: new Set(), moved: new Set(), names: new Map(), on: new Set() });
    expect(waitsForCentral('a', 'tab-1')).toBe(false);
  });

  it('notes nothing for a machine that is off, a copy with nothing, or a copy that does not answer in time', async () => {
    keep(['a']);
    net.getPage.mockResolvedValue(chat(['c:e1#0']));
    await noteCentralCursor('a', 'tab-1');
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();

    keep();
    connectionStore.set('a', { k: 'live' } as never);
    net.getPage.mockResolvedValue(chat([]));
    await noteCentralCursor('a', 'tab-1');
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();

    net.getPage.mockReturnValue(new Promise(() => {}));
    await noteCentralCursor('a', 'tab-1', 10);
    expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBeNull();
  });

  it('asks the copy once for the chat newest page its feed and its channel both want', async () => {
    net.getPage.mockResolvedValue(chat(['c:e1#0']));
    await Promise.all([loadCentralChat('tab-2'), loadCentralChat('tab-2')]);
    expect(net.getPage).toHaveBeenCalledTimes(1);
    await loadCentralChat('tab-2', 'c:t1#0');
    expect(net.getPage).toHaveBeenCalledTimes(2);
  });
  it('shares a small first page, keeps the explicit older cursor and restores normal reads', async () => {
    keep();
    net.getPage.mockResolvedValue(chat(['c:e1#0']));
    setDataSaver(true);
    try {
      await Promise.all([loadCentralChat('tab-1'), noteCentralCursor('a', 'tab-1')]);
      expect(net.getPage).toHaveBeenCalledTimes(1);
      expect(net.getPage.mock.calls[0][0]).toContain('?limit=8&saveData=1&');
      expect(resumeOf('a', 'conv:tab-1').lastEntryId).toBe('c:e1#0');
      await loadCentralChat('tab-1', 'c:t1#0', 20);
      expect(net.getPage.mock.calls[1][0]).toContain('?limit=20&saveData=1&before=c%3At1%230');
    } finally {
      setDataSaver(false);
    }
    await loadCentralChat('tab-1');
    expect(net.getPage.mock.calls[2][0]).toContain('?limit=33&caps=');
  });
});
