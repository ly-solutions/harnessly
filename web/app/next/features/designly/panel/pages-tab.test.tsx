// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { t } from '@/next/i18n';
import PagesTab, { type IPageActions } from './pages-tab';

beforeEach(() => {
  vi.stubGlobal('matchMedia', (media: string) => ({
    media,
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }));
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
const pages = [
  { path: 'home', name: 'Home', defaultDevice: 'ipad' },
  { path: 'checkout', name: 'Checkout', defaultDevice: 'ip15' },
];
const props = {
  pages,
  current: 'home',
  changed: new Set<string>(),
  onPick: vi.fn(),
  hrefOf: (p: string) => `#${p}`,
};
const actions = (): IPageActions => ({
  create: vi.fn(),
  duplicate: vi.fn(),
  rename: vi.fn(),
  remove: vi.fn(),
  setDevice: vi.fn().mockResolvedValue(undefined),
  failed: vi.fn(),
});
const label = (name: string) => t(`next.ds.pages.${name}`);
const row = () => within(screen.getAllByRole('listitem')[1]).getByRole('button', { name: label('more') });
async function openSettings() {
  fireEvent.click(row());
  fireEvent.click(await screen.findByRole('menuitem', { name: label('settings') }));
  return screen.findByRole('region', { name: label('settings') });
}

it('edits the menu’s own page without navigating and restores focus on return', async () => {
  const edit = actions();
  render(<PagesTab {...props} actions={edit} />);
  const card = await openSettings();
  expect(within(card).getByText('Checkout')).toBeTruthy();
  const trigger = within(card).getByRole('button', { name: label('openDevice') });
  fireEvent.click(trigger);
  expect(
    (await screen.findByRole('menuitemradio', { name: t('next.site.devices.ip15') })).getAttribute(
      'aria-checked',
    ),
  ).toBe('true');
  fireEvent.click(screen.getByRole('menuitemradio', { name: label('personalDevice') }));
  await waitFor(() => expect(edit.setDevice).toHaveBeenCalledExactlyOnceWith('checkout', ''));
  expect(props.onPick).not.toHaveBeenCalled();
  await waitFor(() => expect(trigger.getAttribute('aria-expanded')).toBe('false'));
  await waitFor(() => expect(trigger.textContent).toContain(label('personalDevice')));
  fireEvent.click(within(card).getByRole('button', { name: t('next.ds.tab.pages') }));
  await waitFor(() => expect(document.activeElement).toBe(row()));
});
it('keeps page settings out of a read-only row menu', async () => {
  render(<PagesTab {...props} />);
  fireEvent.click(row());
  expect(await screen.findByRole('menuitem', { name: label('open') })).toBeTruthy();
  expect(screen.queryByRole('menuitem', { name: label('settings') })).toBeNull();
});

it('supports arrow navigation in the device list and closes each level with Escape', async () => {
  const edit = actions();
  render(<PagesTab {...props} actions={edit} />);
  const card = await openSettings();
  const trigger = within(card).getByRole('button', { name: label('openDevice') });
  trigger.focus();
  fireEvent.keyDown(trigger, { key: 'ArrowDown' });
  const menu = await screen.findByRole('menu', { name: label('openDevice') });
  const choices = within(menu).getAllByRole('menuitemradio');
  fireEvent.keyDown(menu, { key: 'End' });
  await waitFor(() => expect(document.activeElement).toBe(choices[choices.length - 1]));
  fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
  await waitFor(() => expect(document.activeElement).toBe(trigger));
  expect(screen.getByRole('region', { name: label('settings') })).toBe(card);
  fireEvent.keyDown(trigger, { key: 'Escape' });
  await waitFor(() => expect(document.activeElement).toBe(row()));
  expect(edit.setDevice).not.toHaveBeenCalled();
});
