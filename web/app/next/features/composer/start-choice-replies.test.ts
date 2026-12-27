// @vitest-environment jsdom
import { afterEach, expect, it } from 'vitest';
import { beginChoice, readLastChoice, rememberChoice } from './start-choice';
import { forgetReads } from '@/next/stores/kept-reads';

const choice = (profile: string) => ({
  provider: 'codex' as const,
  profile,
  model: 'example',
  effort: 'high' as const,
  ultracode: false,
});

afterEach(() => localStorage.clear());

it('keeps the newest confirmed login when another chat answers late', () => {
  const first = beginChoice();
  const next = beginChoice();
  rememberChoice(choice('second'), next);
  rememberChoice(choice('first'), first);
  expect(readLastChoice()?.profile).toBe('second');
});

it('does not save the previous account after a sign-out', () => {
  const request = beginChoice();
  forgetReads();
  rememberChoice(choice('previous'), request);
  expect(readLastChoice()).toBeNull();
});
