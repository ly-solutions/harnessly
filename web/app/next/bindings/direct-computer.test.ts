// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import {
  DIRECT_CONTROL_CONV,
  resetDirectComputerForTest,
  runDirectComputer,
  stopDirectComputer,
  summarizeDirectTask,
  warmDirectComputer,
  type IDirectLiveTask,
} from './direct-computer';

vi.mock('@/next/core/net/machine', () => ({
  machineApi: (m: string) => ({ http: (path: string) => `http://test.local/m/${m}/api/v2${path}` }),
}));

const fetchMock = vi.fn<typeof fetch>();

beforeEach(() => {
  resetDirectComputerForTest();
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
});

afterEach(() => {
  resetDirectComputerForTest();
  vi.unstubAllGlobals();
});

it('warms the direct live session once per TTL window without creating a chat', () => {
  fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
  warmDirectComputer('m1', 1000);
  warmDirectComputer('m1', 10_000);
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0]?.[0]).toBe(
    `http://test.local/m/m1/api/v2/conversations/${DIRECT_CONTROL_CONV}/computer/live`,
  );
  expect(JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body))).toEqual({ action: 'warm' });
});

it('submits a task directly, long-polls progress updates, steers in-flight and stops cleanly', async () => {
  const initialTask: IDirectLiveTask = {
    id: 'lt_abc',
    device: 'dv_mac1',
    goal: 'В Time найди Рому и напиши привет',
    app: 'Time',
    state: 'running',
    entries: [{ at: 1, kind: 'goal', text: 'В Time найди Рому и напиши привет' }],
  };
  const finishedTask: IDirectLiveTask = {
    ...initialTask,
    state: 'completed',
    started: 1000,
    ended: 3200,
    summary: 'Отправил «привет» Роме в Time',
    entries: [
      ...(initialTask.entries ?? []),
      { at: 2, kind: 'note', text: 'Нашёл чат с Ромой' },
      { at: 3, kind: 'outcome', text: 'completed' },
    ],
  };
  fetchMock
    .mockResolvedValueOnce(new Response(JSON.stringify({ task: initialTask }), { status: 200 }))
    .mockResolvedValueOnce(new Response(JSON.stringify({ task: finishedTask }), { status: 200 }))
    .mockResolvedValueOnce(new Response(JSON.stringify({ task: finishedTask }), { status: 200 }));

  const statuses: Array<{ running: boolean; text: string }> = [];
  const res = await runDirectComputer('m1', {
    text: 'В Time найди Рому и напиши привет',
    device: 'dv_mac1',
    app: 'Time',
    onStatus: (s) => statuses.push({ running: s.running, text: s.text }),
  });
  expect(res.ok).toBe(true);
  await vi.waitFor(() => expect(statuses.some((s) => !s.running)).toBe(true));
  expect(statuses[0]?.running).toBe(true);
  expect(statuses.at(-1)?.text).toContain('Отправил «привет» Роме в Time');
  expect(statuses.at(-1)?.text).toContain('2.2 с');

  await stopDirectComputer('m1');
  expect(JSON.parse(String(fetchMock.mock.calls.at(-1)?.[1]?.body))).toEqual({ action: 'stop' });
});

it('signals unsupported on older runtimes so caller can fall back gracefully', async () => {
  fetchMock.mockResolvedValueOnce(new Response('Not found', { status: 404 }));
  const res = await runDirectComputer('m1', { text: 'test', onStatus: vi.fn() });
  expect(res.ok).toBe(false);
  if (!res.ok) expect(res.unsupported).toBe(true);
});

it('summarizes live notes, approvals and completion concisely in Russian', () => {
  expect(
    summarizeDirectTask({
      id: 't1',
      device: 'd',
      goal: 'g',
      app: 'Time',
      state: 'running',
      entries: [{ at: 1, kind: 'approval', text: 'Удалить файл' }],
    }),
  ).toBe('Подтвердите: Удалить файл');
  expect(
    summarizeDirectTask({
      id: 't1',
      device: 'd',
      goal: 'g',
      state: 'stopped',
      reason: 'cancelled',
    }),
  ).toBe('Остановлено');
});
