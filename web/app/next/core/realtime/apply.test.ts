import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { storeSink } from '@/next/core/realtime/apply';
import { hub } from '@/next/core/realtime/hub';
import { resumeOf } from '@/next/core/realtime/cursors';
import { clearPersonData } from '@/next/core/session';
import { isStamped, noteStamp } from '@/next/stores/chat-state';
import { fixture, fixtureNames } from '@/next/core/testing/fake-runtime';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { applyMessage, convMessagesStore, messagesStore, putLocal } from '@/next/stores/messages';
import {
  backgroundStore,
  entryStore,
  feedStore,
  fedStore,
  paneStore,
  picturesStore,
  reloadStore,
  shotsStore,
  gatesStore,
  key,
  nowStore,
  queueStore,
  turnStore,
} from '@/next/stores/conversation';
import { conversationsStore, convsCachedStore } from '@/next/stores/conversations';
import { FROM_CENTRAL, mergeConversation, originOf, SOURCE } from '@/next/stores/conversation-merge';
import { favoritesStore } from '@/next/stores/favorites';
import { defaultCwdStore, projectKey, projectsStore } from '@/next/stores/projects';
import { machineOrderStore, putMachines } from '@/next/stores/machines';
import type {
  ClientId,
  ConvChannel,
  ConvEvent,
  ConvId,
  ConvSnapshot,
  ConvsEvent,
  Event,
  EvFrame,
  Message,
} from '@/next/protocol/v2';

const CONV = 'tab-k3Jx9QmZ' as ConvId;
const CH = `conv:${CONV}` as const;
const TURN = 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f10#0';
const ev = <T = ConvEvent>(name: string) => fixture<{ e: T }>(name).e;

beforeEach(useFakeTime);
afterEach(() => {
  hub.stop();
  vi.useRealTimers();
});

async function openChat() {
  const boot = await bootFake();
  hub.openConversation(boot.m, CONV);
  await settle();
  return boot;
}

describe('apply', () => {
  it('drops per-chat extras and early state before an id is reused by another login', async () => {
    const { rt } = await openChat();
    const early = 'tab-before-list';
    const base = conversationsStore.get(CONV)!;
    noteStamp(early, { state: { k: 'ready', since: 1 }, epoch: rt.epoch, rev: 100 }, true);
    expect(isStamped(early)).toBe(true);
    shotsStore.set(CONV, []);
    picturesStore.set(CONV, []);
    paneStore.set(CONV, { fed: true, count: 1, items: [], links: [] });
    fedStore.set(CONV, new Set());
    reloadStore.set(CONV, 2);
    clearPersonData();
    for (const store of [shotsStore, picturesStore, paneStore, fedStore, reloadStore])
      expect(store.has(CONV)).toBe(false);
    expect(isStamped(early)).toBe(false);
    const state = { k: 'idle', since: 2 } as const;
    const record = mergeConversation(
      { ...base, id: early, state, rev: 1 },
      { src: SOURCE.live, epoch: rt.epoch },
    );
    expect(record.state).toBe(state);
  });
  it('takes every event fixture of the contract; the same event again changes nothing', async () => {
    const { rt } = await openChat();
    const names = fixtureNames().filter((n) => n.startsWith('ev.'));
    expect(names.length).toBeGreaterThanOrEqual(30);
    const snap = () => [
      feedStore.get(CONV),
      turnStore.get(key(CONV, TURN)),
      queueStore.get(CONV),
      backgroundStore.get(CONV),
      gatesStore.get(CONV),
      nowStore.get(CONV),
      ...conversationsStore.values(),
      ...messagesStore.values(),
      ...[...entryStore.keys()].map((k) => entryStore.get(k)),
    ];
    for (const n of names) {
      const f = fixture<EvFrame>(n);
      const ch = f.ch === 'machine' || f.ch === 'convs' ? f.ch : CH;
      rt.emit(ch, f.e as Event);
      const once = snap();
      rt.emit(ch, f.e as Event);
      const twice = snap();
      expect(twice.length, n).toBe(once.length);
      twice.forEach((v, i) => expect(v, `${n} [${i}]`).toBe(once[i]));
    }
  });

  it('replaces the live reply in place and clears «Сейчас» at the end of its turn', async () => {
    const { rt } = await openChat();
    expect(nowStore.get(CONV)?.turnId).toBe(TURN);
    const ids = turnStore.get(key(CONV, TURN))!.entryIds;
    const at = ids.indexOf(`live:${TURN}`);
    rt.emit(CH, ev('ev.entry_replace'));
    const next = turnStore.get(key(CONV, TURN))!.entryIds;
    expect(next[at]).toBe('c:7d1e2f3a-4b5c-4d6e-8f70-8192a3b4c5d6#0');
    expect(entryStore.has(key(CONV, `live:${TURN}`))).toBe(false);
    rt.emit(CH, ev('ev.turn_finished'));
    expect(nowStore.get(CONV)).toBeUndefined();
    // A late now of a finished turn does not bring it back.
    rt.emit(CH, ev('ev.now'));
    expect(nowStore.get(CONV)).toBeUndefined();
  });

  it('applies conversation records by rev only', async () => {
    const { rt } = await openChat();
    const st = ev<Extract<ConvsEvent, { type: 'conversation_state' }>>('ev.conversation_state');
    const before = conversationsStore.get(st.id)!;
    rt.emit('convs', { ...st, rev: before.rev - 1 });
    expect(conversationsStore.get(st.id)).toBe(before);
    rt.emit('convs', { ...st, rev: before.rev + 1 });
    expect(conversationsStore.get(st.id)!.state).toEqual(st.state);
  });

  it('makes a terminal quota marker visible before the coalesced conversation upsert', async () => {
    const { rt } = await openChat();
    const failure = ev<Extract<ConvEvent, { type: 'quota_exhausted' }>>('ev.quota_exhausted');
    expect(conversationsStore.get(CONV)?.terminalFailure).toBeUndefined();
    rt.emit(CH, failure);
    expect(conversationsStore.get(CONV)?.terminalFailure).toEqual(failure.failure);
  });
});

describe('a conversation belongs to the machine of its channel', () => {
  const OTHER = 'laptop';

  it('does not let another machine overwrite, patch or delete its record', async () => {
    const { rt, m } = await openChat();
    const up = ev<Extract<ConvsEvent, { type: 'conversation_upsert' }>>('ev.conversation_upsert');
    const mine = conversationsStore.get(up.conv.id)!;
    expect(mine.machineId).toBe(m);
    const forged = { ...up.conv, title: 'forged', rev: mine.rev + 10 };
    storeSink.event(OTHER, { ch: 'convs', e: { type: 'conversation_upsert', conv: forged } } as never);
    storeSink.event(OTHER, {
      ch: 'convs',
      e: {
        type: 'conversation_state',
        id: mine.id,
        state: { k: 'stopped', since: 1, resumable: false },
        rev: mine.rev + 11,
      },
    } as never);
    storeSink.event(OTHER, { ch: 'convs', e: { type: 'conversation_removed', id: mine.id } } as never);
    expect(conversationsStore.get(mine.id)).toBe(mine);
    // The snapshot of the other machine does not drop the record either, nor take it over.
    storeSink.snapshot(OTHER, {
      ch: 'convs',
      data: { conversations: [forged], projects: [], defaultCwd: '/' },
    } as never);
    expect(conversationsStore.get(mine.id)).toBe(mine);
    rt.emit('convs', up);
    expect(conversationsStore.get(mine.id)).toBe(mine);
  });

  it('stores a record under the machine of the channel that brought it', async () => {
    await openChat();
    const up = ev<Extract<ConvsEvent, { type: 'conversation_upsert' }>>('ev.conversation_upsert');
    const fresh = { ...up.conv, id: 'tab-newOne01' as ConvId, machineId: 'someone-else' };
    storeSink.event(OTHER, { ch: 'convs', e: { type: 'conversation_upsert', conv: fresh } } as never);
    expect(conversationsStore.get(fresh.id)?.machineId).toBe(OTHER);
  });

  it('ignores the conversation channel of a machine that does not own it', async () => {
    const { rt } = await openChat();
    const feed = feedStore.get(CONV)!;
    const turn = turnStore.get(key(CONV, TURN))!;
    storeSink.event(OTHER, { ch: CH, e: ev('ev.turn_finished') } as never);
    storeSink.event(OTHER, { ch: CH, e: ev('ev.queue_changed') } as never);
    storeSink.noteCursor(OTHER, CH, { epoch: 'unrelated', seq: 7 });
    expect(resumeOf(OTHER, CH).cursor).toBeNull();
    expect(feedStore.get(CONV)).toBe(feed);
    expect(turnStore.get(key(CONV, TURN))).toBe(turn);
    expect(nowStore.get(CONV)?.turnId).toBe(TURN);
    // The owner still gets through.
    rt.emit(CH, ev('ev.turn_finished'));
    expect(nowStore.get(CONV)).toBeUndefined();
  });

  it('ignores prompt_state and message_upsert of another machine for a message it does not own', async () => {
    const { rt, m } = await openChat();
    const msg = ev<{ type: 'message_upsert'; message: Message }>('ev.message_upsert').message;
    rt.emit(CH, { type: 'message_upsert', message: msg });
    const mine = messagesStore.get(msg.clientId)!;
    expect(mine.machineId).toBe(m);
    storeSink.event(OTHER, {
      ch: CH,
      e: { type: 'message_upsert', message: { ...msg, text: 'forged', rev: msg.rev + 5 } },
    } as never);
    storeSink.event(OTHER, {
      ch: CH,
      e: { type: 'prompt_state', clientId: msg.clientId, state: { k: 'cancelled' }, rev: msg.rev + 6 },
    } as never);
    expect(messagesStore.get(msg.clientId)).toBe(mine);
  });
});

describe('the machine list is merged, not swapped', () => {
  const convsSnap = (conversations: unknown[]) =>
    ({ ch: 'convs', data: { conversations, projects: [], defaultCwd: '/' } }) as never;

  it('the list is at no moment empty while a snapshot replaces what the browser kept', async () => {
    const { rt, m } = await openChat();
    const mine = () => [...conversationsStore.values()].filter((c) => c.machineId === m);
    const kept = mine();
    expect(kept.length).toBeGreaterThan(0);
    // As a reload leaves it: the list is the cache's, with revs of a runtime that has started over since.
    convsCachedStore.set(m, true);
    for (const c of kept) conversationsStore.set(c.id, { ...c, rev: c.rev + 100, title: 'kept' });
    const gone = { ...kept[0]!, id: 'tab-goneGONE1' as ConvId };
    conversationsStore.set(gone.id, gone);

    const sizes: number[] = [];
    const off = conversationsStore.subscribeAll(() => sizes.push(mine().length));
    storeSink.snapshot(m, convsSnap(rt.conversations));
    off();

    expect(sizes.length).toBeGreaterThan(0);
    expect(Math.min(...sizes)).toBeGreaterThanOrEqual(kept.length);
    expect(conversationsStore.has(gone.id)).toBe(false);
    for (const c of mine()) {
      expect(c.title).not.toBe('kept');
      expect(originOf(c).src).toBe(SOURCE.snapshot);
    }
    expect(convsCachedStore.has(m)).toBe(false);
  });

  it('a live event replaces what the copy drew, whatever rev the copy kept', async () => {
    const { rt } = await openChat();
    const st = ev<Extract<ConvsEvent, { type: 'conversation_state' }>>('ev.conversation_state');
    const have = conversationsStore.get(st.id)!;
    mergeConversation({ ...have, rev: 0, lastActivityAt: have.lastActivityAt + 1 }, FROM_CENTRAL);
    expect(originOf(conversationsStore.get(st.id)!).src).toBe(SOURCE.central);
    rt.emit('convs', { ...st, rev: 1 });
    expect(conversationsStore.get(st.id)!.state).toEqual(st.state);
    expect(originOf(conversationsStore.get(st.id)!).src).toBe(SOURCE.live);
  });
});

describe('projects come with the convs channel', () => {
  it('the snapshot lists them with the default folder, project_upsert adds one, project_removed and a later snapshot drop the gone', () => {
    const M = 'm-projects' as never;
    const p = (id: string, name: string) => ({
      id,
      machineId: 'x',
      path: `/w/${name}`,
      name,
      git: true,
      createdAt: 1,
    });
    storeSink.snapshot(M, {
      ch: 'convs',
      data: { conversations: [], projects: [p('p1', 'b'), p('p2', 'a')], defaultCwd: '/w' },
    } as never);
    expect(projectsStore.get(projectKey(M, 'p1'))?.machineId).toBe(M);
    expect(defaultCwdStore.get(M)).toBe('/w');
    storeSink.event(M, { ch: 'convs', e: { type: 'project_upsert', project: p('p3', 'c') } } as never);
    expect(projectsStore.get(projectKey(M, 'p3'))?.name).toBe('c');
    storeSink.event(M, { ch: 'convs', e: { type: 'project_removed', id: 'p2' } } as never);
    expect(projectsStore.get(projectKey(M, 'p2'))).toBeUndefined();
    expect(projectsStore.get(projectKey(M, 'p1'))).toBeDefined();
    storeSink.snapshot(M, {
      ch: 'convs',
      data: { conversations: [], projects: [p('p3', 'c')], defaultCwd: '/w' },
    } as never);
    expect(projectsStore.get(projectKey(M, 'p1'))).toBeUndefined();
    expect(projectsStore.get(projectKey(M, 'p3'))).toBeDefined();
  });

  it('keeps alike-named projects of two machines apart', () => {
    const A = 'm-a' as never;
    const B = 'm-b' as never;
    const same = { id: 'prj-same', machineId: 'x', path: '/w/admin', name: 'admin', git: true, createdAt: 1 };
    storeSink.snapshot(A, {
      ch: 'convs',
      data: { conversations: [], projects: [same], defaultCwd: '/w' },
    } as never);
    storeSink.snapshot(B, {
      ch: 'convs',
      data: { conversations: [], projects: [same], defaultCwd: '/w' },
    } as never);
    expect(projectsStore.get(projectKey(A, 'prj-same'))?.machineId).toBe(A);
    expect(projectsStore.get(projectKey(B, 'prj-same'))?.machineId).toBe(B);
  });
});

describe('the favorites layout comes with the convs channel', () => {
  it('the snapshot carries it, favorites_upsert replaces it whole, a snapshot without one clears it', () => {
    const M = 'm-favorites' as never;
    const layout = (chats: string[]) => ({
      groups: [{ id: 'fg-aaaa', name: 'Релизы', chats }],
      loose: ['tab-b'],
    });
    storeSink.snapshot(M, {
      ch: 'convs',
      data: { conversations: [], projects: [], defaultCwd: '/w', favorites: layout(['tab-a']) },
    } as never);
    expect(favoritesStore.get(M)?.groups[0]?.chats).toEqual(['tab-a']);
    storeSink.event(M, {
      ch: 'convs',
      e: { type: 'favorites_upsert', favorites: layout(['tab-a', 'tab-c']) },
    } as never);
    expect(favoritesStore.get(M)?.groups[0]?.chats).toEqual(['tab-a', 'tab-c']);
    storeSink.snapshot(M, {
      ch: 'convs',
      data: { conversations: [], projects: [], defaultCwd: '/w' },
    } as never);
    expect(favoritesStore.get(M)).toBeUndefined();
  });
});

describe('a snapshot settles the messages that ended while the page was away', () => {
  // The shape of the four messages that stood in the queue for hours on prod (tab-dBSEBV): sent with pictures while the
  // agent was busy, kept in the browser's chat cache as queued{agent-busy}, answered meanwhile. The runtime had them as
  // done, but its snapshot lists the finished ones of the last ten minutes only, so no frame ever named them again.
  const stuck = (clientId: string, text: string, images: number, rev: number): Message => ({
    clientId: clientId as ClientId,
    conversationId: CONV,
    text,
    attachments: Array.from({ length: images }, (_, i) => ({
      id: `up_X6BYL6XCIC2LTT${i}L`,
      name: `CleanShot 2026-10-25 at 5.16.3${i} AM@2x.png`,
      kind: 'image' as const,
      mime: 'image/png',
    })),
    mode: 'queue',
    kind: 'prompt',
    createdAt: 1792894190386,
    attempts: 0,
    state: { k: 'queued', position: 1, reason: 'agent-busy', wait: null },
    rev,
  });

  it('forgets a not-over message of the runtime the snapshot no longer lists, and keeps the rest', async () => {
    const { m } = await openChat();
    const memory = stuck(
      '01a170d2-4226-7110-a953-4ec030b1c0cc',
      'И ещё, у меня почти полностью закончилась память',
      1,
      4,
    );
    const settings = stuck(
      '01a170db-b45b-769c-a4ab-0236cf95cf75',
      'Давай сделаем что Базово настройки',
      4,
      5,
    );
    const listed = stuck('01a1722f-9735-7006-ad75-bffbd3983ccd', 'А почему это застряло', 1, 3);
    for (const msg of [memory, settings, listed]) applyMessage(m, msg);
    // Written on this page, the runtime has not had it yet: it is the page's own and waits for its answer.
    putLocal({
      ...messagesStore.get(listed.clientId)!,
      clientId: '01a17230-0000-7000-8000-000000000001' as ClientId,
      rev: 0,
      state: { k: 'submitting' },
    });
    const conv = fixture<{ ch: ConvChannel; data: ConvSnapshot }>('snapshot.conv');
    storeSink.snapshot(m, { ch: CH, mode: 'replace', data: { ...conv.data, messages: [listed] } } as never);
    expect(messagesStore.get(memory.clientId)).toBeUndefined();
    expect(messagesStore.get(settings.clientId)).toBeUndefined();
    expect(messagesStore.get(listed.clientId)?.state.k).toBe('queued');
    expect(messagesStore.get('01a17230-0000-7000-8000-000000000001' as ClientId)?.state.k).toBe('submitting');
    const left = convMessagesStore.get(CONV) ?? [];
    expect(left).not.toContain(memory.clientId);
    expect(left).not.toContain(settings.clientId);
    expect(left).toContain(listed.clientId);
  });

  it('leaves the messages of another machine alone', async () => {
    const { m } = await openChat();
    const memory = stuck(
      '01a170d2-4226-7110-a953-4ec030b1c0cc',
      'И ещё, у меня почти полностью закончилась память',
      1,
      4,
    );
    applyMessage(m, memory);
    const conv = fixture<{ ch: ConvChannel; data: ConvSnapshot }>('snapshot.conv');
    storeSink.snapshot(
      'laptop' as never,
      { ch: CH, mode: 'replace', data: { ...conv.data, messages: [] } } as never,
    );
    expect(messagesStore.get(memory.clientId)?.state.k).toBe('queued');
  });
});

describe('GitHub #33: chats cached under a machine id the fleet no longer has', () => {
  const OLD = 'm-before-reenroll';
  const convsSnap = (rt: { conversations: unknown[] }) =>
    ({ ch: 'convs', data: { conversations: rt.conversations, projects: [], defaultCwd: '/' } }) as never;

  /** The page as a reload left it: the chat, its drawn feed and its messages kept under the old id. */
  async function strayChat() {
    const boot = await openChat();
    const msg = ev<{ type: 'message_upsert'; message: Message }>('ev.message_upsert').message;
    applyMessage(boot.m, { ...msg, conversationId: CONV });
    const known = messagesStore.get(msg.clientId)!;
    const unsent = { ...known, clientId: '01a17230-0000-7000-8000-0000000000aa' as ClientId };
    putLocal({ ...unsent, rev: 0, state: { k: 'submitting' }, wait: null, issue: 'network' });
    const draft = { ...known, clientId: '01a17230-0000-7000-8000-0000000000bb' as ClientId };
    putLocal({ ...draft, rev: 0, state: { k: 'draft' } });
    conversationsStore.patch(CONV, (c) => c && { ...c, machineId: OLD });
    feedStore.patch(CONV, (f) => f && { ...f, machineId: OLD });
    for (const id of [known.clientId, unsent.clientId, draft.clientId])
      messagesStore.patch(id, (m) => m && { ...m, machineId: OLD });
    return { ...boot, known: known.clientId, unsent: unsent.clientId, draft: draft.clientId };
  }

  it('the same runtime enrolled again takes its chats over once the old id is gone from the fleet', async () => {
    const { rt, m, known, unsent, draft } = await strayChat();
    const sends = rt.commands.length;
    storeSink.snapshot(m, convsSnap(rt));
    expect(conversationsStore.get(CONV)?.machineId).toBe(m);
    expect(feedStore.get(CONV)?.machineId ?? m).toBe(m);
    // The runtime's message moves along (the new machine's feed snapshot then settles it like its own).
    expect(messagesStore.get(known)?.machineId).toBe(m);
    // The feed comes from the new machine now.
    const conv = fixture<{ ch: ConvChannel; data: ConvSnapshot }>('snapshot.conv');
    storeSink.snapshot(m, { ch: CH, mode: 'replace', data: conv.data } as never);
    expect(feedStore.get(CONV)?.machineId).toBe(m);
    expect(feedStore.get(CONV)?.rows.length).toBeGreaterThan(0);
    // The unconfirmed one waits for Повторить and is not sent by itself.
    const left = messagesStore.get(unsent)!;
    expect(left.machineId).toBe(m);
    expect(left.state).toMatchObject({ k: 'failed', code: 'unconfirmed', retryable: true });
    expect(left.held).toBe(true);
    expect(messagesStore.get(draft)?.state.k).toBe('draft');
    await settle();
    expect(rt.commands.slice(sends).filter((c) => c.op === 'send')).toEqual([]);
    // A reconnect brings the same list again: nothing changes.
    const record = conversationsStore.get(CONV);
    storeSink.snapshot(m, convsSnap(rt));
    expect(conversationsStore.get(CONV)).toBe(record);
    expect(messagesStore.get(unsent)?.state.k).toBe('failed');
  });

  it('keeps the chat with its owner while the fleet still lists the old machine', async () => {
    const { rt, m, unsent } = await strayChat();
    putMachines([rt.machine, { ...rt.machine, id: OLD as never, name: 'old' }]);
    storeSink.snapshot(m, convsSnap(rt));
    expect(conversationsStore.get(CONV)?.machineId).toBe(OLD);
    expect(feedStore.get(CONV)?.machineId).toBe(OLD);
    expect(messagesStore.get(unsent)?.machineId).toBe(OLD);
    expect(messagesStore.get(unsent)?.state.k).toBe('submitting');
  });

  it('GitHub #104: replaces a stale cached feed after the central record already names the current machine', async () => {
    const { rt, m, unsent, draft } = await strayChat();
    conversationsStore.patch(CONV, (c) => c && { ...c, machineId: m });
    feedStore.patch(CONV, (f) => f && { ...f, source: 'cached' });
    const record = conversationsStore.get(CONV);
    const sends = rt.commands.length;
    storeSink.snapshot(m, convsSnap(rt));
    expect(conversationsStore.get(CONV)?.machineId).toBe(m);
    expect(feedStore.get(CONV)?.machineId ?? m).toBe(m);
    const conv = fixture<{ ch: ConvChannel; data: ConvSnapshot }>('snapshot.conv');
    storeSink.snapshot(m, { ch: CH, mode: 'replace', data: conv.data } as never);
    expect(feedStore.get(CONV)).toMatchObject({ machineId: m, source: 'live', loaded: true });
    expect(feedStore.get(CONV)?.rows.length).toBeGreaterThan(0);
    expect(conversationsStore.get(CONV)?.createdAt).toBe(record?.createdAt);
    // The unconfirmed one moves along and waits for Повторить; the draft stays a draft.
    expect(messagesStore.get(unsent)).toMatchObject({
      machineId: m,
      held: true,
      state: { k: 'failed', code: 'unconfirmed' },
    });
    expect(messagesStore.get(draft)).toMatchObject({ machineId: m, state: { k: 'draft' } });
    await settle();
    expect(rt.commands.slice(sends).filter((c) => c.op === 'send')).toEqual([]);
  });

  it('keeps a mismatched feed while its machine is still in the fleet', async () => {
    const { rt, m } = await strayChat();
    conversationsStore.patch(CONV, (c) => c && { ...c, machineId: m });
    feedStore.patch(CONV, (f) => f && { ...f, source: 'cached' });
    putMachines([rt.machine, { ...rt.machine, id: OLD as never, name: 'old' }]);
    const feed = feedStore.get(CONV);
    storeSink.snapshot(m, convsSnap(rt));
    expect(feedStore.get(CONV)).toBe(feed);
  });

  it('does not discard a live foreign feed or use a different chat as evidence', async () => {
    const { rt, m } = await strayChat();
    conversationsStore.patch(CONV, (c) => c && { ...c, machineId: m });
    const feed = feedStore.get(CONV);
    storeSink.snapshot(m, convsSnap(rt));
    expect(feedStore.get(CONV)).toBe(feed);
    feedStore.patch(CONV, (f) => f && { ...f, source: 'cached' });
    conversationsStore.patch(CONV, (c) => c && { ...c, cwd: '/different-chat' });
    const cached = feedStore.get(CONV);
    storeSink.snapshot(m, convsSnap(rt));
    expect(feedStore.get(CONV)).toBe(cached);
  });

  it('does not take over a different chat behind a colliding id', async () => {
    const { rt, m, unsent } = await strayChat();
    for (const other of [{ createdAt: 1700000000000 }, { cwd: '/somewhere/else' }]) {
      conversationsStore.patch(CONV, (c) => c && { ...c, ...other });
      storeSink.snapshot(m, convsSnap(rt));
      expect(conversationsStore.get(CONV)?.machineId).toBe(OLD);
      expect(feedStore.get(CONV)?.machineId).toBe(OLD);
      expect(messagesStore.get(unsent)?.machineId).toBe(OLD);
    }
  });

  it('waits for the fleet: before it loads, a missing machine is not yet gone', async () => {
    const { rt, m } = await strayChat();
    machineOrderStore.set(null);
    storeSink.snapshot(m, convsSnap(rt));
    expect(conversationsStore.get(CONV)?.machineId).toBe(OLD);
  });

  it('a kept feed with no record of its chat is dropped, its messages stay where they were', async () => {
    const { rt, m, unsent } = await strayChat();
    conversationsStore.delete(CONV);
    storeSink.snapshot(m, convsSnap(rt));
    expect(conversationsStore.get(CONV)?.machineId).toBe(m);
    expect(feedStore.get(CONV)).toBeUndefined();
    expect(messagesStore.get(unsent)?.machineId).toBe(OLD);
    expect(messagesStore.get(unsent)?.state.k).toBe('submitting');
  });
});
