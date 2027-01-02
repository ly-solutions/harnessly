// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { ApiError } from '../lib/api';
import { MCPConsent } from './mcp-consent';

const api = vi.hoisted(() => ({ mcp: { show: vi.fn(), decide: vi.fn() } }));
vi.mock('../lib/env', () => ({ useApi: () => api }));
vi.mock('../lib/router', () => ({ Link: () => null }));

beforeEach(() => {
  api.mcp.show.mockResolvedValue({
    account: 'me@example.com',
    client: 'chatgpt.com',
    scopes: ['read', 'prompt', 'notify', 'events'],
    offline: true,
  });
  api.mcp.decide.mockRejectedValue(new ApiError(410, 'expired', ''));
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

it('starts read only, identifies the recipient and sends only the selected scopes', async () => {
  render(<MCPConsent id="flow" />);
  await screen.findByText(/chatgpt\.com/);
  const fields = screen.getAllByRole('checkbox') as HTMLInputElement[];
  expect(fields.map((f) => f.checked)).toEqual([true, false, false, false]);
  expect(fields[0].disabled).toBe(true);
  fireEvent.click(fields[1]);
  fireEvent.click(fields[3]);
  expect(screen.getByText(/менять файлы/)).toBeTruthy();
  fireEvent.click(fields[3]);
  fireEvent.click(screen.getByRole('button', { name: 'Разрешить' }));
  await waitFor(() =>
    expect(api.mcp.decide).toHaveBeenCalledWith('flow', 'me@example.com', true, ['read', 'events']),
  );
  expect(await screen.findByRole('alert')).toBeTruthy();
});

it('does not offer missing scopes or grant anything on refusal', async () => {
  api.mcp.show.mockResolvedValueOnce({
    account: 'me@example.com',
    client: '127.0.0.1:4201',
    scopes: ['read'],
  });
  render(<MCPConsent id="flow" />);
  await screen.findByText(/локальный адрес/);
  expect(screen.getAllByRole('checkbox')).toHaveLength(1);
  fireEvent.click(screen.getByRole('button', { name: 'Отказать' }));
  await screen.findByRole('alert');
  expect(api.mcp.decide).toHaveBeenCalledWith('flow', 'me@example.com', false, []);
});
