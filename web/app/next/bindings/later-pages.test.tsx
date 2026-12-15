// @vitest-environment jsdom
import { act, cleanup, render, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import { DesignlyView, RoutinesPage } from './later-pages';

const gates = vi.hoisted(() => {
  const page = () => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => {
      finish = resolve;
    });
    return { pending, finish };
  };
  return { design: page(), tasks: page() };
});
vi.mock('@/next/bindings/designly', async () => {
  await gates.design.pending;
  return { default: () => <div>Library ready</div> };
});
vi.mock('@/next/features/routines/routines-page', async () => {
  await gates.tasks.pending;
  return { default: () => <div>Tasks ready</div> };
});
afterEach(() => {
  cleanup();
  pinLocale(null);
});
describe('launching a page before its chunk arrives', () => {
  it('shows Sinopia artwork immediately and yields to the library', async () => {
    pinLocale('ru');
    const screen = render(<DesignlyView machine="demo" />);
    const status = screen.getByRole('status');
    expect(status.textContent).toContain('Sinopia Studio');
    expect(status.querySelector('svg')).toBeTruthy();
    expect(status.querySelector('img')).toBeNull();
    await act(async () => gates.design.finish());
    expect(screen.getByRole('status')).toBe(status);
    await screen.findByText('Library ready');
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull(), { timeout: 2000 });
    screen.unmount();
    const cached = render(<DesignlyView machine="demo" />);
    expect(cached.getByText('Library ready')).toBeTruthy();
    expect(screen.queryByRole('status')).toBeNull();
  });
  it('shows the localized routines artwork without waiting for a timer', async () => {
    pinLocale('ru');
    const screen = render(<RoutinesPage machine="demo" onOpenDrawer={vi.fn()} />);
    const status = screen.getByRole('status');
    expect(status.textContent).toContain('Автоматизации');
    expect(status.querySelector('svg')).toBeTruthy();
    await act(async () => gates.tasks.finish());
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull(), { timeout: 2000 });
    expect(screen.getByText('Tasks ready')).toBeTruthy();
    expect(screen.queryByRole('status')).toBeNull();
  });
});
