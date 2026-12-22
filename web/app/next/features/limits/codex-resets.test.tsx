// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { CodexResets } from '@/next/features/limits/codex-resets';
import { readResetNews } from '@/next/features/limits/resets';

afterEach(cleanup);

const HOUR = 3_600_000;
const source = { name: 'news.example.org', url: 'https://news.example.org/' };
const draw = (more: object) => {
  cleanup();
  return render(<CodexResets news={readResetNews({ on: true, checkedAt: Date.now(), source, ...more })} />);
};

it('is not there where the installation asks nobody', () => {
  expect(render(<CodexResets news={null} />).container.innerHTML).toBe('');
});

it('tells an announced reset with its time, its post as plain text, the source and the check', () => {
  const { container } = draw({
    announced: {
      id: 'b',
      kind: 'banked',
      at: Date.now() - HOUR,
      for: Date.now() + 5 * HOUR + 30_000,
      text: '<img src=x onerror=alert(1)> tomorrow',
      url: 'https://x.com/acme/status/1',
    },
  });
  const text = container.textContent;
  expect(text).toContain('A reset is announced');
  expect(text).toContain('Expected in 5 h');
  expect(text).toContain('you use it when you want');
  expect(text).toContain('<img src=x onerror=alert(1)> tomorrow');
  expect(container.querySelector('img')).toBeNull();
  const links = screen.getAllByRole('link').map((a) => a.getAttribute('href'));
  expect(links).toEqual(['https://x.com/acme/status/1', 'https://news.example.org/']);
  expect(text).toContain('checked');
});

it('says that a passed time is not confirmed, that nothing is announced, and calls a guess a forecast', () => {
  expect(
    draw({ announced: { id: 'b', at: Date.now() - 9 * HOUR, for: Date.now() - HOUR } }).container.textContent,
  ).toContain('not confirmed yet');
  const quiet = draw({
    last: { id: 'a', at: Date.now() - 200 * HOUR },
    forecast: { percent: 72, until: Date.now() + HOUR, text: 'soon?' },
  }).container.textContent;
  expect(quiet).toContain('No new reset is announced');
  expect(quiet).toContain('8 d 8 h ago');
  expect(quiet).toContain('forecast, not an announcement');
  expect(quiet).toContain('72%');
  expect(draw({ checkedAt: undefined, failed: true, source: undefined }).container.textContent).toContain(
    'the sources did not answer',
  );
});
