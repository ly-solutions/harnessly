// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { runtimeJson } from '@/next/core/net/runtime-json';
import { t } from '@/next/i18n';
import SubagentModel from './subagent-model';

vi.mock('@/next/core/net/runtime-json', () => ({ runtimeJson: vi.fn() }));
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

it('cannot bring an old model choice back after a reset overtakes its refresh', async () => {
  const mix = ['high', 'medium', 'ultra'].map((effort) => ({ provider: 'codex', model: 'Astra', effort }));
  const previous = { mix, from: 'chat' };
  let releaseRead!: (value: unknown) => void;
  let releaseReset!: (value: unknown) => void;
  vi.mocked(runtimeJson)
    .mockResolvedValueOnce(previous)
    .mockReturnValueOnce(
      new Promise((resolve) => {
        releaseRead = resolve;
      }),
    )
    .mockReturnValueOnce(
      new Promise((resolve) => {
        releaseReset = resolve;
      }),
    );
  const view = (beat: string) => <SubagentModel machine="vm" conv="tab-a" agents={[]} beat={beat} />;
  const result = render(view('ready'));
  const reset = await screen.findByRole('button', { name: t('next.delegation.standingReset') });
  const summary = result.container.querySelector('summary')!;
  expect(summary.textContent).toContain('3');
  fireEvent.click(summary);
  expect(result.container.querySelectorAll('li')).toHaveLength(3);
  result.rerender(view('working'));
  fireEvent.click(reset);
  fireEvent.click(reset);
  expect(vi.mocked(runtimeJson).mock.calls.filter((args) => args[2]?.method === 'DELETE')).toHaveLength(1);
  await act(async () => releaseReset({ mix: null }));
  await act(async () => releaseRead(previous));
  expect(result.container.querySelector('.hx-subagent-model')).toBeNull();
});
