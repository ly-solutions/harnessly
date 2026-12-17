// @vitest-environment jsdom
// Removing a row from the notification centre finishes even while the centre re-renders underneath.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import { PortalContext } from '@/next/ui/portal';
import { LEAVE_MS } from '@/next/features/notifications/motion';
import NotificationCenter, {
  NOTIFICATION_KIND,
  type INotification,
} from '@/next/features/notifications/notification-center';

beforeAll(() => pinLocale('en'));
beforeEach(() => {
  vi.useFakeTimers();
  window.matchMedia = vi.fn().mockReturnValue({
    matches: false,
    media: '',
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }) as unknown as typeof window.matchMedia;
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const failedItem = (id: string): INotification => ({
  id: `log:${id}`,
  kind: NOTIFICATION_KIND.failed,
  icon: 'circle-alert',
  title: `Chat ${id}`,
  text: 'Turn failed',
  at: 1_000,
  unread: true,
  chatId: id,
});

describe('NotificationCenter', () => {
  it('calls onRemove after LEAVE_MS even when the centre keeps re-rendering', () => {
    const anchor = document.createElement('button');
    const portal = document.createElement('div');
    document.body.appendChild(anchor);
    document.body.appendChild(portal);
    const portalRef = { current: portal };
    const items = [failedItem('c1')];
    const onRemove = vi.fn();

    const tree = (now: number) => (
      <PortalContext.Provider value={portalRef}>
        <NotificationCenter
          open
          anchor={anchor}
          side="right"
          items={items}
          now={now}
          onClose={vi.fn()}
          onOpenItem={vi.fn()}
          onRemove={onRemove}
        />
      </PortalContext.Provider>
    );

    const { rerender } = render(tree(2_000));

    const removeBtn = screen.getByRole('button', { name: 'Remove' });
    fireEvent.click(removeBtn);

    // Frequent re-renders (e.g. a chat streaming behind the popover) must not reset the leaving timer.
    for (let step = 1; step <= 5; step++) {
      act(() => {
        vi.advanceTimersByTime(50);
      });
      rerender(tree(2_000 + step * 50));
    }

    expect(5 * 50).toBeGreaterThanOrEqual(LEAVE_MS);
    expect(onRemove).toHaveBeenCalledTimes(1);
    expect(onRemove).toHaveBeenCalledWith(items);
    anchor.remove();
    portal.remove();
  });
});
