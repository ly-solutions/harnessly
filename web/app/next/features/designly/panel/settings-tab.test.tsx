// @vitest-environment jsdom
import { render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { t } from '@/next/i18n';
import SettingsTab from './settings-tab';

it('shows only the board’s states when the board declares no controls', () => {
  const ui = render(<SettingsTab controls={[]} onChange={vi.fn()} onReset={vi.fn()} />);
  expect(ui.getByText(t('next.ds.settings.none'))).toBeTruthy();
  expect(ui.queryByRole('button')).toBeNull();
  expect(ui.queryByRole('combobox')).toBeNull();
});
