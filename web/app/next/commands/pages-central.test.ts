import { beforeEach, describe, expect, it, vi } from 'vitest';

// HRN-879, spec v10: the history of a chat (older pages, a turn's steps) is read from the cluster's copy whatever the
// machine does; the machine is asked only for what the copy does not have yet, and never when it is off.

const net = vi.hoisted(() => ({ getPage: vi.fn() }));
vi.mock('@/next/core/net/http', () => ({ getPage: net.getPage, sendBody: vi.fn(), sendPage: vi.fn() }));
vi.mock('@/next/core/net/machine', () => ({
  gatewayPath: (p: string) => `/gw${p}`,
  machineApi: (m: string) => ({ http: (p: string) => `/m/${m}${p}` }),
}));

import { loadEntries, loadOlderTurns, loadOutput, loadRewound, searchMessages } from '@/next/commands/pages';
import { centralStore } from '@/next/stores/central';
import { connectionStore } from '@/next/stores/connection';
import { entryStore, feedStore, key, reloadStore, turnStore } from '@/next/stores/conversation';
import { forgetReads } from '@/next/stores/kept-reads';

const page = {
  turns: [],
  entries: [],
  beforeTurnId: null,
  conversation: { id: 'tab-1' },
  machineId: 'a',
  machine: 'online',
};
const urls = () => net.getPage.mock.calls.map((c) => c[0] as string);

const keep = (off: string[] = []) =>
  centralStore.set({
    enabled: true,
    off: new Set(off),
    moved: new Set(),
    names: new Map(),
    on: new Set(['a']),
  });

describe('a chat history from the cluster copy', () => {
  beforeEach(() => {
    net.getPage.mockReset();
    for (const id of [...entryStore.keys()]) entryStore.delete(id);
    for (const id of [...turnStore.keys()]) turnStore.delete(id);
    feedStore.delete('tab-1');
    reloadStore.delete('tab-1');
    for (const m of [...connectionStore.keys()]) connectionStore.delete(m);
  });

  it('falls back to the machine on a repeated cursor and stops if neither source advances', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    net.getPage.mockResolvedValue({ ok: true, value: { ...page, beforeTurnId: 't5' } });
    expect(await loadOlderTurns('a', 'tab-1', 't5')).toMatchObject({ r: 'failed' });
    expect(urls()).toHaveLength(2);
    expect(feedStore.get('tab-1')).toBeUndefined();
  });

  it('reads older turns from the copy while the cluster still calls the machine online', async () => {
    keep();
    connectionStore.set('a', { k: 'stale' } as never);
    net.getPage.mockResolvedValue({ ok: true, value: page });
    const res = await loadOlderTurns('a', 'tab-1', 't5');
    expect('ok' in res).toBe(true);
    expect(urls()).toEqual([
      '/gw/history/conversations/tab-1?limit=20&before=t5&caps=delegation,workflows,profiles,msgstatus,links,appssync,machineinfo,antigravity,runsin,designkey,projectremoved,nextprompt,gatereasons,modelswitch,historygone,modeltransfer',
    ]);
  });

  it('asks a machine that is there for a chat the copy does not have yet', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    net.getPage
      .mockResolvedValueOnce({ r: 'failed', code: 'http', status: 404 })
      .mockResolvedValueOnce({ ok: true, value: { turns: [], entries: [], beforeTurnId: null } });
    const res = await loadOlderTurns('a', 'tab-1', 't5');
    expect('ok' in res).toBe(true);
    expect(urls()[1]).toBe(
      '/m/a/conversations/tab-1/turns?before=t5&limit=20&caps=delegation,workflows,profiles,msgstatus,links,appssync,machineinfo,antigravity,runsin,designkey,projectremoved,nextprompt,gatereasons,modelswitch,historygone,modeltransfer',
    );
  });

  it('does not ask a machine that is off', async () => {
    keep(['a']);
    net.getPage.mockResolvedValue({ r: 'failed', code: 'http', status: 404 });
    const res = await loadOlderTurns('a', 'tab-1', 't5');
    expect('ok' in res).toBe(false);
    expect(urls()).toHaveLength(1);
  });

  it('reads a turn steps from the copy, and the turn under way from the machine', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    const step = { t: 'think', id: 'e1', turnId: 't1', at: 1, rev: 1, text: 'x' };
    net.getPage.mockResolvedValueOnce({ ok: true, value: { turnId: 't1', entries: [step] } });
    await loadEntries('a', 'tab-1', 't1');
    expect(urls()).toEqual(['/gw/history/conversations/tab-1/turns/t1/entries']);

    net.getPage.mockReset();
    net.getPage
      .mockResolvedValueOnce({ ok: true, value: { turnId: 't9', entries: [] } })
      .mockResolvedValueOnce({ ok: true, value: { turnId: 't9', entries: [{ ...step, turnId: 't9' }] } });
    await loadEntries('a', 'tab-1', 't9');
    expect(urls()).toEqual([
      '/gw/history/conversations/tab-1/turns/t9/entries',
      '/m/a/conversations/tab-1/turns/t9/entries',
    ]);
  });

  it('recovers a live turn when the copy only holds the last tool', async () => {
    keep();
    turnStore.set(key('tab-1', 'live'), {
      turn: { id: 'live', status: 'live', stepCount: 1 } as never,
      entryIds: [],
    });
    const tail = { t: 'tool', id: 'tool', turnId: 'live', at: 2, rev: 1 };
    const opener = { t: 'user', id: 'live', turnId: 'live', at: 1, rev: 1 };
    net.getPage
      .mockResolvedValueOnce({ ok: true, value: { turnId: 'live', entries: [tail] } })
      .mockResolvedValueOnce({ ok: true, value: { turnId: 'live', entries: [opener, tail] } });
    await loadEntries('a', 'tab-1', 'live');
    expect(turnStore.get(key('tab-1', 'live'))?.entryIds).toEqual(['live', 'tool']);
  });

  it('discards a late page after a rewind reuses the turn id', async () => {
    keep();
    const show = (startedAt: number) =>
      turnStore.set(key('tab-1', 't'), {
        turn: { id: 't', status: 'live', startedAt, stepCount: 1 } as never,
        entryIds: [],
      });
    show(10);
    const stale = { t: 'think', id: 'old', turnId: 't', at: 11, rev: 1 };
    net.getPage.mockResolvedValueOnce({ ok: true, value: { turnId: 't', entries: [stale] } });
    const pending = loadEntries('a', 'tab-1', 't');
    show(20);
    expect(await pending).toEqual({ r: 'refused', code: 'conflict' });
    expect(urls()).toHaveLength(1);
    expect(entryStore.get(key('tab-1', 'old'))).toBeUndefined();
    expect(turnStore.get(key('tab-1', 't'))?.entryIds).toEqual([]);
  });

  it('allows the step count to advance while a page of the same turn arrives', async () => {
    keep();
    const show = (stepCount: number) =>
      turnStore.set(key('tab-1', 't'), {
        turn: { id: 't', status: 'live', startedAt: 10, stepCount } as never,
        entryIds: [],
      });
    show(0);
    const entries = [
      { t: 'user', id: 't', turnId: 't', at: 10, rev: 1 },
      { t: 'think', id: 'step', turnId: 't', at: 11, rev: 1 },
    ];
    net.getPage.mockResolvedValueOnce({ ok: true, value: { turnId: 't', entries } });
    const pending = loadEntries('a', 'tab-1', 't');
    show(1);
    expect(await pending).toEqual({ ok: true, value: true });
    expect(turnStore.get(key('tab-1', 't'))?.entryIds).toEqual(['t', 'step']);
  });

  it('does not use an old session or a discarded feed to start a second request', async () => {
    keep();
    net.getPage.mockResolvedValue({ ok: true, value: { turnId: 't', entries: [] } });
    const first = loadEntries('a', 'tab-1', 't');
    forgetReads();
    expect(await first).toEqual({ r: 'refused', code: 'conflict' });
    const second = loadEntries('a', 'tab-1', 't');
    reloadStore.set('tab-1', 1);
    expect(await second).toEqual({ r: 'refused', code: 'conflict' });
    expect(urls()).toHaveLength(2);
  });

  it('requires a page of the requested turn and unique entries before trusting the copy', async () => {
    keep();
    const entry = { t: 'think', id: 'x', turnId: 't', at: 1, rev: 1 };
    for (const invalid of [
      { turnId: 'other', entries: [entry] },
      { turnId: 't', entries: [{ ...entry, turnId: 'other' }] },
      { turnId: 't', entries: [entry, entry] },
    ]) {
      net.getPage
        .mockResolvedValueOnce({ ok: true, value: invalid })
        .mockResolvedValueOnce({ ok: true, value: { turnId: 't', entries: [entry] } });
      expect(await loadEntries('a', 'tab-1', 't')).toEqual({ ok: true, value: true });
    }
    expect(urls().filter((url) => url.startsWith('/m/a/'))).toHaveLength(3);
    expect(turnStore.get(key('tab-1', 't'))?.entryIds).toEqual(['x']);
    expect(turnStore.has(key('tab-1', 'other'))).toBe(false);
  });

  it('rejects older pages of a different machine or conversation while offline', async () => {
    keep(['a']);
    for (const wrong of [
      { ...page, machineId: 'b' },
      { ...page, conversation: { id: 'tab-other' } },
    ]) {
      net.getPage.mockResolvedValueOnce({ ok: true, value: wrong });
      expect(await loadOlderTurns('a', 'tab-1', 't')).toMatchObject({ r: 'failed' });
    }
    expect(urls()).toHaveLength(2);
  });

  it('keeps new tool output when its old full text arrives late', async () => {
    keep();
    const k = key('tab-1', 'tool');
    const old = { t: 'tool', id: 'tool', turnId: 't', rev: 1 };
    const next = { ...old, rev: 2, output: { text: 'fresh', truncated: null } };
    entryStore.set(k, old as never);
    net.getPage.mockResolvedValueOnce({
      ok: true,
      value: { entryId: 'tool', output: { text: 'old', truncated: null } },
    });
    const pending = loadOutput('a', 'tab-1', 'tool');
    entryStore.set(k, next as never);
    expect(await pending).toEqual({ r: 'refused', code: 'conflict' });
    expect(entryStore.get(k)).toBe(next);
  });

  it('asks a machine that is there for the steps of a turn the copy holds fewer of than the turn counts', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    turnStore.set(key('tab-1', 't3'), { turn: { id: 't3', stepCount: 5 } as never, entryIds: [] });
    const answer = { t: 'say', id: 'e9', turnId: 't3', at: 1, rev: 1, text: 'done' };
    net.getPage
      .mockResolvedValueOnce({ ok: true, value: { turnId: 't3', entries: [answer] } })
      .mockResolvedValueOnce({ ok: true, value: { turnId: 't3', entries: [answer] } });
    await loadEntries('a', 'tab-1', 't3');
    expect(urls()).toEqual([
      '/gw/history/conversations/tab-1/turns/t3/entries',
      '/m/a/conversations/tab-1/turns/t3/entries',
    ]);

    // With the machine off, what the copy holds is what there is.
    net.getPage.mockReset();
    keep(['a']);
    connectionStore.delete('a');
    net.getPage.mockResolvedValueOnce({ ok: true, value: { turnId: 't3', entries: [answer] } });
    await loadEntries('a', 'tab-1', 't3');
    expect(urls()).toEqual(['/gw/history/conversations/tab-1/turns/t3/entries']);
  });

  it('goes to the machine as before when the copy is off for the person', async () => {
    centralStore.set({ enabled: false, off: new Set(), moved: new Set(), names: new Map(), on: new Set() });
    connectionStore.set('a', { k: 'live' } as never);
    net.getPage.mockResolvedValue({ ok: true, value: { turns: [], entries: [], beforeTurnId: null } });
    await loadOlderTurns('a', 'tab-1', 't5');
    expect(urls()).toEqual([
      '/m/a/conversations/tab-1/turns?before=t5&limit=20&caps=delegation,workflows,profiles,msgstatus,links,appssync,machineinfo,antigravity,runsin,designkey,projectremoved,nextprompt,gatereasons,modelswitch,historygone,modeltransfer',
    ]);
  });

  it('asks a machine that is there for turns older than what the copy keeps of a chat it does not hold whole', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    net.getPage
      .mockResolvedValueOnce({ ok: true, value: { ...page, complete: false } })
      .mockResolvedValueOnce({ ok: true, value: { turns: [], entries: [], beforeTurnId: null } });
    await loadOlderTurns('a', 'tab-1', 't0');
    expect(urls()[1]).toBe(
      '/m/a/conversations/tab-1/turns?before=t0&limit=20&caps=delegation,workflows,profiles,msgstatus,links,appssync,machineinfo,antigravity,runsin,designkey,projectremoved,nextprompt,gatereasons,modelswitch,historygone,modeltransfer',
    );
  });

  it('reads a tool whole output from the copy, and from the machine only what the copy has not whole yet', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    const whole = { entryId: 'e1', output: { text: 'all of it', truncated: null } };
    net.getPage.mockResolvedValueOnce({ ok: true, value: whole });
    expect(await loadOutput('a', 'tab-1', 'e1')).toEqual({ ok: true, value: whole });
    expect(urls()).toEqual(['/gw/history/conversations/tab-1/entries/e1/output']);

    net.getPage.mockReset();
    const head = { entryId: 'e2', output: { text: 'the head', truncated: { shown: 8, total: 9000 } } };
    net.getPage
      .mockResolvedValueOnce({ ok: true, value: head })
      .mockResolvedValueOnce({ ok: true, value: whole });
    await loadOutput('a', 'tab-1', 'e2');
    expect(urls()).toEqual([
      '/gw/history/conversations/tab-1/entries/e2/output',
      '/m/a/conversations/tab-1/entries/e2/output',
    ]);

    // The machine is off: what the copy has is all there is, and the machine is not asked.
    keep(['a']);
    connectionStore.set('a', { k: 'stale' } as never);
    net.getPage.mockReset();
    net.getPage.mockResolvedValueOnce({ ok: true, value: head });
    expect(await loadOutput('a', 'tab-1', 'e2')).toEqual({ ok: true, value: head });
    expect(urls()).toHaveLength(1);
  });

  it('ends the feed at what the copy keeps while the machine is off', async () => {
    keep(['a']);
    net.getPage.mockResolvedValue({ ok: true, value: { ...page, complete: false } });
    const res = await loadOlderTurns('a', 'tab-1', 't0');
    expect('ok' in res).toBe(true);
    expect(urls()).toHaveLength(1);
  });

  it('searches the copy, and the machine only when the copy finds nothing and the machine is there', async () => {
    keep();
    connectionStore.set('a', { k: 'live' } as never);
    const hit = { convId: 'tab-1', entryId: 'e1', turnId: 't1', at: 1, role: 'user', snippet: 'ёлка' };
    net.getPage.mockResolvedValueOnce({ ok: true, value: { query: 'ёлка', hits: [hit], indexing: false } });
    await searchMessages('a', 'ёлка', 30);
    expect(urls()).toEqual([`/gw/history/search?q=${encodeURIComponent('ёлка')}&limit=30&machine=a`]);

    net.getPage.mockReset();
    net.getPage
      .mockResolvedValueOnce({ ok: true, value: { query: 'x', hits: [], indexing: false } })
      .mockResolvedValueOnce({ ok: true, value: { query: 'x', hits: [hit], indexing: false } });
    await searchMessages('a', 'x', 30);
    expect(urls()[1]).toBe('/m/a/search?q=x&limit=30');

    net.getPage.mockReset();
    keep(['a']);
    connectionStore.set('a', { k: 'stale' } as never);
    net.getPage.mockResolvedValueOnce({ ok: true, value: { query: 'x', hits: [], indexing: false } });
    await searchMessages('a', 'x', 30);
    expect(urls()).toHaveLength(1);
  });

  it('reads the turns a rewind left behind from the copy, with the machine off too', async () => {
    keep(['a']);
    net.getPage.mockResolvedValueOnce({
      ok: true,
      value: { turns: [{ id: 't2' }], entries: [], beforeTurnId: null },
    });
    await loadRewound('a', 'tab-1', 0);
    expect(urls()).toEqual([
      '/gw/history/conversations/tab-1/rewinds/0/turns?caps=delegation,workflows,profiles,msgstatus,links,appssync,machineinfo,antigravity,runsin,designkey,projectremoved,nextprompt,gatereasons,modelswitch,historygone,modeltransfer',
    ]);
  });
});
