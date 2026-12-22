// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { App } from './app';
import { EnvProvider, type HubEnv } from './lib/env';
import { setLang } from './lib/i18n';
import type { Config, Me } from './lib/types';

vi.mock('./hx/auth', () => ({
  HxAuth: () => <p>sign-in form</p>,
  HxInvite: () => null,
  HxOrgNew: () => null,
}));

afterEach(cleanup);

it('a person on a hub with organizations off can sign out from the only page it has', async () => {
  setLang('en');
  const logout = vi.fn().mockResolvedValue(undefined);
  const env = {
    api: {
      config: async () => ({ version: 'test', orgs: 'off', features: [] }) as unknown as Config,
      me: { get: async () => ({ user: { id: 'u1', name: 'Test' }, spaces: [] }) as unknown as Me },
      auth: { logout },
    },
  } as unknown as HubEnv;
  window.history.replaceState(null, '', '/settings');
  render(
    <EnvProvider env={env}>
      <App />
    </EnvProvider>,
  );
  expect(await screen.findByText('Organizations are off')).toBeDefined();
  fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
  expect(await screen.findByText('sign-in form')).toBeDefined();
  expect(logout).toHaveBeenCalledOnce();
  await waitFor(() => expect(window.location.pathname).toBe('/signin'));
});
