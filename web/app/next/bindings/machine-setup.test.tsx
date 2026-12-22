// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MachineSetup } from '@/next/bindings/machine-setup';
import { pinLocale } from '@/next/i18n';
import type { MachineId } from '@/next/protocol/v2';

const view = vi.hoisted(() => ({ left: {} as Record<string, string[]> }));
vi.mock('@/next/features/setup/api', async (original) => {
  const real = await original<typeof import('@/next/features/setup/api')>();
  return {
    ...real,
    loadSetup: () => Promise.resolve({ status: 404 }),
    loadBase: (machine: string) => {
      const left = view.left[machine] ?? [];
      return Promise.resolve({
        ok: true,
        value: real.readBaseView({
          service: true,
          running: false,
          done: left.length === 0,
          items: ['git', 'node', 'voice'].map((id) => ({
            id,
            title: id,
            status: left.includes(id) ? 'error' : 'ok',
          })),
        }),
      });
    },
  };
});

const a = 'machine-a' as MachineId;
const b = 'machine-b' as MachineId;
const onOpenSafe = () => undefined;
const card = () => screen.queryByRole('list', { name: 'Machine setup' });
const open = (machine: MachineId) => render(<MachineSetup machine={machine} onOpenSafe={onOpenSafe} />);
/** The page looks at the machine again when it becomes visible. */
const lookAgain = () => fireEvent(document, new Event('visibilitychange'));
const kept = () => JSON.parse(localStorage.getItem('hx.setup.hidden') ?? '{}') as Record<string, string>;

const hide = async (machine: MachineId) => {
  const page = open(machine);
  await waitFor(() => expect(card()).not.toBeNull());
  fireEvent.click(screen.getByRole('button', { name: 'Hide' }));
  await waitFor(() => expect(card()).toBeNull());
  return page;
};

beforeEach(() => {
  pinLocale('en');
  localStorage.clear();
  view.left = { [a]: ['node', 'voice'], [b]: ['voice'] };
});
afterEach(() => {
  cleanup();
  pinLocale(null);
});

describe('the hidden setup card', () => {
  it('is hidden on its own machine only', async () => {
    const page = await hide(a);
    page.rerender(<MachineSetup machine={b} onOpenSafe={onOpenSafe} />);
    await waitFor(() => expect(card()).not.toBeNull());
    page.rerender(<MachineSetup machine={a} onOpenSafe={onOpenSafe} />);
    await waitFor(() => expect(card()).toBeNull());
  });

  it('stays hidden while tools get installed and comes back when an installed one breaks', async () => {
    await hide(a);
    view.left[a] = ['voice'];
    lookAgain();
    await waitFor(() => expect(kept()[a]).toBe('|voice'));
    expect(card()).toBeNull();
    view.left[a] = ['node', 'voice'];
    lookAgain();
    await waitFor(() => expect(card()).not.toBeNull());
  });

  it('reads the bare hash of an older page as nothing hidden', async () => {
    localStorage.setItem('hx.setup.hidden', '|node,voice');
    open(b);
    await waitFor(() => expect(card()).not.toBeNull());
    fireEvent.click(screen.getByRole('button', { name: 'Hide' }));
    expect(kept()).toEqual({ [b]: '|voice' });
  });
});
