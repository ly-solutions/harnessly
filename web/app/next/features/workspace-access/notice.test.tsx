// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { pinLocale } from '@/next/i18n';
import { flush } from '@/next/core/store';
import { savingData, setDataSaver } from '@/next/core/net/data-saver';
import WorkspaceNotice from './notice';

afterEach(() => {
  cleanup();
  setDataSaver(false);
  pinLocale(null);
});

it('changes data saver on a disconnected device and follows the other window without a reload', () => {
  pinLocale('ru');
  const retry = vi.fn();
  render(<WorkspaceNotice problem="offline" onRetry={retry} hubEntry={null} />);
  const toggle = screen.getByRole('button', { name: 'Экономия трафика' });
  fireEvent.click(toggle);
  act(flush);
  expect(savingData()).toBe(true);
  expect(localStorage.getItem('hx-data-saver')).toBe('1');
  expect(toggle.getAttribute('aria-pressed')).toBe('true');
  expect(retry).not.toHaveBeenCalled();
  act(() => {
    localStorage.setItem('hx-data-saver', '0');
    window.dispatchEvent(new StorageEvent('storage', { key: 'hx-data-saver' }));
    flush();
  });
  expect(toggle.getAttribute('aria-pressed')).toBe('false');
});
