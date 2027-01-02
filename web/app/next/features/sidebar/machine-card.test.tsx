// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import MachineCard from '@/next/features/sidebar/machine-card';

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it('keeps an offline machine quiet until explicitly opened', () => {
  vi.useFakeTimers();
  const machine = {
    id: 'm',
    name: 'Machine',
    health: 'bad' as const,
    issue: { title: 'Offline', text: 'Unavailable' },
    meters: null,
    notes: [],
    alert: null,
  };
  const { getByRole, container } = render(<MachineCard machine={machine} others={[]} switching={null} />);
  const chip = getByRole('button');
  fireEvent.pointerEnter(chip, { pointerType: 'mouse' });
  fireEvent.focus(chip);
  act(() => vi.advanceTimersByTime(1000));
  expect(chip.getAttribute('aria-expanded')).toBe('false');
  fireEvent.click(chip);
  expect(chip.getAttribute('aria-expanded')).toBe('true');
  expect(container.querySelector('.hx-machine__wait')).toBeNull();
  fireEvent.click(chip);
  expect(chip.getAttribute('aria-expanded')).toBe('false');
});
