// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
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
    const onDismissAlert = vi.fn().mockResolvedValue(true);
    const onSnoozeAlert = vi.fn().mockResolvedValue(true);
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
    const onSnoozeAlert = vi.fn().mockResolvedValue(true);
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

  it('keeps paused and event tasks visible and opens their details without marking a run', () => {
    const onOpenRoutine = vi.fn();
    const props = {
      rail: baseRail,
      runs: [],
      onOpenRoutine,
      onOpenMessage: vi.fn(),
      onDismissAlert: vi.fn(),
      onSnoozeAlert: vi.fn(),
    };
    const { rerender } = render(
      <DotRail {...props} routines={[{ id: 'a', name: 'Проверка', enabled: false }]} />,
    );
    expect(screen.queryByText('Регулярных задач пока нет')).toBeNull();
    fireEvent.click(screen.getByText('На паузе'));
    expect(onOpenRoutine).toHaveBeenCalledWith('a', undefined);
    expect(localStorage.getItem('hx-dot-cron-read')).toBeNull();
    rerender(
      <DotRail
        {...props}
        routines={[
          { id: 'b', name: 'Изменения', enabled: true, trigger: { source: 'signal' } },
          { id: 'c', name: 'Расписание', enabled: true, trigger: { source: 'schedule' } },
        ]}
      />,
    );
    expect(screen.getByText('Ждёт события')).toBeTruthy();
    expect(screen.getByText('Нет данных о следующем запуске')).toBeTruthy();
    expect(screen.queryByText(/по расписанию/)).toBeNull();
  });

  it('opens the first supported report link from history without navigating to an unsafe URL', () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null);
    try {
      const { container } = render(
        <DotRail
          rail={baseRail}
          routines={routines}
          runs={[
            {
              ...runs[1],
              outcome: 'ok',
              summary: 'Отчёт за неделю',
              result: {
                artifacts: [
                  { kind: 'link', title: 'Внешняя ссылка', url: '//other.example.com' },
                  { kind: 'link', title: 'Отчёт', url: 'https://example.com/report' },
                ],
              },
            },
          ]}
          onOpenMessage={vi.fn()}
          onDismissAlert={vi.fn()}
          onSnoozeAlert={vi.fn()}
        />,
      );
      fireEvent.click(screen.getByRole('button', { name: /В работе и ждут/ }));
      const history = within(container.querySelector<HTMLElement>('[data-pane="hist"]')!);
      fireEvent.keyDown(history.getByText('Отчёт за неделю'), { key: 'Enter' });
      expect(open).toHaveBeenCalledTimes(1);
      expect(open).toHaveBeenCalledWith('https://example.com/report', '_blank', 'noopener,noreferrer');
    } finally {
      open.mockRestore();
    }
  });

  it('shows the latest status in the main pane and retains the previous report in history', () => {
    const onOpenRoutine = vi.fn();
    const createdAt = '2026-12-10T07:00:00Z';
    const { container } = render(
      <DotRail
        rail={baseRail}
        routines={routines}
        runs={[
          { id: 'old', ruleId: 'r1', createdAt: '2026-12-09T07:00:00Z', status: 'done', summary: 'Итог' },
          { id: 'retry', ruleId: 'r1', createdAt, status: 'running', workerStatus: 'retry_wait' },
          { id: 'uncertain', ruleId: 'r2', createdAt, status: 'failed', errorCode: 'delivery_unknown' },
          { id: 'extra', ruleId: 'other', createdAt, status: 'done', summary: 'Не показывать' },
        ]}
        runsFailed
        onOpenRoutine={onOpenRoutine}
        onOpenMessage={vi.fn()}
        onDismissAlert={vi.fn()}
        onSnoozeAlert={vi.fn()}
      />,
    );
    expect(screen.getByText('Не удалось загрузить всю историю запусков')).toBeTruthy();
    const main = within(container.querySelector<HTMLElement>('[data-pane="main"]')!);
    expect(main.getByText('В очереди')).toBeTruthy();
    expect(main.getByText('Нужна проверка')).toBeTruthy();
    expect(main.queryByText('Итог')).toBeNull();
    expect(screen.queryByText('Не показывать')).toBeNull();
    expect(screen.queryByText('Готово')).toBeNull();
    fireEvent.click(main.getByRole('button', { name: /В работе и ждут/ }));
    fireEvent.keyDown(screen.getByText('Итог'), { key: 'Enter' });
    expect(onOpenRoutine).toHaveBeenCalledWith('r1', 'old');
    expect(JSON.parse(localStorage.getItem('hx-dot-cron-read') ?? '{}')).toEqual({ old: true });
  });

  it('uses the nested report and error hint, including the report body in the tooltip', () => {
    vi.useFakeTimers();
    const { container } = render(
      <DotRail
        rail={baseRail}
        routines={routines}
        runs={[
          { ...runs[0], result: { summary: 'Кратко\r\nВторая строка', body: 'Подробный отчёт' } },
          { ...runs[1], errorHint: 'Проверка не пройдена', result: { summary: 'Готово' } },
        ]}
        onOpenMessage={vi.fn()}
        onDismissAlert={vi.fn()}
        onSnoozeAlert={vi.fn()}
      />,
    );
    const main = within(container.querySelector<HTMLElement>('[data-pane="main"]')!);
    expect(main.getByText('Ошибка запуска · Проверка не пройдена')).toBeTruthy();
    fireEvent.mouseEnter(main.getByText('Кратко').closest('.hx-dot-cr')!);
    act(() => {
      vi.advanceTimersByTime(400);
    });
    const text = screen.getByRole('tooltip').textContent;
    expect(text).toContain('Вторая строка');
    expect(text).toContain('Подробный отчёт');
  });

  it('keeps the visible run anchored when a refresh prepends history and opens its exact session turn', () => {
    const onOpenRoutine = vi.fn();
    const turn = {
      id: 'turn-2',
      ruleId: 'r1',
      sessionId: 'shared-session',
      createdAt: '2026-12-10T12:00:00Z',
      status: 'done',
      result: {
        summary: 'Второй ответ',
        artifacts: [{ kind: 'link', title: 'Отчёт', url: 'https://example.com/doc' }],
      },
    };
    const props = {
      rail: baseRail,
      routines,
      runs: [turn],
      onOpenRoutine,
      onOpenMessage: vi.fn(),
      onDismissAlert: vi.fn(),
      onSnoozeAlert: vi.fn(),
    };
    const { container, rerender } = render(<DotRail {...props} />);
    fireEvent.click(screen.getByRole('button', { name: /В работе и ждут/ }));
    const history = container.querySelector<HTMLElement>('.hx-dot-crh')!;
    const row = history.querySelector<HTMLElement>('[data-history-id="hist:turn-2"]')!;
    const geometry = vi.spyOn(row, 'getBoundingClientRect');
    geometry.mockReturnValue({ top: -10, bottom: 36 } as DOMRect);
    history.scrollTop = 90;
    fireEvent.scroll(history);
    geometry.mockReturnValue({ top: 36, bottom: 82 } as DOMRect);
    const next = {
      ...turn,
      id: 'turn-3',
      createdAt: '2026-12-10T13:00:00Z',
      result: { summary: 'Третий ответ' },
    };
    rerender(<DotRail {...props} runs={[next, turn]} />);
    expect(history.scrollTop).toBe(136);
    expect(container.querySelector('.hx-dot-crv')?.getAttribute('data-hist')).toBe('true');
    fireEvent.click(row);
    expect(onOpenRoutine).toHaveBeenCalledWith('r1', 'turn-2');
  });

  it('does not move the same cards when finishedAt arrives, or share read state with another account', () => {
    const props = {
      rail: baseRail,
      routines,
      runs: [
        { id: 'latest', ruleId: 'r1', status: 'done', createdAt: '2026-12-10T08:00:00Z' },
        { id: 'older', ruleId: 'r2', status: 'done', createdAt: '2026-12-10T07:00:00Z' },
      ],
      onOpenRoutine: vi.fn(),
      onOpenMessage: vi.fn(),
      onDismissAlert: vi.fn(),
      onSnoozeAlert: vi.fn(),
    };
    const { container, rerender } = render(<DotRail {...props} key="one" storageScope="one" />);
    const first = () => container.querySelector<HTMLElement>('[data-pane="main"] [data-id]')!;
    const original = first();
    expect(original.dataset.id).toBe('r1');
    rerender(
      <DotRail
        {...props}
        key="one"
        storageScope="one"
        runs={[props.runs[0], { ...props.runs[1], finishedAt: '2026-12-10T09:00:00Z' }]}
      />,
    );
    expect(first()).toBe(original);
    fireEvent.click(original);
    expect(original.dataset.read).toBe('true');
    rerender(<DotRail {...props} key="two" storageScope="two" />);
    expect(first().dataset.read).toBeUndefined();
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
