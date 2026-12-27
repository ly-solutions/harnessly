// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { pinLocale, t } from '@/next/i18n';
import { parseServerFrame } from '@/next/protocol/v2';
import NowBlock from './now';
import { activityLabel } from './now-activity';
import type { Now, ToolEntry } from './types';

const clock = 1_800_000;
const live: Now = { turnId: 'x:1#0', at: clock, action: null, thought: null, word: null };
const running: ToolEntry = {
  id: 'x:2#0',
  t: 'tool',
  turnId: live.turnId,
  rev: 1,
  at: clock,
  tool: 'exec_command',
  toolUseId: 'call',
  summary: 'do not print this',
  ok: null,
  output: null,
};
afterEach(() => {
  cleanup();
  pinLocale(null);
});

it('shows only one connection status and gives the timer back when online', () => {
  pinLocale('ru');
  const props = { startedAt: Date.now() - 2_500_000, now: null, machineName: 'dev-2' };
  const view = render(<NowBlock {...props} wait="machine" />);
  expect(screen.getAllByRole('status')).toHaveLength(1);
  expect(screen.getByText('Нет связи с dev-2. Жду подключения.')).toBeTruthy();
  expect(view.container.querySelector('.hx-now__time')).toBeNull();
  view.rerender(<NowBlock {...props} wait={null} now={{ ...live, at: Date.now(), phase: 'hooks' }} />);
  expect(screen.getByText(t('next.now.hooks'))).toBeTruthy();
  expect(screen.getByText(/Весь ход/)).toBeTruthy();
});

it('shows the operation, drops stale activity and never prints script arguments', () => {
  expect(activityLabel(null, running, 0, clock)).toBe(t('next.now.run'));
  const busy = { ...live, phase: 'checking' as const };
  expect(activityLabel(busy, undefined, 0, clock)).toBe(t('next.now.checking'));
  expect(activityLabel(busy, undefined, 0, clock + 60_000)).not.toBe(t('next.now.checking'));
  expect(activityLabel(null, running, clock + 1, clock + 2)).toBe(t('next.now.starting'));
  expect(
    activityLabel(
      { ...live, action: { tool: 'mcp__test__private', command: 'do not print this', summary: 'hidden' } },
      undefined,
      0,
      clock,
    ),
  ).toBe(t('next.now.tool'));
  expect(activityLabel(null, { ...running, ok: true }, 0, clock + 1)).not.toBe(t('next.now.run'));
  expect(activityLabel(null, { ...running, ok: false }, 0, clock + 1)).not.toBe(t('next.now.run'));
});

it('reads the new public activity category on the live channel and still accepts older runtimes', () => {
  const frame = (now: Now) =>
    parseServerFrame({ f: 'ev', ch: 'conv:tab-a', seq: 7, e: { type: 'now', ...now } });
  expect(frame({ ...live, phase: 'hooks' })).toMatchObject({ e: { phase: 'hooks' } });
  expect(frame(live)).toMatchObject({ e: { turnId: live.turnId } });
});
