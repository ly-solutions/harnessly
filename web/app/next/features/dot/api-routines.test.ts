import { afterEach, describe, expect, it, vi } from 'vitest';
import type { MachineId } from '@/next/protocol/v2';

const listRoutines = vi.fn();
const routineRuns = vi.fn();
vi.mock('@/next/features/routines/api', () => ({ listRoutines, routineRuns }));

const { fetchDotRoutines } = await import('./api');
const m = 'machine-1' as MachineId;

describe('fetchDotRoutines (HRN-2133)', () => {
  afterEach(() => vi.clearAllMocks());

  it('reads the routines from the routines source and the runs of those that ran', async () => {
    listRoutines.mockResolvedValue({
      routines: [
        {
          id: 'a',
          name: 'Дайджест',
          enabled: true,
          last: [{ id: 'r1', at: '2026-12-07T06:00:00Z', status: 'done' }],
        },
        { id: 'b', name: 'Книга', enabled: true, last: [], next: ['2026-12-15T06:00:00Z'] },
      ],
      defaultModel: 'sonnet',
    });
    routineRuns.mockResolvedValue({
      runs: [{ id: 'r1', ruleId: 'a', status: 'done', createdAt: '2026-12-07T06:00:00Z' }],
    });

    const v = await fetchDotRoutines(m);

    expect(listRoutines).toHaveBeenCalledWith(m);
    expect(routineRuns).toHaveBeenCalledTimes(1);
    expect(routineRuns).toHaveBeenCalledWith(m, 'a', expect.any(Number));
    expect(v.routines.map((r) => r.id)).toEqual(['a', 'b']);
    expect(v.runs.map((r) => r.id)).toEqual(['r1']);
  });

  it('keeps the list when one routine’s runs fail, and fails when the list fails', async () => {
    listRoutines.mockResolvedValueOnce({
      routines: [{ id: 'a', name: 'x', enabled: true, last: [{ id: 'r', at: '', status: 'done' }] }],
      defaultModel: '',
    });
    routineRuns.mockRejectedValueOnce(new Error('503'));
    await expect(fetchDotRoutines(m)).resolves.toEqual({
      routines: [expect.objectContaining({ id: 'a' })],
      runs: [],
    });

    listRoutines.mockRejectedValueOnce(new Error('404'));
    await expect(fetchDotRoutines(m)).rejects.toThrow('404');
  });
});
