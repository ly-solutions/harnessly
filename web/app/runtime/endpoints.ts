import { request } from './http';
import type { WorkspaceList } from './types';

// --- session ------------------------------------------------------------------------------------------------------

export interface SetupState {
  needsSetup: boolean;
  requiresAuth: boolean;
  hostEnvLocked: boolean;
}

export const auth = {
  state: () => request<SetupState>('/api/auth/setup', { quietAuth: true }),
  setup: (password: string) =>
    request<{ ok: true }>('/api/auth/setup', {
      body: { authPassword: password, networkAccess: 'localhost' },
      quietAuth: true,
    }),
  login: (password: string) =>
    request<{ ok: true }>('/api/auth/login', { body: { password }, quietAuth: true }),
  logout: () => request<{ ok: true }>('/api/auth/logout', { method: 'POST', quietAuth: true }),
  /** Resolves when the page's session is accepted, rejects with 401 when it is not. */
  check: () => request<WorkspaceList>('/api/workspace', { quietAuth: true }),
};

// --- workspaces ---------------------------------------------------------------------------------------------------

export const workspaces = {
  list: () => request<WorkspaceList>('/api/workspace'),
  setActive: (id: string) =>
    request<{ ok: true }>('/api/workspace/active', { method: 'PATCH', body: { activeWorkspaceId: id } }),
};
