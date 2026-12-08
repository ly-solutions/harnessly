// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { DelegationWork, runnerWorkTree, type IRunnerWork } from './runner-work';
import { WidgetTree, spanText } from './widget-tree';

afterEach(cleanup);

const going: IRunnerWork = {
  title: 'HRN-1984',
  state: 'working',
  startedAt: Date.now() - 14 * 60_000,
  model: 'claude-opus-5-5',
  plan: [
    { text: 'Нашёл, где сравниваются события', state: 'done' },
    { text: 'Повторил на 15 сообщениях', state: 'done' },
    { text: 'Делаю ключ без счётчика', state: 'now' },
    { text: 'Повтор обновляет старое', state: 'next' },
    { text: 'Тесты', state: 'next' },
    { text: 'Пуш', state: 'next' },
  ],
  action: 'правлю scout.go',
  tools: 12,
};

describe('the runner work widget (HRN-1995)', () => {
  it('shows the step, the last action, how long and the plan around the step', () => {
    render(<WidgetTree node={runnerWorkTree(going, { task: 'HRN-1984', area: 'work', runner: 'dev-2' })} />);
    expect(screen.getAllByText('Делаю ключ без счётчика').length).toBeGreaterThan(0);
    expect(screen.getByText('правлю scout.go')).toBeTruthy();
    expect(screen.getByText('14 мин')).toBeTruthy();
    expect(screen.getByText('dev-2 · Opus 5.5')).toBeTruthy();
    expect(screen.getByText('ещё 1')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Остановить' })).toBeTruthy();
  });

  it('uses the current inferred stage in the heading after the action moves on (HRN-2013)', () => {
    const tree = runnerWorkTree(
      {
        ...going,
        derived: true,
        said: 'Собираю промпты для ревью',
        plan: [
          { text: 'Изучаю файлы и контекст', state: 'done' },
          { text: 'Проверяю: тесты и сборка', state: 'now' },
        ],
        action: 'гоняю тесты',
      },
      {},
    );
    if (tree.type !== 'card') throw new Error('Expected a runner card');
    expect(tree.children?.[0]?.props).toMatchObject({
      now: 'Проверяю: тесты и сборка',
      action: 'гоняю тесты',
    });
    const { container } = render(<WidgetTree node={tree} />);
    expect(container.querySelector('.hx-w-work__now b')?.textContent).toBe('Проверяю: тесты и сборка');
    expect(screen.queryByText('Собираю промпты для ревью')).toBeNull();
  });

  it('shows one collapsed delegation row with progress and keeps stop inside the plan', () => {
    const onStop = vi.fn();
    const { container } = render(<DelegationWork work={going} onStop={onStop} />);
    const details = container.querySelector('details')!;
    const summary = details.querySelector('summary')!;
    expect(summary.textContent).toContain('Делаю ключ без счётчика');
    expect(summary.textContent).toMatch(/3 (из|of) 6/);
    expect(details.open).toBe(false);
    const stop = screen.getByText(/^(Остановить|Stop)$/);
    expect(stop.closest('.hx-deleg__work-body')?.parentElement).toBe(details);
    expect(summary.contains(stop)).toBe(false);
    details.open = true;
    fireEvent.click(stop);
    expect(onStop).toHaveBeenCalledOnce();
    expect(details.querySelector('[aria-current="step"]')?.textContent).toBe('Делаю ключ без счётчика');
  });

  it('counts the second step of two as 2 of 2 while it is in progress', () => {
    const plan = [
      { text: 'Изучаю файлы и контекст', state: 'done' },
      { text: 'Проверяю: тесты и сборка', state: 'now' },
    ] as const;
    const { container } = render(<DelegationWork work={{ ...going, plan: [...plan] }} onStop={() => {}} />);
    expect(container.querySelector('summary')?.textContent).toMatch(/Проверяю: тесты и сборка2 (из|of) 2/);
  });

  it('uses the last action without a plan and hides an empty runner', () => {
    const { rerender, container } = render(
      <DelegationWork work={{ ...going, plan: [] }} onStop={() => {}} />,
    );
    expect(container.querySelector('summary')?.textContent).toBe('правлю scout.go');
    rerender(<DelegationWork work={{ ...going, plan: [], action: undefined }} onStop={() => {}} />);
    expect(container.firstChild).toBeNull();
  });

  it('turns into the result in place, and never draws an unknown runner as at work', () => {
    const done = {
      ...going,
      state: 'done' as const,
      endedAt: going.startedAt + 34 * 60_000,
      result: 'Выкачено: 1814 → 41',
    };
    render(<WidgetTree node={runnerWorkTree(done, {})} />);
    expect(screen.getByText('Выкачено: 1814 → 41')).toBeTruthy();
    expect(screen.getByText('за 34 мин')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Остановить' })).toBeNull();
    cleanup();
    render(<WidgetTree node={runnerWorkTree(null, { task: 'HRN-1984' })} />);
    expect(screen.getByText(/Раннер не отвечает/)).toBeTruthy();
    expect(screen.queryByLabelText('работает')).toBeNull();
  });

  it('says spans in minutes and hours', () => {
    expect(spanText(30_000)).toBe('1 мин');
    expect(spanText(65 * 60_000)).toBe('1 ч 5 мин');
    expect(spanText(120 * 60_000)).toBe('2 ч');
  });
});
