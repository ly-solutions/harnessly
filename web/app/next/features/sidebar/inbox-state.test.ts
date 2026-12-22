import { it, expect } from 'vitest';
import { partitionInbox, wakeTimes } from './inbox-state';
import type { ISidebarChat } from './types';

it('wakes a snoozed chat at the deadline and reopens an archive on new activity', () => {
  const chat = { id: 'a', lastPromptAt: 1, lastActivityAt: 10 } as ISidebarChat;
  const split = (value: number, now = 20) => partitionInbox([chat], new Map([['a', value]]), now);
  expect(split(21).later).toEqual([chat]);
  expect(split(21, 21).due.has('a')).toBe(true);
  expect(split(21, 21).active).toEqual([chat]);
  expect(split(-10).archived).toEqual([chat]);
  expect(split(-9).active).toEqual([chat]);
});
it('uses future local calendar times after 19:00 even on a Monday', () => {
  const now = new Date(2026, 11, 21, 20);
  const [hour, evening, morning, monday] = wakeTimes(now.getTime());
  expect(hour - now.getTime()).toBe(3600000);
  expect(new Date(evening)).toEqual(new Date(2026, 11, 22, 19));
  expect(new Date(morning)).toEqual(new Date(2026, 11, 22, 9));
  expect(new Date(monday)).toEqual(new Date(2026, 11, 28, 9));
});
