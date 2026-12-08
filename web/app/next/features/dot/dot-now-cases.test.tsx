// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { IDotMessage } from './api';
import { DotNow } from './dot-priority';

afterEach(cleanup);

const loud: IDotMessage = {
  id: 'm1',
  userId: 'u1',
  role: 'dot',
  body: 'Старая громкая карточка.',
  sourceKind: 'external',
  createdAt: Date.now(),
  importance: 5,
};

describe('DotNow from cases (HRN-2045)', () => {
  it('shows the cases that wait for the person, not the loud messages', () => {
    const onDismiss = vi.fn();
    render(
      <DotNow
        messages={[loud]}
        focus={{
          items: [
            {
              caseId: 'dw_1',
              title: 'Договор с подрядчиком',
              why: 'Тимофей ждёт ответ про п. 4.2',
              dueLabel: 'до пт 18:00',
              updatedAt: 1,
            },
          ],
        }}
        onDismiss={onDismiss}
      />,
    );
    expect(screen.getByText('Договор с подрядчиком')).toBeTruthy();
    expect(screen.getByText(/Тимофей ждёт ответ про п\. 4\.2 — до пт 18:00/)).toBeTruthy();
    expect(screen.queryByText('Старая громкая карточка.')).toBeNull();
    fireEvent.click(screen.getByText('Уже ответил'));
    expect(onDismiss).toHaveBeenCalledWith('dw_1', 'answered');
  });

  it('an empty focus of the cases shows nothing, the old focus is archived', () => {
    const { container } = render(<DotNow messages={[loud]} focus={{ items: [] }} />);
    expect(container.textContent).toBe('');
  });

  it('without the cases (a replay, an old hub) the focus comes from the feed', () => {
    render(<DotNow messages={[loud]} />);
    expect(screen.getByText('Старая громкая карточка.')).toBeTruthy();
  });
});
