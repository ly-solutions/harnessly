// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import LimitCard from '@/next/features/chat/limit-card';
import { pinLocale } from '@/next/i18n';
import type { LimitHold } from '@/next/protocol/v2';

const NOW = Date.parse('2026-10-22T12:00:00Z');
const HOLD: LimitHold = {
  provider: 'claude',
  window: 'session',
  at: NOW,
  resetsAt: NOW + 3_600_000,
  continueAt: NOW + 3_600_000,
};

beforeAll(() => pinLocale('en'));
afterEach(cleanup);

describe('the card of a used up limit', () => {
  it('leads to another model beside the wait for the reset', () => {
    const onChooseTarget = vi.fn();
    render(
      <LimitCard
        limited={HOLD}
        clock={() => NOW}
        controls
        onDecide={vi.fn()}
        onChooseTarget={onChooseTarget}
      />,
    );
    expect(screen.getByRole('button', { name: 'Continue now' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Choose another model' }));
    expect(onChooseTarget).toHaveBeenCalledOnce();
  });

  it('leads there on a machine that cannot be told what to do with the hold too', () => {
    render(
      <LimitCard
        limited={HOLD}
        clock={() => NOW}
        controls={false}
        onDecide={vi.fn()}
        onChooseTarget={vi.fn()}
      />,
    );
    expect(screen.getAllByRole('button')).toHaveLength(1);
  });

  it('has no such button where the chat has nowhere to go', () => {
    render(<LimitCard limited={HOLD} clock={() => NOW} controls={false} onDecide={vi.fn()} />);
    expect(screen.queryByRole('button')).toBeNull();
  });
});
