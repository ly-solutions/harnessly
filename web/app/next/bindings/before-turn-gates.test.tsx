// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import BeforeTurnGates from '@/next/bindings/before-turn-gates';
import { flush } from '@/next/core/store';
import GateCard from '@/next/features/questions/gate-card';
import type { Permission } from '@/next/protocol/v2';
import { applyGateState, applyPermission, gatesStore } from '@/next/stores/conversation';

afterEach(cleanup);

it('shows a startup choice before the first turn and switches to the terminal when it no longer matches', () => {
  const conv = 'tab-pre-turn';
  const p: Permission = {
    id: 'key-choice',
    conversationId: conv,
    turnId: null,
    kind: 'dialog',
    askedAt: 0,
    tool: null,
    command: null,
    cwd: null,
    planMd: 'Do you want to use this API key?',
    options: [
      { id: '1', label: 'Yes', scope: 'once' },
      { id: '2', label: 'No', scope: 'deny' },
    ],
    state: { k: 'open' },
  };
  const decide = vi.fn().mockResolvedValue(undefined);
  const terminal = vi.fn();
  const gate = (id: string) => (
    <GateCard
      key={id}
      permission={gatesStore.get(conv)!.permissions.find((permission) => permission.id === id)!}
      device="d1"
      decided={null}
      onDecide={decide}
      onOpenTerminal={terminal}
    />
  );
  applyPermission(conv, p);
  applyPermission(conv, { ...p, id: 'in-turn', turnId: 'turn1' });
  render(<BeforeTurnGates conv={conv} renderGate={gate} />);
  expect(screen.getAllByText(p.planMd as string)).toHaveLength(1);
  expect(decide).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText('No'));
  expect(decide).toHaveBeenCalledWith(p.id, '2');
  act(() => {
    applyGateState(conv, p.id, { k: 'open', refused: 'menu-unmatched' });
    flush();
  });
  expect(screen.queryByText('Yes')).toBeNull();
  fireEvent.click(screen.getByText('Open the terminal'));
  expect(terminal).toHaveBeenCalledOnce();
  act(() => {
    applyGateState(conv, p.id, { k: 'closed', reason: 'agent-moved-on' });
    flush();
  });
  expect(screen.queryByText('Open the terminal')).toBeNull();
});
