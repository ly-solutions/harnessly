// @vitest-environment jsdom
// The person sees the standing model of the chat's subagents and takes it back with one press; one set in the chat above
// is only told, and a chat without one shows nothing.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const runtimeJson = vi.hoisted(() => vi.fn());
vi.mock('@/next/core/net/runtime-json', () => ({ runtimeJson }));

import SubagentModel from '@/next/bindings/subagent-model';
import { pinLocale } from '@/next/i18n';
import type { ConvId, MachineId } from '@/next/protocol/v2';

const draw = () =>
  render(<SubagentModel machine={'m1' as MachineId} conv={'tab-a' as ConvId} agents={[]} beat="idle" />);

beforeEach(() => pinLocale('ru'));
afterEach(() => {
  cleanup();
  runtimeJson.mockReset();
});

describe('the standing model of the subagents', () => {
  it('is shown and reset', async () => {
    runtimeJson.mockResolvedValueOnce({
      standing: { provider: 'claude', profile: 'kimi-code', model: 'kimi-k3' },
      here: true,
    });
    draw();
    expect(await screen.findByText('Субагенты этого чата работают на: kimi-k3 · kimi-code')).toBeTruthy();
    runtimeJson.mockResolvedValueOnce({ standing: null });
    fireEvent.click(screen.getByRole('button', { name: 'Сбросить' }));
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull());
    expect(runtimeJson.mock.calls[1][2]).toEqual({ method: 'DELETE' });
    expect(runtimeJson.mock.calls[1][1]).toContain('/chat/subagent-model?chat=tab-a');
  });

  it('says why a reset did not go through and keeps the line', async () => {
    runtimeJson.mockResolvedValueOnce({ standing: { provider: 'claude', model: 'opus' }, here: true });
    draw();
    await screen.findByRole('status');
    runtimeJson.mockRejectedValueOnce(new Error('Нет связи'));
    fireEvent.click(screen.getByRole('button', { name: 'Сбросить' }));
    expect(await screen.findByText('Нет связи')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Сбросить' })).toBeTruthy();
  });

  it('has no button when it comes from the chat above', async () => {
    runtimeJson.mockResolvedValueOnce({ standing: { provider: 'claude', model: 'opus' }, here: false });
    draw();
    await screen.findByText('задано в чате выше');
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('is nothing without one, or on a machine that has no such route', async () => {
    runtimeJson.mockResolvedValueOnce({ standing: null });
    draw();
    await waitFor(() => expect(runtimeJson).toHaveBeenCalled());
    expect(screen.queryByRole('status')).toBeNull();
    cleanup();
    runtimeJson.mockRejectedValueOnce(new Error('not found'));
    draw();
    await waitFor(() => expect(runtimeJson).toHaveBeenCalledTimes(2));
    expect(screen.queryByRole('status')).toBeNull();
  });
});
