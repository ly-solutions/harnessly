// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WidgetTree, type IWidgetAction, type TWidgetNode } from './widget-tree';
import { widgetTypes } from './primitives.gen';
import gallery from './gallery.gen.json';
import { card, keys, meeting, options } from './sdk';

afterEach(cleanup);

interface IEntry {
  group: string;
  type: string;
  name: string;
  tree: TWidgetNode;
}

describe('WidgetTree', () => {
  it('draws every state of the gallery', () => {
    for (const entry of gallery as unknown as IEntry[]) {
      const { container, unmount } = render(<WidgetTree node={entry.tree} />);
      expect(container.querySelector('.hx-w-card'), `${entry.type}/${entry.name}`).not.toBeNull();
      unmount();
    }
  });

  it('has a gallery state for every primitive', () => {
    const shown = new Set(
      (gallery as unknown as IEntry[]).filter((e) => e.group === 'primitive').map((e) => e.type),
    );
    for (const t of widgetTypes) expect(shown.has(t), t).toBe(true);
  });

  it('sends the picked option with choose', () => {
    const onAction = vi.fn<(a: IWidgetAction) => void>();
    render(
      <WidgetTree
        onAction={onAction}
        node={card(
          { title: 'Срок' },
          options({ id: 'plan', options: [{ label: 'Сегодня' }, { label: 'В понедельник' }] }),
          keys({ items: [{ label: 'Выбрать', action: 'choose', choice: 'plan', primary: true }] }),
        )}
      />,
    );
    fireEvent.click(screen.getByRole('radio', { name: /В понедельник/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Выбрать' }));
    expect(onAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: 'choose', choice: 'plan', picked: ['В понедельник'] }),
    );
  });

  it('keeps the meeting time live', () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] });
    const start = Date.now() + 10 * 60_000;
    vi.setSystemTime(start - 10 * 60_000);
    const node = card(
      {},
      meeting({
        title: 'Созвон',
        start: new Date(start).toISOString(),
        end: new Date(start + 30 * 60_000).toISOString(),
      }),
    );
    const { container } = render(<WidgetTree node={node} />);
    expect(container.querySelector('.hx-w-meeting')?.getAttribute('data-phase')).toBe('soon');
    vi.useRealTimers();
  });

  it('greys keys out when read-only', () => {
    render(
      <WidgetTree
        readOnly
        node={card({}, keys({ items: [{ label: 'Ответить', action: 'reply', text: 'да' }] }))}
      />,
    );
    expect(screen.getByRole('button', { name: 'Ответить' })).toHaveProperty('disabled', true);
  });
});
