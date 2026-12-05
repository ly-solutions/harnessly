// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import { runnerWorkTree, type IRunnerWork } from './runner-work';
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
