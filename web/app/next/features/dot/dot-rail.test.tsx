// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { IDotRail, IDotRoutine, IDotRoutineRun } from './api';
import { DotRail } from './dot-rail';

afterEach(() => {
  cleanup();
  localStorage.clear();
  vi.useRealTimers();
});

const baseRail: IDotRail = {
  alerts: [
    {
      caseId: 'al1',
      title: 'Не входят на acme.example',
      sub: 'Прод · горит 40 мин',
      startedAt: Date.now() - 40 * 60_000,
      text: 'После выката вход падает с ошибкой сессии.',
      cardMessageId: 'm4',
    },
  ],
  today: [
    {
      id: 't1',
      kind: 'ev',
      time: '11:30',
      title: 'Стендап',
      past: true,
      sub: '11:30–11:45 · прошла',
      people: [
        { name: 'Пётр', role: 'бэкенд' },
        { name: 'Анна', role: 'продукт' },
      ],
    },
    {
      id: 't2',
      kind: 'now',
      time: '18:42',
      title: 'Возврат 0c7e9b29',
      duration: '48 мин',
      sub: 'Сейчас · осталось 48 мин',
      messageId: 'm4',
    },
    {
      id: 't3',
      kind: 'par',
      title: 'Влить HRN-2038',
      duration: 'ждёт CI',
      sub: 'параллельно',
    },
  ],
  focus: { items: [] },
};

const routines: IDotRoutine[] = [
  { id: 'r1', name: 'Утренняя сводка', enabled: true, next: [new Date(Date.now() + 3600e3).toISOString()] },
  { id: 'r2', name: 'Сверка выплат', enabled: true, next: [new Date(Date.now() + 7200e3).toISOString()] },
];

const runs: IDotRoutineRun[] = [
  {
    id: 'run1',
    ruleId: 'r1',
    status: 'done',
    outcome: 'ok',
    summary: 'Подготовил сводку за ночь',
    createdAt: new Date(Date.now() - 3600e3).toISOString(),
    machineId: 'm1',
    conversationId: 'c1',
  },
  {
    id: 'run2',
    ruleId: 'r2',
    status: 'done',
    outcome: 'failed',
    summary: 'Не сходится 12 400 ₽',
    createdAt: new Date(Date.now() - 1800e3).toISOString(),
  },
];

describe('DotRail (HRN-2065)', () => {
  it('renders alerts, today timeline, and routines islands with actions', () => {
    const onOpenMessage = vi.fn();
    const onDismissAlert = vi.fn();
    const onSnoozeAlert = vi.fn();
    const onOpenRunChat = vi.fn();

    render(
      <DotRail
        rail={baseRail}
        routines={routines}
        runs={runs}
        onOpenMessage={onOpenMessage}
        onOpenRunChat={onOpenRunChat}
        onDismissAlert={onDismissAlert}
        onSnoozeAlert={onSnoozeAlert}
      />,
    );

    expect(screen.getByText('Алерты')).toBeTruthy();
    expect(screen.getByText('Не входят на acme.example')).toBeTruthy();
    expect(screen.getByRole('region', { name: 'Сегодня' })).toBeTruthy();
    expect(screen.getByText('Возврат 0c7e9b29')).toBeTruthy();
    expect(screen.getByText('Влить HRN-2038')).toBeTruthy();
    expect(screen.getByText('Регулярные задачи')).toBeTruthy();
    expect(screen.getAllByText('Утренняя сводка').length).toBeGreaterThan(0);

    // Click «Не важно» dismisses alert via callback.
    fireEvent.click(screen.getByRole('button', { name: 'Не важно' }));
    expect(onDismissAlert).toHaveBeenCalledWith('al1');

    // Click on a timeline item with messageId opens that message.
    fireEvent.click(screen.getByText('Возврат 0c7e9b29'));
    expect(onOpenMessage).toHaveBeenCalledWith('m4');

    // Switch routines island to history view and back.
    fireEvent.click(screen.getByRole('button', { name: /В работе и ждут/ }));
    expect(screen.getByRole('button', { name: /История запусков/ })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /История запусков/ }));
  });

  it('shows hover Hint tooltip and snoozes an alert', () => {
    vi.useFakeTimers();
    const onSnoozeAlert = vi.fn();
    render(
      <DotRail
        rail={baseRail}
        routines={[]}
        runs={[]}
        onOpenMessage={vi.fn()}
        onDismissAlert={vi.fn()}
        onSnoozeAlert={onSnoozeAlert}
      />,
    );

    fireEvent.mouseEnter(screen.getByText('Не входят на acme.example').closest('.hx-dot-al__r')!);
    act(() => {
      vi.advanceTimersByTime(400);
    });

    expect(screen.getByRole('tooltip')).toBeTruthy();
    expect(screen.getByText('Напомнить через')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: '1 час' }));
    expect(onSnoozeAlert).toHaveBeenCalledTimes(1);
    expect(onSnoozeAlert.mock.calls[0]![0]).toBe('al1');
  });

  it('marks a routine run as read and opens its chat', () => {
    const onOpenRunChat = vi.fn();
    render(
      <DotRail
        rail={{ alerts: [], today: [], focus: { items: [] } }}
        routines={routines}
        runs={runs}
        onOpenMessage={vi.fn()}
        onOpenRunChat={onOpenRunChat}
        onDismissAlert={vi.fn()}
        onSnoozeAlert={vi.fn()}
      />,
    );

    expect(screen.queryByText('Алерты')).toBeNull();
    const row = screen.getAllByText('Утренняя сводка')[0]!.closest('.hx-dot-cr')!;
    fireEvent.click(row);
    expect(onOpenRunChat).toHaveBeenCalledWith('m1', 'c1');
    expect(JSON.parse(localStorage.getItem('hx-dot-cron-read') ?? '{}')).toMatchObject({ run1: true });
  });

  it('switches calendar days and shows partial-signin notice (HRN-2094)', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-08T12:00:00Z'));
    const onChangeDate = vi.fn();
    render(
      <DotRail
        rail={{
          date: '2026-12-08',
          isToday: true,
          calendarPartial: true,
          alerts: [],
          today: [],
          focus: { items: [] },
        }}
        selectedDate="2026-12-08"
        onChangeDate={onChangeDate}
        routines={[]}
        runs={[]}
        onOpenMessage={vi.fn()}
        onDismissAlert={vi.fn()}
        onSnoozeAlert={vi.fn()}
      />,
    );

    expect(screen.getByTestId('rail-calendar-partial')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Следующий день' }));
    expect(onChangeDate).toHaveBeenCalledWith('2026-12-09');
    fireEvent.click(screen.getByRole('button', { name: 'Предыдущий день' }));
    expect(onChangeDate).toHaveBeenCalledWith('2026-12-07');
  });

  it('says a failed read of the routines, not «no routines» (HRN-2133)', () => {
    const props = {
      rail: baseRail,
      routines: [],
      runs: [],
      onOpenMessage: vi.fn(),
      onDismissAlert: vi.fn(),
      onSnoozeAlert: vi.fn(),
    };
    const { rerender } = render(<DotRail {...props} routinesFailed />);
    expect(screen.getByText('Не удалось загрузить регулярные задачи')).toBeTruthy();
    expect(screen.queryByText('Регулярных задач пока нет')).toBeNull();
    rerender(<DotRail {...props} />);
    expect(screen.getByText('Регулярных задач пока нет')).toBeTruthy();
  });

  it('says that the day and the routines are loading or failed, never that there is nothing', () => {
    const props = { runs: [], onOpenMessage: vi.fn(), onDismissAlert: vi.fn(), onSnoozeAlert: vi.fn() };
    const { rerender } = render(<DotRail {...props} rail={null} routines={null} />);
    expect(screen.getAllByText('Загрузка…')).toHaveLength(2);
    expect(screen.queryByText('Сегодня пока свободно')).toBeNull();
    rerender(<DotRail {...props} rail={null} railFailed routines={null} routinesFailed />);
    expect(screen.getByText('Не удалось загрузить день')).toBeTruthy();
    expect(screen.getByText('Не удалось загрузить регулярные задачи')).toBeTruthy();
    rerender(<DotRail {...props} rail={{ ...baseRail, today: [] }} routines={[]} />);
    expect(screen.getByText('Сегодня пока свободно')).toBeTruthy();
  });

  it('does not show one day under the heading of another while it loads', () => {
    render(
      <DotRail
        rail={baseRail}
        routines={[]}
        runs={[]}
        selectedDate="2031-01-02"
        onOpenMessage={vi.fn()}
        onDismissAlert={vi.fn()}
        onSnoozeAlert={vi.fn()}
      />,
    );
    expect(baseRail.today.length).toBeGreaterThan(0);
    expect(screen.queryByText(baseRail.today[0].title)).toBeNull();
    expect(screen.getByText('Загрузка…')).toBeTruthy();
  });
});
