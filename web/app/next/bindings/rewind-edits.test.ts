import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  editDraft,
  editSending,
  keepEdit,
  seenEdit,
  sendEdit,
  turnsFrom,
  undoEdit,
  watchEdit,
} from '@/next/bindings/rewind-edits';
import { loadRewindPlan } from '@/next/commands';
import { LONG_OP_MS } from '@/next/commands/run';
import { memoryKV, startPersistence } from '@/next/core/persist';
import { hub } from '@/next/core/realtime/hub';
import { bootFake, settle, useFakeTime } from '@/next/core/testing/setup';
import { setFetch } from '@/next/core/net/http';
import { pinLocale } from '@/next/i18n';
import { feedStore } from '@/next/stores/conversation';
import { draftsStore } from '@/next/stores/drafts';
import type { CmdResult, ConvId } from '@/next/protocol/v2';

const CONV = 'tab-k3Jx9QmZ' as ConvId;
const TURN = 'c:3f1d2a9e-7c41-4b8e-9a51-0d6c2b7e8f10#0';

pinLocale('ru');
beforeEach(useFakeTime);
afterEach(() => {
  hub.stop();
  for (const k of [...draftsStore.keys()]) draftsStore.delete(k);
  vi.useRealTimers();
});

const chat = async () => {
  const boot = await bootFake();
  hub.openConversation(boot.m, CONV);
  await settle();
  return boot;
};
type Rt = Awaited<ReturnType<typeof bootFake>>['rt'];
const queued = (): CmdResult => ({ r: 'queued', ch: `conv:${CONV}`, seq: 1 });
/** The runtime is still at it: the first n answers are its budget running out. */
const slowly = (rt: Rt, op: 'rewind' | 'rewind.undo', n: number, end: () => CmdResult = queued) => {
  let left = n;
  rt.handlers.set(op, () => (left-- > 0 ? { r: 'refused', code: 'timeout' } : end()));
};
const opIds = (rt: Rt, op: string) => rt.commands.filter((c) => c.op === op).map((c) => c.body.opId);

describe('an edit of an earlier message', () => {
  it('that outlasts the answer’s term is followed to its end under one opId, not told as failed', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', 4);
    keepEdit(CONV, TURN, 'иначе');
    const ended = vi.fn();
    const sent = sendEdit(m, CONV, TURN, 'иначе', true).then(ended);
    await vi.advanceTimersByTimeAsync(2000);
    expect(ended).not.toHaveBeenCalled();
    expect(editDraft(CONV, TURN)).toBe('иначе');
    await vi.advanceTimersByTimeAsync(60_000);
    await sent;
    const ids = opIds(rt, 'rewind');
    expect(ids).toHaveLength(5);
    expect(new Set(ids).size).toBe(1);
    expect(editDraft(CONV, TURN)).toBeNull();
  });

  it('nobody could tell the end of is sent again as the same command; other words are another one', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', Infinity);
    const lost = expect(sendEdit(m, CONV, TURN, 'иначе', false)).rejects.toThrow('дважды это не выполнится');
    await vi.advanceTimersByTimeAsync(LONG_OP_MS + 60_000);
    await lost;
    expect(editDraft(CONV, TURN)).toBe('иначе');
    slowly(rt, 'rewind', 0);
    const again = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(15_000);
    await again;
    expect(new Set(opIds(rt, 'rewind')).size).toBe(1);
    const other = sendEdit(m, CONV, TURN, 'совсем иначе', false);
    await vi.advanceTimersByTimeAsync(15_000);
    await other;
    expect(new Set(opIds(rt, 'rewind')).size).toBe(2);
  });

  it('is the same command after a reload of the page', async () => {
    const { rt, m } = await chat();
    const kv = memoryKV();
    const page = startPersistence(kv);
    await page.ready;
    slowly(rt, 'rewind', Infinity);
    void sendEdit(m, CONV, TURN, 'иначе', true).catch(() => {});
    await settle();
    await page.flushNow();
    page.stop();
    for (const k of [...draftsStore.keys()]) draftsStore.delete(k);
    const next = startPersistence(kv);
    await next.ready;
    expect(editDraft(CONV, TURN)).toBe('иначе');
    slowly(rt, 'rewind', 0);
    const again = sendEdit(m, CONV, TURN, 'иначе', true);
    await vi.advanceTimersByTimeAsync(30_000);
    await again;
    expect(new Set(opIds(rt, 'rewind')).size).toBe(1);
    next.stop();
  });

  it('a refusal is told at once, keeps the words, and the next press is a new command', async () => {
    const { rt, m } = await chat();
    rt.handlers.set('rewind', () => ({ r: 'refused', code: 'agent-working' }));
    const no = expect(sendEdit(m, CONV, TURN, 'иначе', false)).rejects.toThrow('Агент ещё работает');
    await settle();
    await no;
    expect(editDraft(CONV, TURN)).toBe('иначе');
    slowly(rt, 'rewind', 0);
    const again = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(15_000);
    await again;
    expect(new Set(opIds(rt, 'rewind')).size).toBe(2);
  });

  it('that never reached the machine is not sent once no editor of it is on screen, and says so', async () => {
    const { rt, m } = await chat();
    rt.gatewayErrors = Infinity;
    const leave = watchEdit(CONV, TURN);
    const left = expect(sendEdit(m, CONV, TURN, 'иначе', true)).rejects.toThrow();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(editSending(CONV, TURN)).toMatchObject({ k: 'busy', files: true });
    leave();
    await vi.advanceTimersByTimeAsync(20_000);
    await left;
    rt.gatewayErrors = 0;
    await vi.advanceTimersByTimeAsync(LONG_OP_MS);
    expect(opIds(rt, 'rewind')).toHaveLength(0);
    expect(editSending(CONV, TURN)?.k).toBe('failed');
    expect(editDraft(CONV, TURN)).toBe('иначе');
  });

  it('with its editor on screen is sent when the machine is back', async () => {
    const { rt, m } = await chat();
    rt.gatewayErrors = 6;
    slowly(rt, 'rewind', 0);
    const leave = watchEdit(CONV, TURN);
    const sent = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(60_000);
    await sent;
    leave();
    expect(opIds(rt, 'rewind')).toHaveLength(1);
    expect(editSending(CONV, TURN)).toBeNull();
  });

  it('refused after the person left keeps the reason until it is seen', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', 3, () => ({ r: 'refused', code: 'internal' }));
    const no = expect(sendEdit(m, CONV, TURN, 'иначе', true)).rejects.toThrow('Ошибка на машине');
    await vi.advanceTimersByTimeAsync(30_000);
    await no;
    expect(editSending(CONV, TURN)).toEqual({ k: 'failed', reason: 'Ошибка на машине' });
    seenEdit(CONV, TURN);
    expect(editSending(CONV, TURN)).toBeNull();
  });

  it('does not take with it the words written after it was sent', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', 3);
    slowly(rt, 'rewind.undo', 0, () => ({ r: 'accepted', ch: 'convs', seq: 1 }));
    keepEdit(CONV, TURN, 'иначе');
    const sent = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(1000);
    keepEdit(CONV, TURN, 'иначе и ещё абзац');
    await vi.advanceTimersByTimeAsync(60_000);
    await sent;
    expect(editDraft(CONV, TURN)).toBe('иначе и ещё абзац');
    const undone = undoEdit(m, CONV);
    await vi.advanceTimersByTimeAsync(15_000);
    await undone;
    expect(editDraft(CONV, TURN)).toBe('иначе и ещё абзац');
  });

  it('taken back before the page heard it was done keeps its words when the answer comes', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', 5);
    slowly(rt, 'rewind.undo', 0, () => ({ r: 'accepted', ch: 'conv:tab-other', seq: 1 }));
    const sent = sendEdit(m, CONV, TURN, 'иначе', false);
    // The fifth answer has come, the sixth question is 5 s away.
    await vi.advanceTimersByTimeAsync(9000);
    expect(opIds(rt, 'rewind')).toHaveLength(5);
    const undone = undoEdit(m, CONV);
    await vi.advanceTimersByTimeAsync(1000);
    await undone;
    expect(opIds(rt, 'rewind')).toHaveLength(5);
    expect(editSending(CONV, TURN)).toBeNull();
    await vi.advanceTimersByTimeAsync(30_000);
    await sent;
    expect(editDraft(CONV, TURN)).toBe('иначе');
  });

  it('taken back is not told as lost when nobody ever says how it ended', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', Infinity);
    slowly(rt, 'rewind.undo', 0, () => ({ r: 'accepted', ch: 'conv:tab-other', seq: 1 }));
    const sent = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(9000);
    const undone = undoEdit(m, CONV);
    await vi.advanceTimersByTimeAsync(1000);
    await undone;
    await vi.advanceTimersByTimeAsync(LONG_OP_MS);
    await sent;
    expect(editSending(CONV, TURN)).toBeNull();
    expect(editDraft(CONV, TURN)).toBe('иначе');
  });

  it('taken back leaves its words in the editor, and sent again it is a new command', async () => {
    const { rt, m } = await chat();
    slowly(rt, 'rewind', 0);
    slowly(rt, 'rewind.undo', 2, () => ({ r: 'accepted', ch: 'convs', seq: 1 }));
    const sent = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(15_000);
    await sent;
    const undone = undoEdit(m, CONV);
    await vi.advanceTimersByTimeAsync(30_000);
    await undone;
    expect(new Set(opIds(rt, 'rewind.undo')).size).toBe(1);
    expect(editDraft(CONV, TURN)).toBe('иначе');
    const again = sendEdit(m, CONV, TURN, 'иначе', false);
    await vi.advanceTimersByTimeAsync(15_000);
    await again;
    expect(new Set(opIds(rt, 'rewind')).size).toBe(2);
  });
});

it('the turns that go away are counted from the feed on screen', async () => {
  await chat();
  const turns = feedStore.get(CONV)!.rows.filter((r) => r.k === 'turn');
  expect(turns.length).toBeGreaterThan(0);
  expect(turnsFrom(CONV, turns[0].id)).toBe(turns.length);
  expect(turnsFrom(CONV, turns[turns.length - 1].id)).toBe(1);
  expect(turnsFrom(CONV, 'c:none#0')).toBeNull();
});

it('a plan is waited for past an answer’s term, and leaving ends the request', async () => {
  const { m } = await chat();
  const asked: { url: string; signal: AbortSignal }[] = [];
  setFetch((url, init) => {
    asked.push({ url, signal: init.signal as AbortSignal });
    return new Promise((_, fail) => init.signal?.addEventListener('abort', () => fail(new Error('aborted'))));
  });
  const ctl = new AbortController();
  const plan = loadRewindPlan(m, CONV, TURN, ctl.signal);
  await vi.advanceTimersByTimeAsync(45_000);
  expect(asked.at(-1)?.url).toContain('&files=wait');
  expect(asked.at(-1)?.signal.aborted).toBe(false);
  const before = asked.length;
  ctl.abort();
  expect(await plan).toMatchObject({ r: 'failed', code: 'network' });
  expect(asked.at(-1)?.signal.aborted).toBe(true);
  expect(asked).toHaveLength(before);
});
