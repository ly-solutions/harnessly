// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import { ApprovalNotice } from './approval-notice';

const state = vi.hoisted(() => ({ machines: [{ machine: { id: 'other' } }], basePath: '/agents' }));
vi.mock('@/next/stores/machines', () => ({ useMachines: () => state.machines }));
vi.mock('@/platform/config', () => ({
  appConfig: () => ({ hubUrl: 'https://hub.example', basePath: state.basePath, locale: 'ru' }),
}));
vi.mock('@/next/ui/icon', () => ({ default: () => null }));
afterEach(() => vi.unstubAllGlobals());

it('shows only waiting machines, then clears the notice when the fleet updates', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const fetcher = vi.fn(async () => Response.json({ awaitingApproval: [{ id: 'one', name: 'test-box' }] }));
  vi.stubGlobal('fetch', fetcher);
  const el = document.createElement('div');
  const root = createRoot(el);
  await act(async () => root.render(<ApprovalNotice />));
  expect(el.textContent).toContain('test-box');
  expect(el.textContent).toContain('администратор');
  expect(el.querySelector('button')?.textContent).toBe('Проверить снова');
  state.machines = [...state.machines, { machine: { id: 'one' } }];
  await act(async () => root.render(<ApprovalNotice />));
  expect(el.textContent).toBe('');
  expect(fetcher).toHaveBeenCalledTimes(1);
  act(() => root.unmount());
});
