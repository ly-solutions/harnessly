import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setApiOrigin } from '@/next/core/net/machine';
import { fetchDotRoutines } from './api';

const request = vi.fn<typeof fetch>();
const at = '2026-12-07T06:00:00Z';
const last = [{ id: 'r1', at, status: 'done', outcome: 'quiet' }];
const rule = { id: 'a', name: 'Сводка', enabled: true, last };

describe('Focus rail through the routines runtime API (HRN-2132, HRN-2133)', () => {
  beforeEach(() => {
    setApiOrigin({ base: '/agents' });
    vi.stubGlobal('fetch', request);
  });

  afterEach(() => {
    setApiOrigin({ base: '' });
    vi.unstubAllGlobals();
    request.mockReset();
  });

  it('uses the selected machine, scopes legacy runs, and skips never-run tasks', async () => {
    const next = ['2026-12-15T06:00:00Z'];
    const result = {
      summary: 'Сводка готова',
      body: 'Два пункта',
      artifacts: [{ kind: 'link', title: 'Документ', url: 'https://example.com/doc' }],
    };
    request
      .mockResolvedValueOnce(
        Response.json({
          routines: [
            { ...rule, id: 'rule 1' },
            { id: 'b', name: 'Книга', enabled: true, next, routine: { words: 'По вторникам' } },
          ],
        }),
      )
      .mockResolvedValueOnce(
        Response.json({
          runs: [
            { id: 'r1', status: 'done', createdAt: at, result, machineId: 'm', conversationId: 'tab-1' },
            { id: 'other', ruleId: 'b', status: 'done', createdAt: at, summary: 'Чужой отчёт' },
          ],
        }),
      );

    const value = await fetchDotRoutines('m 1');

    expect(request.mock.calls.map(([url, init]) => [init?.method ?? 'GET', url])).toEqual([
      ['GET', '/agents/api/platform/routines?machine=m%201'],
      ['GET', '/agents/api/platform/routines/rule%201/runs?limit=8&machine=m%201'],
    ]);
    expect(value.routines).toMatchObject([
      { id: 'rule 1', next: [], last },
      { id: 'b', last: [], next, routine: { words: 'По вторникам' } },
    ]);
    expect(value.runs).toEqual([
      {
        id: 'r1',
        ruleId: 'rule 1',
        status: 'done',
        createdAt: at,
        result,
        machineId: 'm',
        conversationId: 'tab-1',
      },
    ]);
    expect(value.runsFailed).toBe(false);
  });

  it('keeps healthy reports and uses the list status when one history fails', async () => {
    const failed = { id: 'r2', at, status: 'failed', errorCode: 'delivery_unknown' };
    const run = { id: 'r1', ruleId: 'a', createdAt: at, status: 'done', summary: 'Отчёт' };
    request
      .mockResolvedValueOnce(Response.json({ routines: [rule, { ...rule, id: 'b', last: [failed] }] }))
      .mockResolvedValueOnce(Response.json({ runs: [run] }))
      .mockResolvedValueOnce(Response.json({ error: 'unavailable' }, { status: 503 }));
    const value = await fetchDotRoutines('m');
    expect(value.routines.map((r) => r.id)).toEqual(['a', 'b']);
    expect(value.runsFailed).toBe(true);
    expect(value.runs).toEqual([
      run,
      { id: 'r2', ruleId: 'b', createdAt: at, status: 'failed', errorCode: 'delivery_unknown' },
    ]);
  });

  it('keeps a newer list status without duplicating an older detailed run', async () => {
    const active = { id: 'r2', at: '2026-12-08T06:00:00Z', status: 'running' };
    const older = { id: 'r1', ruleId: 'a', createdAt: at, status: 'done', summary: 'Вчера' };
    request
      .mockResolvedValueOnce(Response.json({ routines: [{ ...rule, last: [active, ...last] }] }))
      .mockResolvedValueOnce(Response.json({ runs: [older] }));
    const value = await fetchDotRoutines('m');
    expect(value.runsFailed).toBe(true);
    expect(value.runs).toEqual([{ id: 'r2', ruleId: 'a', createdAt: active.at, status: 'running' }, older]);
  });

  it.each([
    { runs: [] },
    { runs: null },
    { runs: 'wrong' },
    { runs: [{}] },
    { runs: last },
    { error: 'offline' },
  ])('does not discard a confirmed run on an incomplete history %j', async (history) => {
    request
      .mockResolvedValueOnce(Response.json({ routines: [rule] }))
      .mockResolvedValueOnce(Response.json(history));
    await expect(fetchDotRoutines('m')).resolves.toMatchObject({
      runsFailed: true,
      runs: [{ id: 'r1', ruleId: 'a', status: 'done', outcome: 'quiet', createdAt: at }],
    });
  });

  it('distinguishes an empty list from a refusal and a malformed envelope', async () => {
    request
      .mockResolvedValueOnce(Response.json({ error: 'offline' }, { status: 404 }))
      .mockResolvedValueOnce(Response.json({ error: 'incomplete' }))
      .mockResolvedValueOnce(Response.json({ routines: [] }));
    await expect(fetchDotRoutines('m')).rejects.toThrow('offline');
    await expect(fetchDotRoutines('m')).rejects.toThrow();
    await expect(fetchDotRoutines('m')).resolves.toEqual({ routines: [], runs: [], runsFailed: false });
    expect(request).toHaveBeenCalledTimes(3);
  });

  it('paints list statuses before history and fills a gap only from the same confirmed run', async () => {
    const active = { id: 'r3', at: '2026-12-09T06:00:00Z', status: 'running' };
    const middle = { id: 'r2', at: '2026-12-08T06:00:00Z', status: 'done' };
    const top = { id: 'r3', ruleId: 'a', createdAt: active.at, status: 'running', summary: 'Начато' };
    const cached = { id: 'r2', ruleId: 'a', createdAt: middle.at, status: 'done', summary: 'Итог' };
    const first = { id: 'r1', ruleId: 'a', createdAt: at, status: 'done', outcome: 'quiet' };
    const previous = { routines: [], runs: [cached], runsFailed: false };
    const onList = vi.fn();
    const answer = { routines: [{ ...rule, last: [active, middle, ...last] }] };
    request
      .mockResolvedValueOnce(Response.json(answer))
      .mockImplementationOnce(async () => {
        expect(onList).toHaveBeenCalledTimes(1);
        return Response.json({ runs: [top, first] });
      })
      .mockResolvedValueOnce(Response.json(answer))
      .mockResolvedValueOnce(Response.json({ runs: [top, first] }));
    const initial = await fetchDotRoutines('m', { onList });
    expect(onList.mock.calls[0][0].runs.map((r: { id: string }) => r.id)).toEqual(['r3', 'r2', 'r1']);
    expect(initial.runsFailed).toBe(true);
    expect(initial.runs[0]).toEqual(top);
    expect(initial.runs[1]).not.toHaveProperty('summary');
    const refreshed = await fetchDotRoutines('m', { previous, onList });
    expect(refreshed.runs).toEqual([top, cached, first]);
    expect(refreshed.runsFailed).toBe(true);
    expect(onList).toHaveBeenCalledTimes(1);
  });

  it('never restores a previous result for a changed state or a different rule', async () => {
    const stale = { id: 'r1', ruleId: 'a', createdAt: at, status: 'running', summary: 'Устаревший статус' };
    request
      .mockResolvedValueOnce(Response.json({ routines: [rule] }))
      .mockResolvedValueOnce(Response.json({ runs: [] }));
    const value = await fetchDotRoutines('m', {
      previous: {
        routines: [],
        runs: [stale, { ...stale, ruleId: 'b', status: 'done', outcome: 'quiet' }],
        runsFailed: false,
      },
    });
    expect(value.runs[0]).not.toHaveProperty('summary');
    expect(value.runs[0].outcome).toBe('quiet');
  });

  it('does not request any history after a change of identity during the list read', async () => {
    const controller = new AbortController();
    request.mockImplementationOnce(async () => {
      controller.abort();
      return Response.json({ routines: [rule] });
    });
    const onList = vi.fn();
    await expect(fetchDotRoutines('m', { signal: controller.signal, onList })).rejects.toMatchObject({
      name: 'AbortError',
    });
    expect(onList).not.toHaveBeenCalled();
    expect(request).toHaveBeenCalledTimes(1);
  });
});
