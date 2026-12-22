// @vitest-environment jsdom
import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { readLimitsOf, type IAsked } from '@/next/features/limits/model';
import { AccountUsage } from '@/next/features/settings/account-usage';

afterEach(cleanup);

const now = Date.now() / 1000;
const soon = now + 3 * 3600 + 20 * 60 + 5;

it('shows only reported windows with exact reset dates and keeps actions when limits are absent', () => {
  const limits = readLimitsOf({
    codex: { plan: 'ChatGPT Pro Lite', updatedAt: now, sevenDay: { usedPct: 12, resetsAt: now + 86400 } },
  })!.codex;
  const view = render(<AccountUsage limits={limits} />);
  const text = view.container.textContent;
  expect(text).toContain('ChatGPT Pro Lite');
  expect(text).toContain('88%');
  expect(text).toContain('12%');
  expect(text).toContain('Resets in');
  expect(view.container.querySelectorAll('.hx-usage__window')).toHaveLength(1);
  view.rerender(
    <AccountUsage limits={null}>
      <button>Start</button>
    </AccountUsage>,
  );
  expect(view.getByRole('button').textContent).toBe('Start');
  expect(view.container.textContent).toContain('Not known');
});

it('tells the reset as a span and a moment, the windows of a model, and a window whose reset has passed', () => {
  const limits = readLimitsOf({
    codex: {
      updatedAt: now,
      fiveHour: { usedPct: 30, resetsAt: soon },
      sevenDay: { usedPct: 99, resetsAt: now - 60 },
      extra: [
        { id: 'm5', title: 'Model-S', kind: 'five_hour', usedPct: 40, resetsAt: soon },
        { id: 'm7', title: 'Model-S', usedPct: 50, resetsAt: now + 90000 },
      ],
    },
  })!.codex;
  const { container } = render(<AccountUsage limits={limits} pool="Main" />);
  const rows = [...container.querySelectorAll('.hx-usage__window')].map((row) => row.textContent);
  expect(rows).toHaveLength(4);
  expect(rows[0]).toMatch(/^Main · .*70% left.*Resets in 3 h 20 min · /);
  // What was used before a reset that has passed says nothing of now.
  expect(rows[1]).not.toContain('99');
  expect(rows[1]).toContain('Reset passed');
  expect(rows[2]).toMatch(/^Model-S · .*60% left/);
  expect(rows[3]).toMatch(/^Model-S · .*50% left/);
});

it('tells the balance of an account without windows and whose count the figures are', () => {
  const limits = readLimitsOf({
    profiles: {
      'api:deepseek/a': {
        profile: 'api:deepseek',
        account: 'a',
        updatedAt: now,
        estimate: true,
        balance: { amount: 3, currency: 'USD' },
      },
    },
  })!.profiles['api:deepseek/a'];
  const text = render(<AccountUsage limits={limits} />).container.textContent;
  expect(text).toContain('$3.00 on the account');
  expect(text).toContain('estimate');
  expect(text).not.toContain('Not known');
});

it('does not tell the machine’s guess of a window that was read before it began', () => {
  // The machine carries an old reading over its reset: nothing used, and a reset five hours on.
  const row = (sampledAt: number) =>
    render(
      <AccountUsage
        limits={
          readLimitsOf({
            codex: { fiveHour: { usedPct: 0, resetsAt: soon, sampledAt }, updatedAt: sampledAt },
          })!.codex
        }
      />,
    ).container.querySelector('.hx-usage__window')?.textContent;
  expect(row(now - 86_400)).toContain('Reset passed');
  expect(row(now - 86_400)).not.toContain('100%');
  cleanup();
  expect(row(now - 60)).toContain('100% left');
});

it('asks again on a press and says why nothing new came', () => {
  const onRefresh = vi.fn();
  const said = (state: IAsked['state'], nextAt: number | null = null): IAsked => ({
    key: 'codex',
    state,
    nextAt,
  });
  const draw = (answer: IAsked | 'failed' | null, busy = false) => (
    <AccountUsage limits={null} loading refresh={{ busy, said: answer, onRefresh }} />
  );
  const view = render(draw(null));
  expect(view.container.textContent).toBe('Refresh');
  fireEvent.click(view.getByRole('button'));
  expect(onRefresh).toHaveBeenCalledOnce();
  view.rerender(draw(said('wait', Date.now() + 110_000)));
  expect(view.getByRole('status').textContent).toContain('2 min');
  view.rerender(draw(said('expired')));
  expect(view.getByRole('status').textContent).toContain('expired');
  view.rerender(draw(said('failed', Date.now() + 1_800_000)));
  expect(view.getByRole('status').textContent).toContain('30 min');
  view.rerender(draw('failed'));
  expect(view.getByRole('status').textContent).toContain('older version');
  view.rerender(draw(said('read', Date.now() + 60_000)));
  expect(view.getByRole('status').textContent).toBe('Updated');
  // The region stays while it has nothing to say, so a screen reader hears what comes into it.
  view.rerender(draw(null, true));
  expect(view.getByRole('status').textContent).toBe('');
});
