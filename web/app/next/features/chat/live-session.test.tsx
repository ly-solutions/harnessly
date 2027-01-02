// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import type { ConvId } from '@/next/protocol/v2';
import { t } from '@/next/i18n';
import ChatLiveSession from './live-session';

const poll = vi.hoisted(() => ({ look: async () => false }));
vi.mock('@/next/core/net/calm-poll', () => ({
  calmPoll: ({ look }: typeof poll) => {
    poll.look = look;
    return () => {};
  },
}));
vi.mock('@/next/core/device', () => ({ deviceId: () => 'test' }));
vi.mock('@/next/core/net/machine', () => ({ machineApi: () => ({ http: (path: string) => path }) }));

const task = {
  id: 'session',
  app: 'Editor',
  goal: 'Open the test project. Check its title and wait for confirmation.',
  startedAt: Date.now(),
  payer: { provider: 'test-provider', model: 'small' },
  steps: 7,
  usage: { input: 100, output: 50, cacheRead: 0, cacheWrite: 0 },
  state: 'running',
  entries: [{ at: 1, kind: 'look', text: 'Read the project name' }],
};

const load = async (...tasks: unknown[]) => {
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ tasks }));
  await act(async () => {
    await poll.look();
  });
};
const mount = async (...tasks: unknown[]) => {
  vi.stubGlobal('fetch', vi.fn());
  render(<ChatLiveSession machine="m" conversation={'tab-example' as ConvId} />);
  await load(...tasks);
};
const toggle = () => fireEvent.click(screen.getByRole('button', { expanded: false }));
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('keeps the task compact, preserves edits across polls and folds a completed session', async () => {
  await mount(task);
  expect(screen.getByText(task.goal)).toBeTruthy();
  expect(screen.queryByText(/test-provider/)).toBeNull();
  expect(screen.queryByText(task.entries[0].text)).toBeNull();
  const input = screen.getByRole('textbox');
  fireEvent.change(input, { target: { value: 'edit' } });
  toggle();
  expect(screen.getByText(/test-provider/)).toBeTruthy();
  expect(screen.getByText(task.entries[0].text)).toBeTruthy();
  await load({ ...task, steps: 9 });
  expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('edit');
  await load({ ...task, state: 'completed', endedAt: Date.now(), summary: 'All done' });
  expect(screen.queryByRole('textbox')).toBeNull();
  expect(screen.queryByText(/test-provider/)).toBeNull();
  expect(screen.queryByText('All done')).toBeNull();
  toggle();
  expect(screen.getByText('All done')).toBeTruthy();
});

it('shows a question and repeated errors only once, with the answer available while folded', async () => {
  const question = 'Which project?';
  const error = 'Private fields blocked';
  await mount({
    ...task,
    state: 'needs_input',
    question,
    entries: [
      { at: 1, kind: 'error', text: error },
      { at: 2, kind: 'error', text: error },
      { at: 3, kind: 'ask', text: question },
    ],
  });
  expect(screen.getAllByText(question)).toHaveLength(1);
  expect(screen.getAllByText(error)).toHaveLength(1);
  toggle();
  expect(screen.getAllByText(question)).toHaveLength(1);
  expect(screen.getAllByText(error)).toHaveLength(1);
  fireEvent.click(screen.getByRole('button', { expanded: true }));
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({}));
  fireEvent.change(screen.getByRole('textbox', { name: t('next.liveSession.answer') }), {
    target: { value: 'Project A' },
  });
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: t('next.liveSession.send') }));
  });
  expect(fetch).toHaveBeenLastCalledWith(
    '/conversations/tab-example/computer/live/session',
    expect.objectContaining({ body: JSON.stringify({ action: 'steer', text: 'Project A' }) }),
  );
});

it('keeps the pending approval and Stop visible alongside newer completed tasks', async () => {
  const approval = 'Confirm save';
  await mount(
    { ...task, entries: [{ at: 1, kind: 'approval', text: approval }] },
    ...[1, 2, 3].map((i) => ({
      ...task,
      id: String(i),
      state: 'completed',
      startedAt: task.startedAt + i,
      endedAt: Date.now(),
    })),
  );
  expect(screen.getAllByRole('article')).toHaveLength(3);
  expect(screen.getByText(t('next.liveSession.approval', { what: approval }))).toBeTruthy();
  vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 500 }));
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: t('next.liveSession.stop') }));
  });
  expect(fetch).toHaveBeenLastCalledWith(
    '/conversations/tab-example/computer/live/session',
    expect.objectContaining({ body: JSON.stringify({ action: 'stop' }) }),
  );
  expect(screen.getByRole('alert').textContent).toBe(t('next.liveSession.failed'));
});

it('retains failed actions and an unresolved outcome outside the log', async () => {
  await mount({
    ...task,
    state: 'stopped',
    reason: 'failed',
    endedAt: Date.now(),
    summary: 'Could not finish',
    entries: [{ at: 1, kind: 'batch', actions: [{ op: 'click', error: 'Not available' }] }],
  });
  expect(screen.getByText('Not available')).toBeTruthy();
  expect(screen.getByText('Could not finish')).toBeTruthy();
  toggle();
  expect(screen.getAllByText('Not available')).toHaveLength(1);
});
