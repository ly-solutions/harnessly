// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import type { AdminNotifications } from '../org/api/notifications';
import { FeedProvider, useNotifications } from './notifications';
import { TrustMachine } from './screens/machines/trust';

afterEach(cleanup);

const response = (read: boolean): AdminNotifications => ({
  enabled: true,
  unread: read ? 0 : 1,
  items: [{ id: 'rev1', type: 'machine_trust', machineId: 'm', at: '2026-03-01T12:00Z', read }],
});

const Panel = () => {
  const feed = useNotifications();
  return (
    <>
      <button onClick={() => void feed.mark(['rev1'], true)}>read {feed.unread}</button>
      <button onClick={feed.refresh}>refresh</button>
      <TrustMachine id="m" name="test" onTrusted={() => {}} />
    </>
  );
};

it('a late poll cannot undo a read, and only explicit confirmation triggers trust', async () => {
  let resolvePoll!: (data: AdminNotifications) => void;
  const poll = new Promise<AdminNotifications>((resolve) => {
    resolvePoll = resolve;
  });
  const api = {
    adminNotifications: vi
      .fn()
      .mockResolvedValue(response(false))
      .mockResolvedValueOnce(response(false))
      .mockReturnValueOnce(poll),
    setNotificationsRead: vi.fn().mockResolvedValue(response(true)),
    trustMachine: vi.fn().mockResolvedValue(undefined),
  };
  render(
    <FeedProvider api={api} staff include={() => true}>
      <Panel />
    </FeedProvider>,
  );
  await screen.findByText('read 1');
  fireEvent.click(screen.getByText('refresh'));
  fireEvent.click(screen.getByText('read 1'));
  await screen.findByText('read 0');
  await act(async () => resolvePoll(response(false)));
  expect(screen.getByText('read 0')).toBeDefined();
  expect(api.setNotificationsRead).toHaveBeenCalledWith(['rev1'], true);
  fireEvent.click(screen.getByText('Подтвердить узел'));
  expect(api.trustMachine).not.toHaveBeenCalled();
  await act(async () => {
    fireEvent.click(screen.getByText('Доверять машине'));
  });
  expect(api.trustMachine).toHaveBeenCalledExactlyOnceWith('m');
});
