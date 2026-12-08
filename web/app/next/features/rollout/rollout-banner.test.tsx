// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { type ReactNode } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import { PortalContext } from '@/next/ui/portal';
import RolloutBanner from './rollout-banner';
import { ROLLOUT, rolloutHiddenStore, rolloutStore, setRolloutFetch, stopRollout } from './rollout';

beforeAll(() => pinLocale('ru'));
beforeEach(() => {
  vi.useFakeTimers();
  setRolloutFetch(async () => new Response(JSON.stringify({ active: true }), { status: 200 }));
  rolloutStore.set(ROLLOUT.active);
  rolloutHiddenStore.set(false);
});
afterEach(() => {
  cleanup();
  document.body.innerHTML = '';
  stopRollout();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const inRoot = (ui: ReactNode) => {
  const hostEl = document.createElement('div');
  hostEl.className = 'hx-root';
  document.body.appendChild(hostEl);
  const host = { current: hostEl };
  return render(<PortalContext.Provider value={host}>{ui}</PortalContext.Provider>);
};

describe('RolloutBanner', () => {
  it('hides on clicking the close button', () => {
    inRoot(<RolloutBanner />);
    const btn = screen.getByRole('button', { name: 'Скрыть' });
    fireEvent.click(btn);
    expect(rolloutHiddenStore.get()).toBe(true);
    act(() => {
      vi.advanceTimersByTime(50);
    });
    expect(screen.getByRole('status').getAttribute('data-state')).toBe('closing');
    act(() => {
      vi.advanceTimersByTime(400);
    });
    expect(screen.queryByRole('status')).toBeNull();
  });

  it('hides on trackpad vertical wheel swipe', () => {
    inRoot(<RolloutBanner />);
    const banner = screen.getByRole('status');
    fireEvent.wheel(banner, { deltaY: 30, deltaX: 0 });
    expect(rolloutHiddenStore.get()).toBe(true);
  });

  it('hides on pointer drag upward', () => {
    inRoot(<RolloutBanner />);
    const banner = screen.getByRole('status');
    fireEvent.pointerDown(banner, { pointerId: 1, clientY: 50 });
    fireEvent.pointerMove(banner, { pointerId: 1, clientY: 20 });
    fireEvent.pointerUp(banner, { pointerId: 1, clientY: 20 });
    expect(rolloutHiddenStore.get()).toBe(true);
  });

  it('omits the close button when rollout is done', () => {
    rolloutStore.set(ROLLOUT.done);
    inRoot(<RolloutBanner />);
    expect(screen.queryByRole('button', { name: 'Скрыть' })).toBeNull();
  });
});
