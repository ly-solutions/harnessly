// @vitest-environment jsdom
import { cleanup, render } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { readLimitsOf } from '@/next/features/limits/model';
import { CodexUsage } from '@/next/features/settings/codex-usage';
afterEach(cleanup);

it('shows only reported windows with exact reset dates and keeps actions when limits are absent', () => {
  const now = Date.now() / 1000;
  const limits = readLimitsOf({
    codex: { plan: 'ChatGPT Pro Lite', updatedAt: now, sevenDay: { usedPct: 12, resetsAt: now + 86400 } },
  })!.codex;
  const view = render(<CodexUsage limits={limits} />);
  const text = view.container.textContent;
  expect(text).toContain('ChatGPT Pro Lite');
  expect(text).toContain('88%');
  expect(text).toContain('12%');
  expect(text).toContain('Resets in');
  expect(view.container.querySelectorAll('.hx-codex-usage__window')).toHaveLength(1);
  view.rerender(
    <CodexUsage limits={null}>
      <button>Start</button>
    </CodexUsage>,
  );
  expect(view.getByRole('button').textContent).toBe('Start');
});
