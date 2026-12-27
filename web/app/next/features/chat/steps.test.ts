import { describe, expect, it } from 'vitest';
import { dedupeTools, groupSteps } from '@/next/features/chat/steps';
import type { Entry, SubagentEntry, ToolEntry } from '@/next/features/chat/types';

const agent = (id: string): SubagentEntry => ({
  id,
  turnId: null,
  at: 1,
  rev: 1,
  t: 'subagent',
  agentId: id,
  agentType: 'ci',
  description: 'Speed up CI',
  status: 'running',
  model: null,
  durationMs: null,
  output: null,
});
const say = (id: string): Entry => ({ id, turnId: null, at: 1, rev: 1, t: 'say', md: 'text' });

describe('grouping the steps of a turn', () => {
  it('keeps failures and running tools in place and preserves every result of a long turn', () => {
    const calls: ToolEntry[] = Array.from({ length: 500 }, (_, index) => ({
      t: 'tool',
      id: 'call-' + index,
      turnId: 'x:1#0',
      at: index,
      rev: 1,
      toolUseId: 'cmd' + index,
      tool: 'exec',
      summary: 'status ' + index,
      ok: index === 40 ? false : index === 70 ? null : true,
      output: null,
    }));
    const nodes = groupSteps(calls, true);
    const flat = nodes.flatMap((node) =>
      node.kind === 'entry' ? [node.entry] : node.kind === 'tools' ? node.tools : [],
    );
    expect(flat).toEqual(calls);
    expect(nodes.length).toBeLessThan(110);
    const visible = nodes.flatMap((node) => (node.kind === 'entry' ? [node.entry] : []));
    expect(visible).toContain(calls[40]);
    expect(visible).toContain(calls[70]);
    expect(visible.slice(-10)).toEqual(calls.slice(-10));
    expect(groupSteps(calls.slice(0, 20), true)).toHaveLength(20);
    expect(groupSteps(calls, true)[0]).toEqual(groupSteps(calls.slice(0, 200), true)[0]);
  });

  it('puts the subagents that follow each other into one block', () => {
    const nodes = groupSteps([agent('a'), agent('b'), say('s'), agent('c')], false);
    expect(nodes.map((node) => node.kind)).toEqual(['subs', 'entry', 'subs']);
    expect(nodes[0]).toMatchObject({ agents: [{ id: 'a' }, { id: 'b' }] });
  });

  it('shows one step for a tool call logged twice, settled by the result of either', () => {
    const call = (id: string, ok: boolean | null): ToolEntry => ({
      id,
      turnId: null,
      at: 1,
      rev: 1,
      t: 'tool',
      toolUseId: 'toolu_1',
      tool: 'Bash',
      summary: '$ cd /work',
      ok,
      output: null,
    });
    const nodes = groupSteps([call('a', null), say('s'), call('b', true)], false);
    expect(nodes.map((node) => node.kind)).toEqual(['entry', 'entry']);
    expect(nodes[0]).toMatchObject({ entry: { id: 'a', ok: true } });
    expect(dedupeTools([call('a', null), call('b', null)])).toHaveLength(1);
  });
});

describe('groupSteps of other agents', () => {
  const peer = (id: string, from: string): Entry => ({
    id,
    turnId: null,
    at: 1,
    rev: 1,
    t: 'peer',
    peers: [
      {
        from,
        kind: 'done',
        color: null,
        event: null,
        summary: null,
        sentAt: null,
        agentId: null,
        model: null,
        md: '',
      },
    ],
  });

  it('makes deliveries that follow each other one card, and keeps a later one apart', () => {
    const nodes = groupSteps(
      [peer('p1', 'perf'), peer('p2', 'inventory'), say('s'), peer('p3', 'access')],
      false,
    );
    expect(
      nodes.map((n) =>
        n.kind === 'entry' && n.entry.t === 'peer' ? n.entry.peers.map((p) => p.from) : n.kind,
      ),
    ).toEqual([['perf', 'inventory'], 'entry', ['access']]);
  });
});
