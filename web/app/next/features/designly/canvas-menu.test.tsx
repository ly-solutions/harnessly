// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, waitFor } from '@testing-library/react';
import CanvasMenu from '@/next/features/designly/canvas-menu';

describe('the page’s right-click menu (HRN-1764)', () => {
  it('opens with no item lit; the arrows light them in turn', () => {
    const parts = [
      [
        { id: 'change', icon: 'x', label: 'Изменить блок' },
        { id: 'ask', icon: 'x', label: 'Спросить агента' },
      ],
    ];
    const { getByRole, getAllByRole } = render(
      <CanvasMenu x={10} y={10} state="open" label="" parts={parts} onPick={vi.fn()} onClose={vi.fn()} />,
    );
    const menu = getByRole('menu');
    const items = getAllByRole('menuitem');
    expect(document.activeElement).toBe(menu);
    fireEvent.keyDown(menu, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(menu, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(items[1]);
    fireEvent.keyDown(menu, { key: 'ArrowUp' });
    expect(document.activeElement).toBe(items[0]);
  });

  it('keeps the active download visible across reopen and unlocks after completion', async () => {
    let finish!: () => void;
    const job = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const pick = vi.fn(() => job);
    const onClose = vi.fn();
    const item = { id: 'page-png', label: 'Save PNG', icon: 'image' };
    const open = () =>
      render(
        <CanvasMenu
          x={10}
          y={10}
          state="open"
          label=""
          parts={[[{ ...item, download: { ...item, jobKey: 'example', pick } }]]}
          onPick={vi.fn()}
          onClose={onClose}
        />,
      );
    const first = open();
    const row = first.getByRole('menuitem', { name: item.label });
    fireEvent.click(row);
    fireEvent.click(row);
    await waitFor(() => expect(row.getAttribute('aria-busy')).toBe('true'));
    expect(onClose).not.toHaveBeenCalled();
    first.unmount();
    const reopened = open().getByRole('menuitem', { name: item.label });
    expect(reopened.querySelector('.hx-spin')).toBeTruthy();
    fireEvent.click(reopened);
    expect(pick).toHaveBeenCalledTimes(1);
    finish();
    await waitFor(() => expect(reopened.hasAttribute('aria-busy')).toBe(false));
    fireEvent.click(reopened);
    expect(pick).toHaveBeenCalledTimes(2);
  });
});
