// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { OrgApi } from '../../../org/api';
import { OrgApiError } from '../../../org/api/errors';
import { machinesMock } from '../../../org/mock/machines';
import type { Role } from '../../../org/types';

const state = vi.hoisted(() => ({ api: {} as unknown as OrgApi }));

vi.mock('../../../org/context', () => ({
  useOrg: () => ({
    api: state.api,
    scope: { kind: 'org' },
    shell: { org: { slug: 'acme' }, tenants: [{ id: 'x', slug: 'x', name: 'Other' }] },
  }),
}));

vi.mock('../../../lib/hooks', () => ({ useNow: () => Date.now() }));

import { FeedProvider } from '../../notifications';
import { MachineDrawer } from './drawer';

const open = async (role: Role, debug?: () => Promise<unknown>, online = false) => {
  const api = machinesMock({ role }) as unknown as OrgApi;
  if (debug) (api as unknown as { debugOpenings: () => Promise<unknown> }).debugOpenings = debug;
  state.api = api;
  const list = await api.machinesList('acme', { scope: 'all' });
  const id = online
    ? list.groups.flatMap((g) => g.machines).find((m) => m.state === 'online')!.id
    : (list.groups[0]?.machines[0]?.id ?? '');
  const setDlg = vi.fn();
  render(
    <FeedProvider api={api} staff={false} include={() => false}>
      <MachineDrawer
        id={id}
        open
        hint={null}
        mlUrl={null}
        url={{ tab: null, dlg: null, close: vi.fn(), setTab: vi.fn(), setDlg }}
        onChanged={vi.fn()}
        onRemoved={vi.fn()}
      />
    </FeedProvider>,
  );
  return setDlg;
};

afterEach(() => cleanup());

describe('machine card: transfer to another tenant', () => {
  it('offers the transfer to a tenant admin and opens its dialog', async () => {
    const setDlg = await open('admin');
    const btn = await screen.findByRole('button', { name: /^Перенести/ });
    fireEvent.click(btn);
    expect(setDlg).toHaveBeenCalledWith('move');
  });

  it('does not offer it to someone who cannot administer the machine', async () => {
    await open('lead');
    await screen.findByText('Нагрузка за сутки');
    expect(screen.queryByRole('button', { name: /^Перенести/ })).toBeNull();
  });
});

describe('machine card: the openings for debugging', () => {
  it('asks for a reason when opening another person’s machine is restricted', async () => {
    await open('admin', undefined, true);
    const request = vi
      .spyOn(state.api, 'openMachine')
      .mockRejectedValue(new OrgApiError('own_work', 'own work'));
    fireEvent.click(await screen.findByRole('button', { name: 'Управление' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Открыть машину' }));
    expect(await screen.findByLabelText('Причина отладки')).toBeTruthy();
    expect(request).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('button', { name: /Открыть для отладки/ }).hasAttribute('disabled')).toBe(true);
  });

  // The hub lists them to the machine's creator and to who manages the tenant (canSeeDebug); anyone else got 403.
  it('asks for them when the hub says the viewer may see them', async () => {
    const debug = vi.fn(async () => []);
    await open('admin', debug);
    fireEvent.click(await screen.findByRole('button', { name: 'Управление' }));
    await waitFor(() => expect(debug).toHaveBeenCalled());
  });

  it('does not ask a lead the hub keeps out', async () => {
    const debug = vi.fn(async () => []);
    await open('lead', debug);
    fireEvent.click(await screen.findByRole('button', { name: 'Управление' }));
    await screen.findByText('Действия');
    expect(debug).not.toHaveBeenCalled();
  });
});
