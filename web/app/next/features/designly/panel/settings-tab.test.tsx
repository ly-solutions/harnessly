// @vitest-environment jsdom
import { cleanup, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { t } from '@/next/i18n';
import SettingsTab from './settings-tab';

afterEach(cleanup);

it('shows only the board’s states when the board declares no controls', () => {
  const ui = render(<SettingsTab controls={[]} onChange={vi.fn()} onReset={vi.fn()} />);
  expect(ui.getByText(t('next.ds.settings.none'))).toBeTruthy();
  expect(ui.queryByRole('button')).toBeNull();
  expect(ui.queryByRole('combobox')).toBeNull();
});

it('shows that the settings load until the board says them', () => {
  const ui = render(<SettingsTab controls={null} onChange={vi.fn()} onReset={vi.fn()} />);
  expect(ui.getByRole('status', { name: t('next.ds.settings.loading') })).toBeTruthy();
  expect(ui.queryByText(t('next.ds.settings.none'))).toBeNull();
});
