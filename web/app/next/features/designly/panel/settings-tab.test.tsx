// @vitest-environment jsdom
import { act, fireEvent, render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import SettingsTab from '@/next/features/designly/panel/settings-tab';
import { t } from '@/next/i18n';

it('lets an editor set the first default even when the board declares no controls', async () => {
  const save = vi.fn(async () => {});
  const props = { controls: [], onChange: vi.fn(), onReset: vi.fn() };
  const ui = render(<SettingsTab {...props} pageDevice={{ value: '', saving: false, onChange: save }} />);
  const select = ui.getByRole('combobox', { name: t('next.ds.settings.openDevice') });
  await act(async () => {
    fireEvent.change(select, { target: { value: 'ip15' } });
  });
  expect(save).toHaveBeenCalledWith('ip15');
  expect(props.onChange).not.toHaveBeenCalled();
  ui.rerender(<SettingsTab {...props} />);
  expect(ui.queryByRole('combobox')).toBeNull();
});
