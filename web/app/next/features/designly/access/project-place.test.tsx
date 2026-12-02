// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import ProjectPlace from './project-place';
import { t } from '@/next/i18n';

// a project kept on its owner's machine goes to the hub only after the owner read what that means; an editor
// takes a project in the hub to work on this machine.

const hub = vi.hoisted(() => ({ hubJson: vi.fn() }));
vi.mock('@/next/core/net/runtime-json', async (orig) => ({
  ...(await orig<typeof import('@/next/core/net/runtime-json')>()),
  hubJson: hub.hubJson,
}));

afterEach(() => {
  cleanup();
  hub.hubJson.mockReset();
});

const place = (p: object) => ({
  placement: 'hub',
  copies: 'demand',
  copy: true,
  taken: false,
  canMove: false,
  role: 'edit',
  ...p,
});

it('asks the owner before a project on the machine goes to the hub', async () => {
  let now = place({ placement: 'machine', canMove: true, role: 'owner' });
  hub.hubJson.mockImplementation(async (_path: string, init?: RequestInit) => {
    if (init?.method === 'POST') now = { ...now, placement: 'hub' };
    return now;
  });
  render(<ProjectPlace project="draft" open />);
  fireEvent.click(await screen.findByRole('button', { name: t('next.access.place.toHub') }));
  expect(screen.getByText(t('next.access.place.askHub'))).toBeTruthy();
  expect(
    hub.hubJson.mock.calls.some(([, init]) => (init as RequestInit | undefined)?.method === 'POST'),
  ).toBe(false);
  fireEvent.click(screen.getByRole('button', { name: t('next.access.place.confirmHub') }));
  await screen.findByText(t('next.access.place.inHub'));
  const post = hub.hubJson.mock.calls.find(
    ([, init]) => (init as RequestInit | undefined)?.method === 'POST',
  );
  expect(post?.[0]).toBe('/design/store-placement');
  expect(JSON.parse(String((post?.[1] as RequestInit).body))).toEqual({ project: 'draft', placement: 'hub' });
});

it('lets an editor take a project in the hub to work, and drop it', async () => {
  let now = place({});
  hub.hubJson.mockImplementation(async (path: string, init?: RequestInit) => {
    if (init?.method === 'POST' && path === '/design/store-copy') now = { ...now, taken: true };
    if (init?.method === 'DELETE') now = { ...now, taken: false };
    return now;
  });
  render(<ProjectPlace project="deck" open />);
  fireEvent.click(await screen.findByRole('button', { name: t('next.access.place.take') }));
  await screen.findByText(t('next.access.place.taken'));
  fireEvent.click(screen.getByRole('button', { name: t('next.access.place.drop') }));
  await waitFor(() => expect(screen.getByText(t('next.access.place.fromHub'))).toBeTruthy());
});

it('shows nothing to a viewer or on an older hub', async () => {
  hub.hubJson.mockResolvedValueOnce(place({ role: 'view' }));
  const { container } = render(<ProjectPlace project="deck" open />);
  await waitFor(() => expect(hub.hubJson).toHaveBeenCalled());
  expect(container.textContent).toBe('');
  cleanup();
  hub.hubJson.mockRejectedValueOnce(new Error('404'));
  const older = render(<ProjectPlace project="deck" open />);
  await waitFor(() => expect(hub.hubJson).toHaveBeenCalledTimes(2));
  expect(older.container.textContent).toBe('');
});
